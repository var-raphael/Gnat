package query

import (
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/var-raphael/gnat/internal/dialect"
)

// directLabel is how a blank referrer is shown (and filtered by) in
// the drill-down. The Top Referrers card leaves direct traffic out,
// but inside a drill-down it's a real source worth seeing.
const directLabel = "Direct"

// maxDetailVisits caps how many individual visits come back, newest
// first, so a busy page can't produce a multi-megabyte response.
const maxDetailVisits = 200

// DetailFilters is the set of dimensions a drill-down can be scoped
// by. Any combination works, which is what makes the dashboard's
// drill-down composable: click a blog post, then a country inside it,
// then a referrer inside that, and each click just adds one more
// filter to the same query.
type DetailFilters struct {
	Path     string `json:"path,omitempty"`
	Country  string `json:"country,omitempty"`
	Referrer string `json:"referrer,omitempty"`
	Device   string `json:"device,omitempty"`
	Browser  string `json:"browser,omitempty"`
	OS       string `json:"os,omitempty"`
	// Event narrows to visitors who fired this custom event.
	Event string `json:"event,omitempty"`
}

func (f DetailFilters) any() bool {
	return f.Path != "" || f.Country != "" || f.Referrer != "" ||
		f.Device != "" || f.Browser != "" || f.OS != "" || f.Event != ""
}

// DetailBucket is one value of a dimension with its unique-visitor
// count and share.
type DetailBucket struct {
	Value string  `json:"value"`
	Count int64   `json:"count"`
	Pct   float64 `json:"pct"`
}

// DetailPage is one page inside the current scope.
type DetailPage struct {
	Path     string  `json:"path"`
	Views    int64   `json:"views"`
	Visitors int64   `json:"visitors"`
	AvgSecs  float64 `json:"avg_seconds"`
}

// DetailEvent is one custom event fired by visitors in scope.
type DetailEvent struct {
	Name     string `json:"name"`
	Count    int64  `json:"count"`
	Visitors int64  `json:"visitors"`
}

// DetailVisit is one individual pageview with everything known about
// it. TimespentSecs is 0 when no duration was measured (the frontend
// renders that as "~1s", same convention as the old country modal).
type DetailVisit struct {
	Timestamp     string  `json:"timestamp"`
	DistinctID    string  `json:"distinct_id"`
	Path          string  `json:"path"`
	Country       string  `json:"country"`
	Referrer      string  `json:"referrer"`
	Device        string  `json:"device"`
	Browser       string  `json:"browser"`
	OS            string  `json:"os"`
	TimespentSecs float64 `json:"timespent_seconds"`
}

// Detail is the full drill-down payload for one filter combination.
type Detail struct {
	Filters    DetailFilters  `json:"filters"`
	Visitors   int64          `json:"visitors"`
	Views      int64          `json:"views"`
	AvgSecs    float64        `json:"avg_seconds"`
	EventCount int64          `json:"event_count"`
	Countries  []DetailBucket `json:"countries"`
	Referrers  []DetailBucket `json:"referrers"`
	Devices    []DetailBucket `json:"devices"`
	Browsers   []DetailBucket `json:"browsers"`
	OS         []DetailBucket `json:"os"`
	Pages      []DetailPage   `json:"pages"`
	Events     []DetailEvent  `json:"events"`
	Visits     []DetailVisit  `json:"visits"`
}

// DetailHandler returns
// GET /api/stats/detail?path=&country=&referrer=&device=&browser=&os=&event=&from=&to=
// Every filter is optional and they combine with AND.
func DetailHandler(db *gorm.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		from, to, err := parseRange(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		q := r.URL.Query()
		f := DetailFilters{
			Path:     strings.TrimSpace(q.Get("path")),
			Country:  strings.TrimSpace(q.Get("country")),
			Referrer: strings.TrimSpace(q.Get("referrer")),
			Device:   strings.TrimSpace(q.Get("device")),
			Browser:  strings.TrimSpace(q.Get("browser")),
			OS:       strings.TrimSpace(q.Get("os")),
			Event:    strings.TrimSpace(q.Get("event")),
		}

		result, err := GetDetail(db, from, to, f)
		if err != nil {
			http.Error(w, "query failed", http.StatusInternalServerError)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(result)
	}
}

// applyColumnFilters adds the filters that map straight onto indexed
// event columns (plus path, which lives in the properties JSON). The
// referrer filter is deliberately NOT here: referrers are normalized
// to a bare host in Go (see referrerHost), so they're matched after
// the fact, and only pageviews carry one anyway.
func applyColumnFilters(q *gorm.DB, driver string, f DetailFilters) *gorm.DB {
	if f.Country != "" {
		q = q.Where("country = ?", f.Country)
	}
	if f.Device != "" {
		q = q.Where("device_type = ?", f.Device)
	}
	if f.Browser != "" {
		q = q.Where("browser = ?", f.Browser)
	}
	if f.OS != "" {
		q = q.Where("os = ?", f.OS)
	}
	if f.Path != "" {
		q = q.Where(dialect.JSONExtract(driver, "properties", "path")+" = ?", f.Path)
	}
	return q
}

type detailEventRow struct {
	DistinctID string
	Timestamp  time.Time
	Properties string
}

type detailPageviewRow struct {
	DistinctID string
	Timestamp  time.Time
	Country    string
	DeviceType string
	Browser    string
	OS         string
	Properties string
}

// uniqueSet tracks distinct visitors per dimension value.
type uniqueSet map[string]map[string]struct{}

func (u uniqueSet) add(value, id string) {
	if value == "" {
		return
	}
	set, ok := u[value]
	if !ok {
		set = make(map[string]struct{})
		u[value] = set
	}
	set[id] = struct{}{}
}

func (u uniqueSet) buckets() []DetailBucket {
	var total int64
	for _, set := range u {
		total += int64(len(set))
	}
	out := make([]DetailBucket, 0, len(u))
	for value, set := range u {
		n := int64(len(set))
		out = append(out, DetailBucket{Value: value, Count: n, Pct: pctOfTotal(n, total)})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Value < out[j].Value
	})
	return out
}

// GetDetail builds the drill-down for one filter combination.
//
// Pageviews are the spine: each one is paired with its pageview_end
// (the tracker's measured engaged time) by distinct_id + path in
// chronological order — the same pairing the country modal always
// used — and only then are referrer/event filters applied, so a
// filtered-out pageview still consumes its own pageview_end instead
// of leaking it to the visitor's next visit to the same page.
func GetDetail(db *gorm.DB, from, to time.Time, f DetailFilters) (Detail, error) {
	driver := db.Dialector.Name()
	detail := Detail{
		Filters:   f,
		Countries: []DetailBucket{},
		Referrers: []DetailBucket{},
		Devices:   []DetailBucket{},
		Browsers:  []DetailBucket{},
		OS:        []DetailBucket{},
		Pages:     []DetailPage{},
		Events:    []DetailEvent{},
		Visits:    []DetailVisit{},
	}

	var pvRows []detailPageviewRow
	err := applyColumnFilters(db.Table("events"), driver, f).
		Select("distinct_id, timestamp, COALESCE(country, '') as country, COALESCE(device_type, '') as device_type, COALESCE(browser, '') as browser, COALESCE(os, '') as os, properties").
		Where("event_name = ? AND timestamp BETWEEN ? AND ?", "pageview", from, to).
		Order("timestamp").
		Scan(&pvRows).Error
	if err != nil {
		return detail, err
	}

	var endRows []detailEventRow
	err = applyColumnFilters(db.Table("events"), driver, f).
		Select("distinct_id, timestamp, properties").
		Where("event_name = ? AND timestamp BETWEEN ? AND ?", "pageview_end", from, to).
		Order("timestamp").
		Scan(&endRows).Error
	if err != nil {
		return detail, err
	}

	type endRec struct {
		ts   time.Time
		secs float64
	}
	ends := make(map[string][]endRec)
	for _, r := range endRows {
		var p struct {
			Path      string   `json:"path"`
			Timespent *float64 `json:"timespent"`
		}
		if json.Unmarshal([]byte(r.Properties), &p) != nil || p.Path == "" {
			continue
		}
		rec := endRec{ts: r.Timestamp}
		if p.Timespent != nil {
			rec.secs = *p.Timespent
		}
		key := r.DistinctID + "|" + p.Path
		ends[key] = append(ends[key], rec)
	}

	// Visitors who fired the requested custom event, scoped by the
	// same column filters (and by path, when the event carries one).
	var eventVisitors map[string]struct{}
	if f.Event != "" {
		var evRows []detailEventRow
		err = applyColumnFiltersNoPath(db.Table("events"), f).
			Select("distinct_id, timestamp, properties").
			Where("event_name = ? AND timestamp BETWEEN ? AND ?", f.Event, from, to).
			Scan(&evRows).Error
		if err != nil {
			return detail, err
		}
		eventVisitors = make(map[string]struct{})
		for _, r := range evRows {
			if !eventMatchesPath(r.Properties, f.Path) {
				continue
			}
			eventVisitors[r.DistinctID] = struct{}{}
		}
	}

	countries := make(uniqueSet)
	referrers := make(uniqueSet)
	devices := make(uniqueSet)
	browsers := make(uniqueSet)
	oses := make(uniqueSet)
	allVisitors := make(map[string]struct{})

	type pageAgg struct {
		views    int64
		visitors map[string]struct{}
		secsSum  float64
		secsN    int64
	}
	pages := make(map[string]*pageAgg)

	var totalSecs float64
	var totalSecsN int64
	visits := make([]DetailVisit, 0, len(pvRows))

	for _, pv := range pvRows {
		var p struct {
			Path     string  `json:"path"`
			Referrer *string `json:"referrer"`
		}
		if json.Unmarshal([]byte(pv.Properties), &p) != nil || p.Path == "" {
			continue
		}

		var secs float64
		key := pv.DistinctID + "|" + p.Path
		queue := ends[key]
		for len(queue) > 0 && queue[0].ts.Before(pv.Timestamp) {
			queue = queue[1:]
		}
		if len(queue) > 0 {
			secs = queue[0].secs
			queue = queue[1:]
		}
		ends[key] = queue

		ref := ""
		if p.Referrer != nil {
			ref = referrerHost(*p.Referrer)
		}
		if ref == "" {
			ref = directLabel
		}
		if f.Referrer != "" && ref != f.Referrer {
			continue
		}
		if eventVisitors != nil {
			if _, ok := eventVisitors[pv.DistinctID]; !ok {
				continue
			}
		}

		allVisitors[pv.DistinctID] = struct{}{}
		countries.add(pv.Country, pv.DistinctID)
		referrers.add(ref, pv.DistinctID)
		devices.add(pv.DeviceType, pv.DistinctID)
		browsers.add(pv.Browser, pv.DistinctID)
		oses.add(pv.OS, pv.DistinctID)

		agg, ok := pages[p.Path]
		if !ok {
			agg = &pageAgg{visitors: make(map[string]struct{})}
			pages[p.Path] = agg
		}
		agg.views++
		agg.visitors[pv.DistinctID] = struct{}{}
		if secs > 0 {
			agg.secsSum += secs
			agg.secsN++
			totalSecs += secs
			totalSecsN++
		}

		detail.Views++
		visits = append(visits, DetailVisit{
			Timestamp:     pv.Timestamp.Format("2006-01-02 15:04:05"),
			DistinctID:    pv.DistinctID,
			Path:          p.Path,
			Country:       pv.Country,
			Referrer:      ref,
			Device:        pv.DeviceType,
			Browser:       pv.Browser,
			OS:            pv.OS,
			TimespentSecs: secs,
		})
	}

	detail.Visitors = int64(len(allVisitors))
	if totalSecsN > 0 {
		detail.AvgSecs = roundTo2(totalSecs / float64(totalSecsN))
	}
	detail.Countries = countries.buckets()
	detail.Referrers = referrers.buckets()
	detail.Devices = devices.buckets()
	detail.Browsers = browsers.buckets()
	detail.OS = oses.buckets()

	for path, agg := range pages {
		pt := DetailPage{Path: path, Views: agg.views, Visitors: int64(len(agg.visitors))}
		if agg.secsN > 0 {
			pt.AvgSecs = roundTo2(agg.secsSum / float64(agg.secsN))
		}
		detail.Pages = append(detail.Pages, pt)
	}
	sort.Slice(detail.Pages, func(i, j int) bool {
		if detail.Pages[i].Views != detail.Pages[j].Views {
			return detail.Pages[i].Views > detail.Pages[j].Views
		}
		return detail.Pages[i].Path < detail.Pages[j].Path
	})

	// Newest visits first, capped.
	sort.SliceStable(visits, func(i, j int) bool { return visits[i].Timestamp > visits[j].Timestamp })
	if len(visits) > maxDetailVisits {
		visits = visits[:maxDetailVisits]
	}
	detail.Visits = visits

	events, total, err := detailCustomEvents(db, from, to, f, allVisitors)
	if err != nil {
		return detail, err
	}
	detail.Events = events
	detail.EventCount = total

	return detail, nil
}

// applyColumnFiltersNoPath is applyColumnFilters without the path
// condition — used for custom events, where path is optional (older
// events, or ones sent by a tracker that predates path-tagging, have
// none) and is checked in Go by eventMatchesPath instead.
func applyColumnFiltersNoPath(q *gorm.DB, f DetailFilters) *gorm.DB {
	if f.Country != "" {
		q = q.Where("country = ?", f.Country)
	}
	if f.Device != "" {
		q = q.Where("device_type = ?", f.Device)
	}
	if f.Browser != "" {
		q = q.Where("browser = ?", f.Browser)
	}
	if f.OS != "" {
		q = q.Where("os = ?", f.OS)
	}
	return q
}

// eventMatchesPath reports whether a custom event belongs to the
// filtered path. An event that recorded a path must match it exactly;
// one that didn't can't be placed on a page, so it falls back to
// visitor-level scoping (handled by the caller) and passes here.
func eventMatchesPath(properties, path string) bool {
	if path == "" {
		return true
	}
	var p struct {
		Path *string `json:"path"`
	}
	if json.Unmarshal([]byte(properties), &p) != nil || p.Path == nil || *p.Path == "" {
		return true
	}
	return *p.Path == path
}

// detailCustomEvents counts custom events (everything except the
// built-in pageview/pageview_end/heartbeat) fired by visitors in
// scope. With no filters it's every custom event in the range.
func detailCustomEvents(db *gorm.DB, from, to time.Time, f DetailFilters, scope map[string]struct{}) ([]DetailEvent, int64, error) {
	var rows []struct {
		EventName  string
		DistinctID string
		Properties string
	}
	err := applyColumnFiltersNoPath(db.Table("events"), f).
		Select("event_name, distinct_id, properties").
		Where("event_name NOT IN (?, ?, ?) AND timestamp BETWEEN ? AND ?", "pageview", "pageview_end", "heartbeat", from, to).
		Scan(&rows).Error
	if err != nil {
		return nil, 0, err
	}

	type agg struct {
		count    int64
		visitors map[string]struct{}
	}
	byName := make(map[string]*agg)
	var total int64

	for _, r := range rows {
		if f.any() {
			if _, ok := scope[r.DistinctID]; !ok {
				continue
			}
		}
		if !eventMatchesPath(r.Properties, f.Path) {
			continue
		}
		a, ok := byName[r.EventName]
		if !ok {
			a = &agg{visitors: make(map[string]struct{})}
			byName[r.EventName] = a
		}
		a.count++
		a.visitors[r.DistinctID] = struct{}{}
		total++
	}

	out := make([]DetailEvent, 0, len(byName))
	for name, a := range byName {
		out = append(out, DetailEvent{Name: name, Count: a.count, Visitors: int64(len(a.visitors))})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Name < out[j].Name
	})
	return out, total, nil
}
