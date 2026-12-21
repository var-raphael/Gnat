package query

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/var-raphael/gnat/internal/config"
	"github.com/var-raphael/gnat/internal/dialect"
)

const (
	// maxPlausibleLoadMS bounds what counts as a real page load. A zero
	// or negative duration means the browser didn't report one, and
	// anything past ten minutes is a tab that sat in the background
	// mid-load. Both would only distort the averages.
	maxPlausibleLoadMS = 10 * 60 * 1000

	// maxHealthRows caps each list so one badly broken site can't send
	// the dashboard thousands of rows.
	maxHealthRows = 50
)

// SlowPage is a page with at least one load over the slow threshold.
type SlowPage struct {
	Path      string `json:"path"`
	Loads     int64  `json:"loads"`
	SlowLoads int64  `json:"slow_loads"`
	AvgMS     int64  `json:"avg_ms"`
	SlowestMS int64  `json:"slowest_ms"`
}

// NotFoundPage is an address that visitors reached and got a 404 for.
type NotFoundPage struct {
	Path        string    `json:"path"`
	Visits      int64     `json:"visits"`
	Visitors    int64     `json:"visitors"`
	LastSeen    time.Time `json:"last_seen"`
	TopReferrer string    `json:"top_referrer"`
}

// HealthReport is the Health tab: how fast pages load and which
// addresses visitors reach that don't exist.
type HealthReport struct {
	// SlowThresholdMS is the cut-off this report was computed with, and
	// DefaultSlowThresholdMS the instance's configured default.
	SlowThresholdMS        int64 `json:"slow_threshold_ms"`
	DefaultSlowThresholdMS int64 `json:"default_slow_threshold_ms"`

	Loads     int64   `json:"loads"`
	AvgMS     int64   `json:"avg_ms"`
	P75MS     int64   `json:"p75_ms"`
	SlowLoads int64   `json:"slow_loads"`
	SlowPct   float64 `json:"slow_pct"`
	SlowPages []SlowPage `json:"slow_pages"`

	NotFoundVisits   int64          `json:"not_found_visits"`
	NotFoundVisitors int64          `json:"not_found_visitors"`
	NotFoundPages    []NotFoundPage `json:"not_found_pages"`
}

// ParseSlowThreshold turns a "slow" value in seconds (as the dashboard
// and the MCP tool send it) into milliseconds. Empty means the instance
// default, and anything outside the allowed range is pulled back into
// it. A value that isn't a number is an error.
func ParseSlowThreshold(raw string, defaultMS int64) (int64, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return defaultMS, nil
	}
	seconds, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(seconds) {
		return 0, fmt.Errorf("slow must be a number of seconds")
	}
	return ClampSlowThresholdMS(int64(math.Round(seconds * 1000))), nil
}

// ClampSlowThresholdMS keeps a threshold inside the allowed range.
func ClampSlowThresholdMS(ms int64) int64 {
	lo := int64(config.MinSlowPageSeconds * 1000)
	hi := int64(config.MaxSlowPageSeconds * 1000)
	if ms < lo {
		return lo
	}
	if ms > hi {
		return hi
	}
	return ms
}

// HealthHandler returns GET /api/stats/health?from=...&to=...&slow=<seconds>.
// slow is optional and defaults to defaultSlowMS, the instance setting.
func HealthHandler(db *gorm.DB, defaultSlowMS int64) http.HandlerFunc {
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

		slowMS, err := ParseSlowThreshold(r.URL.Query().Get("slow"), defaultSlowMS)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		report, err := GetHealth(db, from, to, slowMS)
		if err != nil {
			http.Error(w, "query failed", http.StatusInternalServerError)
			return
		}
		report.DefaultSlowThresholdMS = defaultSlowMS

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(report)
	}
}

// GetHealth builds the report for a range. Page loads come from the
// tracker's page_load events (properties.load_ms, measured by the
// browser from navigation start to the end of the load event) and 404s
// from its page_not_found events. Both are aggregated here in Go: the
// path and timing live in each event's JSON properties, and percentiles
// aren't portable SQL across SQLite, Postgres and MySQL.
func GetHealth(db *gorm.DB, from, to time.Time, slowMS int64) (HealthReport, error) {
	report := HealthReport{
		SlowThresholdMS: slowMS,
		SlowPages:       []SlowPage{},
		NotFoundPages:   []NotFoundPage{},
	}
	if err := addLoadTimes(db, from, to, slowMS, &report); err != nil {
		return report, err
	}
	if err := addNotFound(db, from, to, &report); err != nil {
		return report, err
	}
	return report, nil
}

func addLoadTimes(db *gorm.DB, from, to time.Time, slowMS int64, report *HealthReport) error {
	driver := db.Dialector.Name()
	pathExpr := dialect.JSONExtract(driver, "properties", "path")
	loadExpr := dialect.JSONExtract(driver, "properties", "load_ms")

	// load_ms is read as text and parsed here, because the JSON number
	// comes back as an integer, a float or a string depending on the
	// database.
	var rows []struct {
		Path   string
		LoadMS string
	}
	err := db.Table("events").
		Select("COALESCE("+pathExpr+", '') AS path, COALESCE("+loadExpr+", '') AS load_ms").
		Where("event_name = ? AND timestamp BETWEEN ? AND ?", "page_load", from, to).
		Scan(&rows).Error
	if err != nil {
		return err
	}

	type pageAgg struct{ loads, slow, sum, slowest int64 }
	pages := map[string]*pageAgg{}
	var all []int64
	var sum int64

	for _, row := range rows {
		if row.Path == "" {
			continue
		}
		f, err := strconv.ParseFloat(strings.TrimSpace(row.LoadMS), 64)
		if err != nil || math.IsNaN(f) {
			continue
		}
		ms := int64(math.Round(f))
		if ms <= 0 || ms > maxPlausibleLoadMS {
			continue
		}

		p := pages[row.Path]
		if p == nil {
			p = &pageAgg{}
			pages[row.Path] = p
		}
		p.loads++
		p.sum += ms
		if ms > p.slowest {
			p.slowest = ms
		}
		if ms > slowMS {
			p.slow++
			report.SlowLoads++
		}
		all = append(all, ms)
		sum += ms
	}

	report.Loads = int64(len(all))
	if report.Loads == 0 {
		return nil
	}
	report.AvgMS = sum / report.Loads
	sort.Slice(all, func(i, j int) bool { return all[i] < all[j] })
	report.P75MS = percentile(all, 0.75)
	report.SlowPct = math.Round(float64(report.SlowLoads)/float64(report.Loads)*1000) / 10

	for path, p := range pages {
		if p.slow == 0 {
			continue
		}
		report.SlowPages = append(report.SlowPages, SlowPage{
			Path: path, Loads: p.loads, SlowLoads: p.slow,
			AvgMS: p.sum / p.loads, SlowestMS: p.slowest,
		})
	}
	sort.Slice(report.SlowPages, func(i, j int) bool {
		a, b := report.SlowPages[i], report.SlowPages[j]
		if a.SlowLoads != b.SlowLoads {
			return a.SlowLoads > b.SlowLoads
		}
		if a.SlowestMS != b.SlowestMS {
			return a.SlowestMS > b.SlowestMS
		}
		return a.Path < b.Path
	})
	if len(report.SlowPages) > maxHealthRows {
		report.SlowPages = report.SlowPages[:maxHealthRows]
	}
	return nil
}

// percentile is the nearest-rank percentile of an ascending slice.
func percentile(sorted []int64, p float64) int64 {
	if len(sorted) == 0 {
		return 0
	}
	rank := int(math.Ceil(p * float64(len(sorted))))
	if rank < 1 {
		rank = 1
	}
	return sorted[rank-1]
}

func addNotFound(db *gorm.DB, from, to time.Time, report *HealthReport) error {
	driver := db.Dialector.Name()
	pathExpr := dialect.JSONExtract(driver, "properties", "path")
	refExpr := dialect.JSONExtract(driver, "properties", "referrer")

	var rows []struct {
		Path       string
		Referrer   string
		DistinctID string
		Timestamp  time.Time
	}
	err := db.Table("events").
		Select("COALESCE("+pathExpr+", '') AS path, COALESCE("+refExpr+", '') AS referrer, distinct_id, timestamp").
		Where("event_name = ? AND timestamp BETWEEN ? AND ?", "page_not_found", from, to).
		Scan(&rows).Error
	if err != nil {
		return err
	}

	type pageAgg struct {
		visits    int64
		visitors  map[string]bool
		last      time.Time
		referrers map[string]int64
	}
	pages := map[string]*pageAgg{}
	everyone := map[string]bool{}

	for _, row := range rows {
		if row.Path == "" {
			continue
		}
		p := pages[row.Path]
		if p == nil {
			p = &pageAgg{visitors: map[string]bool{}, referrers: map[string]int64{}}
			pages[row.Path] = p
		}
		p.visits++
		p.visitors[row.DistinctID] = true
		if row.Timestamp.After(p.last) {
			p.last = row.Timestamp
		}
		if row.Referrer != "" {
			p.referrers[row.Referrer]++
		}
		report.NotFoundVisits++
		everyone[row.DistinctID] = true
	}
	report.NotFoundVisitors = int64(len(everyone))

	for path, p := range pages {
		top, topN := "", int64(0)
		for ref, n := range p.referrers {
			if n > topN || (n == topN && ref < top) {
				top, topN = ref, n
			}
		}
		report.NotFoundPages = append(report.NotFoundPages, NotFoundPage{
			Path: path, Visits: p.visits, Visitors: int64(len(p.visitors)),
			LastSeen: p.last, TopReferrer: top,
		})
	}
	sort.Slice(report.NotFoundPages, func(i, j int) bool {
		a, b := report.NotFoundPages[i], report.NotFoundPages[j]
		if a.Visits != b.Visits {
			return a.Visits > b.Visits
		}
		if !a.LastSeen.Equal(b.LastSeen) {
			return a.LastSeen.After(b.LastSeen)
		}
		return a.Path < b.Path
	})
	if len(report.NotFoundPages) > maxHealthRows {
		report.NotFoundPages = report.NotFoundPages[:maxHealthRows]
	}
	return nil
}
