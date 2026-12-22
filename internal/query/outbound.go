package query

import (
	"encoding/json"
	"net/http"
	"time"

	"gorm.io/gorm"

	"github.com/var-raphael/gnat/internal/dialect"
)

type OutboundPoint struct {
	URL      string `json:"url"`
	Count    int64  `json:"count"`
	Visitors int64  `json:"visitors"`
}

func OutboundHandler(db *gorm.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		db, siteOK := siteScoped(db, w, r)
		if !siteOK {
			return
		}
		from, to, err := parseRange(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		out, err := GetOutbound(db, from, to)
		if err != nil {
			http.Error(w, "query failed", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(out)
	}
}

// GetOutbound lists the most-clicked outbound links in the range.
func GetOutbound(db *gorm.DB, from, to time.Time) ([]OutboundPoint, error) {
	urlExpr := dialect.JSONExtract(db.Dialector.Name(), "properties", "url")
	var rows []OutboundPoint
	err := db.Table("events").
		Select("COALESCE("+urlExpr+", '') as url, count(*) as count, count(distinct distinct_id) as visitors").
		Where("event_name = ? AND timestamp BETWEEN ? AND ?", "outbound_click", from, to).
		Group("url").
		Order("count DESC").
		Limit(100).
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make([]OutboundPoint, 0, len(rows))
	for _, row := range rows {
		if row.URL != "" {
			out = append(out, row)
		}
	}
	return out, nil
}
