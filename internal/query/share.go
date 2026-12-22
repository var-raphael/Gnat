package query

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"

	"gorm.io/gorm"

	"github.com/var-raphael/gnat/internal/storage"
)

func hashShareToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func ShareAdminHandler(db *gorm.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		_, site, err := ScopeToSite(db, r.URL.Query().Get("site"))
		if err != nil {
			http.Error(w, "unknown site", http.StatusNotFound)
			return
		}
		out := map[string]any{}
		switch r.Method {
		case http.MethodGet:
			var count int64
			err = db.Model(&storage.ShareLink{}).Where("site_id = ?", site.ID).Count(&count).Error
			out["active"] = count > 0
		case http.MethodPost:
			raw := make([]byte, 24)
			if _, err = rand.Read(raw); err != nil {
				break
			}
			token := base64.RawURLEncoding.EncodeToString(raw)
			err = db.Transaction(func(tx *gorm.DB) error {
				if err := tx.Where("site_id = ?", site.ID).Delete(&storage.ShareLink{}).Error; err != nil {
					return err
				}
				return tx.Create(&storage.ShareLink{SiteID: site.ID, TokenHash: hashShareToken(token)}).Error
			})
			out["active"] = true
			out["token"] = token
		case http.MethodDelete:
			err = db.Where("site_id = ?", site.ID).Delete(&storage.ShareLink{}).Error
			out["active"] = false
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if err != nil {
			http.Error(w, "query failed", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(out)
	}
}

func SharedHandler(db *gorm.DB, endpoints map[string]http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		var link storage.ShareLink
		var site storage.Site
		if db.Where("token_hash = ?", hashShareToken(r.PathValue("token"))).Limit(1).Find(&link).RowsAffected == 0 ||
			db.Where("id = ? AND active = ?", link.SiteID, true).Limit(1).Find(&site).RowsAffected == 0 {
			http.Error(w, "invalid share link", http.StatusNotFound)
			return
		}
		endpoint := r.PathValue("endpoint")
		if endpoint == "sites" {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode([]SitePoint{{ID: site.ID, Name: site.Name}})
			return
		}
		handler, ok := endpoints[endpoint]
		if !ok {
			http.NotFound(w, r)
			return
		}
		scoped := r.Clone(r.Context())
		params := scoped.URL.Query()
		params.Set("site", site.Name)
		scoped.URL.RawQuery = params.Encode()
		handler(w, scoped)
	}
}
