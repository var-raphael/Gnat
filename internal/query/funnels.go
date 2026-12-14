package query

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"gorm.io/gorm"
)

const defaultFunnelWindow = 7 * 24 * time.Hour

type funnelStepResult struct {
	Step  string `json:"step"`
	Count int64  `json:"count"`
}

// stepRowRaw matches what a MIN(timestamp) aggregate scans into a Go
// string on SQLite and MySQL: neither driver auto-converts an
// aggregated datetime expression into time.Time the way it would for a
// direct (non-aggregated) column read, so the raw text layout has to
// be parsed by hand. See parseAggregateTime.
type stepRowRaw struct {
	DistinctID string
	StepTS     string
}

type stepRow struct {
	DistinctID string
	StepTS     time.Time
}

// aggregateTimeFormats covers the raw text layouts a MIN/MAX(datetime)
// aggregate comes back as when scanned into a Go string, tried in
// order until one parses successfully.
//
//   - SQLite has no dedicated datetime storage class, so it always
//     stores/returns timestamps as text, in whichever of these
//     variants GORM happened to write.
//   - MySQL (via go-sql-driver/mysql) only auto-parses a DATETIME/
//     TIMESTAMP column into time.Time when the destination struct
//     field is itself time.Time; scanned into a string (as these
//     aggregate queries do), it comes back as "2006-01-02 15:04:05"
//     (with fractional seconds if the column stores them), regardless
//     of the parseTime=True DSN option.
var aggregateTimeFormats = []string{
	"2006-01-02 15:04:05.999999999-07:00",
	"2006-01-02 15:04:05.999999999Z07:00",
	time.RFC3339Nano,
	time.RFC3339,
	"2006-01-02 15:04:05.999999999",
	"2006-01-02 15:04:05",
}

// parseAggregateTime parses the raw text layout a MIN/MAX(datetime)
// aggregate comes back as, across every supported driver. See
// aggregateTimeFormats for why this can't just rely on GORM's normal
// automatic time.Time scanning.
func parseAggregateTime(s string) (time.Time, error) {
	var lastErr error
	for _, layout := range aggregateTimeFormats {
		t, err := time.Parse(layout, s)
		if err == nil {
			return t, nil
		}
		lastErr = err
	}
	return time.Time{}, lastErr
}

// FunnelsHandler returns GET /api/stats/funnels?steps=a,b,c&from=...&to=...
//
// steps is a comma-separated ordered list of event names, at least 2.
// Staged per-step queries: each step's MIN(timestamp) per visitor is
// fetched via aggregation, scoped to only visitors still in contention
// from the previous step, so memory tracks shrinking visitor counts
// rather than total matching events. Supports SQLite and MySQL;
// Postgres support is a known deferred gap (see internal/dialect).
func FunnelsHandler(db *gorm.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		db, siteOK := siteScoped(db, w, r)
		if !siteOK {
			return
		}

		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		stepsParam := r.URL.Query().Get("steps")
		if stepsParam == "" {
			http.Error(w, "steps query param is required, comma-separated event names", http.StatusBadRequest)
			return
		}
		steps := strings.Split(stepsParam, ",")
		for i := range steps {
			steps[i] = strings.TrimSpace(steps[i])
		}
		if len(steps) < 2 {
			http.Error(w, "steps requires at least 2 event names", http.StatusBadRequest)
			return
		}

		from, to, err := parseRange(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		results, err := computeFunnelStaged(db, steps, from, to, defaultFunnelWindow)
		if err != nil {
			http.Error(w, "query failed", http.StatusInternalServerError)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(results)
	}
}

func fetchStep(db *gorm.DB, query *gorm.DB) ([]stepRow, error) {
	var raw []stepRowRaw
	if err := query.Scan(&raw).Error; err != nil {
		return nil, err
	}
	rows := make([]stepRow, 0, len(raw))
	for _, r := range raw {
		ts, err := parseAggregateTime(r.StepTS)
		if err != nil {
			continue // skip unparseable rows rather than fail the whole request
		}
		rows = append(rows, stepRow{DistinctID: r.DistinctID, StepTS: ts})
	}
	return rows, nil
}

func computeFunnelStaged(db *gorm.DB, steps []string, from, to time.Time, window time.Duration) ([]funnelStepResult, error) {
	results := make([]funnelStepResult, len(steps))

	firstQuery := db.Table("events").
		Select("distinct_id, MIN(timestamp) as step_ts").
		Where("event_name = ? AND timestamp BETWEEN ? AND ?", steps[0], from, to).
		Group("distinct_id")

	firstRows, err := fetchStep(db, firstQuery)
	if err != nil {
		return nil, err
	}
	results[0] = funnelStepResult{Step: steps[0], Count: int64(len(firstRows))}

	if len(firstRows) == 0 {
		for i := 1; i < len(steps); i++ {
			results[i] = funnelStepResult{Step: steps[i], Count: 0}
		}
		return results, nil
	}

	anchor := make(map[string]time.Time, len(firstRows))
	prevTS := make(map[string]time.Time, len(firstRows))
	for _, row := range firstRows {
		anchor[row.DistinctID] = row.StepTS
		prevTS[row.DistinctID] = row.StepTS
	}

	for i := 1; i < len(steps); i++ {
		visitorIDs := make([]string, 0, len(prevTS))
		for id := range prevTS {
			visitorIDs = append(visitorIDs, id)
		}
		if len(visitorIDs) == 0 {
			results[i] = funnelStepResult{Step: steps[i], Count: 0}
			continue
		}

		nextQuery := db.Table("events").
			Select("distinct_id, MIN(timestamp) as step_ts").
			Where("event_name = ? AND distinct_id IN ?", steps[i], visitorIDs).
			Group("distinct_id")

		nextRows, err := fetchStep(db, nextQuery)
		if err != nil {
			return nil, err
		}

		newPrevTS := make(map[string]time.Time)
		for _, row := range nextRows {
			prior, ok := prevTS[row.DistinctID]
			if !ok || !row.StepTS.After(prior) {
				continue
			}
			if row.StepTS.Sub(anchor[row.DistinctID]) > window {
				continue
			}
			newPrevTS[row.DistinctID] = row.StepTS
		}

		results[i] = funnelStepResult{Step: steps[i], Count: int64(len(newPrevTS))}
		prevTS = newPrevTS
	}

	return results, nil
}
