package query

import (
	"encoding/json"
	"net/http"

	"gorm.io/gorm"

	"github.com/var-raphael/gnat/internal/dialect"
)

func NotFoundPathsHandler(db *gorm.DB) http.HandlerFunc {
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
		pathExpr := dialect.JSONExtract(db.Dialector.Name(), "properties", "path")
		var rows []struct{ Path string }
		err = db.Table("events").
			Select("COALESCE("+pathExpr+", '') as path").
			Where("event_name = ? AND timestamp BETWEEN ? AND ?", "page_not_found", from, to).
			Group("path").
			Scan(&rows).Error
		if err != nil {
			http.Error(w, "query failed", http.StatusInternalServerError)
			return
		}
		paths := make([]string, 0, len(rows))
		for _, row := range rows {
			if row.Path != "" {
				paths = append(paths, row.Path)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(paths)
	}
}
