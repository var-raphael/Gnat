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
	Path     []string `json:"path,omitempty"`
	Country  []string `json:"country,omitempty"`
	Referrer []string `json:"referrer,omitempty"`
	Device   []string `json:"device,omitempty"`
	Browser  []string `json:"browser,omitempty"`
	OS       []string `json:"os,omitempty"`
	// Event narrows to visitors who fired any of these custom events.
	Event []string `json:"event,omitempty"`
	// Outbound narrows to visitors who clicked any of these outbound links.
	Outbound []string `json:"outbound,omitempty"`
}

func (f DetailFilters) any() bool {
	return len(f.Path) > 0 || len(f.Country) > 0 || len(f.Referrer) > 0 ||
		len(f.Device) > 0 || len(f.Browser) > 0 || len(f.OS) > 0 || len(f.Event) > 0 || len(f.Outbound) > 0
}

const maxFilterValues = 50

// cleanValues trims, de-duplicates and bounds a list of filter values.
func cleanValues(vs []string) []string {
	out := make([]string, 0, len(vs))
	seen := make(map[string]struct{}, len(vs))
	for _, v := range vs {
		v = strings.TrimSpace(v)
		if v == "" || len(v) > 1024 {
			continue
		}
		if _, dup := seen[v]; dup {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
		if len(out) >= maxFilterValues {
			break
		}
	}
	return out
}

func containsString(vs []string, s string) bool {
	for _, v := range vs {
		if v == s {
			return true
		}
	}
	return false
}

// Cleaned returns the filters trimmed, de-duplicated and bounded, for
// callers that build them outside DetailHandler.
func (f DetailFilters) Cleaned() DetailFilters {
	return DetailFilters{
		Path:     cleanValues(f.Path),
		Country:  cleanValues(f.Country),
		Referrer: cleanValues(f.Referrer),
		Device:   cleanValues(f.Device),
		Browser:  cleanValues(f.Browser),
		OS:       cleanValues(f.OS),
		Event:    cleanValues(f.Event),
		Outbound: cleanValues(f.Outbound),
	}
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

// DetailPoint is one bucket of the filtered traffic timeline: hourly
// when the range is two days or shorter, daily otherwise.
type DetailPoint struct {
	Label    string `json:"label"`
	Views    int64  `json:"views"`
	Visitors int64  `json:"visitors"`
}

// Detail is the full drill-down payload for one filter combination.
type Detail struct {
	Filters    DetailFilters  `json:"filters"`
	Visitors   int64          `json:"visitors"`
	Views      int64          `json:"views"`
	AvgSecs    float64        `json:"avg_seconds"`
	EventCount int64          `json:"event_count"`
	Timeline   []DetailPoint  `json:"timeline"`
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
		db, siteOK := siteScoped(db, w, r)
		if !siteOK {
			return
		}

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
		// Each filter may be repeated (country=NG&country=GH) to match
		// any of several values; different filters combine with AND.
		f := DetailFilters{
			Path:     cleanValues(q["path"]),
			Country:  cleanValues(q["country"]),
			Referrer: cleanValues(q["referrer"]),
			Device:   cleanValues(q["device"]),
			Browser:  cleanValues(q["browser"]),
			OS:       cleanValues(q["os"]),
			Event:    cleanValues(q["event"]),
			Outbound: cleanValues(q["outbound"]),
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
	q = applyColumnFiltersNoPath(q, f)
	if len(f.Path) == 0 {
		return q
	}

	expr := dialect.JSONExtract(driver, "properties", "path")
	var exact []string
	var conds []string
	var args []any
	for _, p := range f.Path {
		if strings.HasSuffix(p, "*") {
			// "/blog/*" matches every path starting with "/blog/". LIKE
			// is only a coarse prefilter (an underscore in a slug acts
			// as a wildcard in LIKE); pathMatches does the exact test.
			conds = append(conds, expr+" LIKE ?")
			args = append(args, strings.TrimSuffix(p, "*")+"%")
		} else {
			exact = append(exact, p)
		}
	}
	if len(exact) > 0 {
		conds = append([]string{expr + " IN ?"}, conds...)
		args = append([]any{exact}, args...)
	}
	return q.Where("("+strings.Join(conds, " OR ")+")", args...)
}

// pathMatches reports whether path satisfies any path filter: an exact
// match, or a prefix match for a filter ending in "*".
func pathMatches(filters []string, path string) bool {
	for _, f := range filters {
		if strings.HasSuffix(f, "*") {
			if strings.HasPrefix(path, strings.TrimSuffix(f, "*")) {
				return true
			}
		} else if f == path {
			return true
		}
	}
	return false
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
		Timeline:  []DetailPoint{},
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

	// Visitors who clicked one of the requested outbound links.
	var clickVisitors map[string]struct{}
	if len(f.Outbound) > 0 {
		var clickRows []detailEventRow
		err = applyColumnFiltersNoPath(db.Table("events"), f).
			Select("distinct_id, timestamp, properties").
			Where("event_name = ? AND timestamp BETWEEN ? AND ?", "outbound_click", from, to).
			Scan(&clickRows).Error
		if err != nil {
			return detail, err
		}
		clickVisitors = make(map[string]struct{})
		for _, r := range clickRows {
			if eventMatchesPath(r.Properties, f.Path) && eventMatchesURL(r.Properties, f.Outbound) {
				clickVisitors[r.DistinctID] = struct{}{}
			}
		}
	}

	// Visitors who fired the requested custom event, scoped by the
	// same column filters (and by path, when the event carries one).
	var eventVisitors map[string]struct{}
	if len(f.Event) > 0 {
		var evRows []detailEventRow
		err = applyColumnFiltersNoPath(db.Table("events"), f).
			Select("distinct_id, timestamp, properties").
			Where("event_name IN ? AND timestamp BETWEEN ? AND ?", f.Event, from, to).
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

	// Timeline buckets: hourly for short ranges, daily otherwise.
	hourly := to.Sub(from) <= 48*time.Hour
	bucketLayout := "2006-01-02"
	if hourly {
		bucketLayout = "2006-01-02 15:00"
	}
	bucketViews := make(map[string]int64)
	bucketVisitors := make(map[string]map[string]struct{})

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
		if len(f.Path) > 0 && !pathMatches(f.Path, p.Path) {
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
		if len(f.Referrer) > 0 && !containsString(f.Referrer, ref) {
			continue
		}
		if eventVisitors != nil {
			if _, ok := eventVisitors[pv.DistinctID]; !ok {
				continue
			}
		}
		if clickVisitors != nil {
			if _, ok := clickVisitors[pv.DistinctID]; !ok {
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
		bucket := pv.Timestamp.Format(bucketLayout)
		bucketViews[bucket]++
		if bucketVisitors[bucket] == nil {
			bucketVisitors[bucket] = make(map[string]struct{})
		}
		bucketVisitors[bucket][pv.DistinctID] = struct{}{}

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

	// Fill empty buckets so quiet hours and days show as gaps rather
	// than disappearing, then add any bucket outside the filled span.
	keys := make(map[string]struct{})
	if hourly {
		for t := from.Truncate(time.Hour); !t.After(to); t = t.Add(time.Hour) {
			keys[t.Format(bucketLayout)] = struct{}{}
		}
	} else {
		for t := from; !t.After(to) && len(keys) < 400; t = t.AddDate(0, 0, 1) {
			keys[t.Format(bucketLayout)] = struct{}{}
		}
	}
	for k := range bucketViews {
		keys[k] = struct{}{}
	}
	ordered := make([]string, 0, len(keys))
	for k := range keys {
		ordered = append(ordered, k)
	}
	sort.Strings(ordered)
	for _, k := range ordered {
		detail.Timeline = append(detail.Timeline, DetailPoint{
			Label:    k,
			Views:    bucketViews[k],
			Visitors: int64(len(bucketVisitors[k])),
		})
	}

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
	if len(f.Country) > 0 {
		q = q.Where("country IN ?", f.Country)
	}
	if len(f.Device) > 0 {
		q = q.Where("device_type IN ?", f.Device)
	}
	if len(f.Browser) > 0 {
		q = q.Where("browser IN ?", f.Browser)
	}
	if len(f.OS) > 0 {
		q = q.Where("os IN ?", f.OS)
	}
	return q
}

// eventMatchesPath reports whether a custom event belongs to the
// filtered path. An event that recorded a path must match it exactly;
// one that didn't can't be placed on a page, so it falls back to
// visitor-level scoping (handled by the caller) and passes here.
func eventMatchesPath(properties string, paths []string) bool {
	if len(paths) == 0 {
		return true
	}
	var p struct {
		Path *string `json:"path"`
	}
	if json.Unmarshal([]byte(properties), &p) != nil || p.Path == nil || *p.Path == "" {
		return true
	}
	return pathMatches(paths, *p.Path)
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
		Where("event_name NOT IN ? AND timestamp BETWEEN ? AND ?", trackerEvents, from, to).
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

// eventMatchesURL reports whether an outbound click went to one of the
// wanted links. The scheme is optional and a trailing * matches a prefix,
// so "github.com/*" means any GitHub link.
func eventMatchesURL(properties string, wanted []string) bool {
	var p struct {
		URL string `json:"url"`
	}
	if json.Unmarshal([]byte(properties), &p) != nil || p.URL == "" {
		return false
	}
	_, bare, _ := strings.Cut(p.URL, "://")
	return pathMatches(wanted, p.URL) || (bare != "" && pathMatches(wanted, bare))
}
