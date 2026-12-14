package query

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"gorm.io/gorm"

	"github.com/var-raphael/gnat/internal/storage"
)

// ErrUnknownSite means no tracked site has the requested name.
var ErrUnknownSite = errors.New("unknown site")

// ScopeToSite finds the site called name (compared case-insensitively;
// an empty name means the first site that was added) and returns db
// limited to it, so every query made through the result only sees that
// site's data. See storage.ScopeToSite.
//
// Only sites currently listed in GNAT_SITES can be chosen; a removed
// site is reported as unknown (its data is kept, see storage.SyncSites).
//
// db must be the plain, unscoped handle.
func ScopeToSite(db *gorm.DB, name string) (*gorm.DB, storage.Site, error) {
	var site storage.Site
	name = strings.ToLower(strings.TrimSpace(name))

	var err error
	if name == "" {
		err = db.Where("active = ?", true).First(&site).Error // lowest id, i.e. the first site added
	} else {
		err = db.Where("active = ? AND LOWER(name) = ?", true, name).First(&site).Error
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, storage.Site{}, ErrUnknownSite
	}
	if err != nil {
		return nil, storage.Site{}, err
	}
	return storage.ScopeToSite(db, site.ID), site, nil
}

// siteScoped is how every stats handler picks its site: from the
// optional ?site=<domain> parameter, defaulting to the first site so
// existing single-site callers keep working unchanged. It writes the
// error response itself, so callers only check the bool.
func siteScoped(db *gorm.DB, w http.ResponseWriter, r *http.Request) (*gorm.DB, bool) {
	scoped, _, err := ScopeToSite(db, r.URL.Query().Get("site"))
	switch {
	case errors.Is(err, ErrUnknownSite):
		http.Error(w, "unknown site", http.StatusNotFound)
		return nil, false
	case err != nil:
		http.Error(w, "query failed", http.StatusInternalServerError)
		return nil, false
	}
	return scoped, true
}

// SitePoint is one tracked site as the dashboard and MCP tools see it.
type SitePoint struct {
	ID   uint   `json:"id"`
	Name string `json:"name"`
}

// GetSites lists every site currently listed in GNAT_SITES, oldest
// first. The first entry is the default site.
func GetSites(db *gorm.DB) ([]SitePoint, error) {
	var sites []storage.Site
	if err := db.Where("active = ?", true).Order("id").Find(&sites).Error; err != nil {
		return nil, err
	}
	points := make([]SitePoint, 0, len(sites))
	for _, s := range sites {
		points = append(points, SitePoint{ID: s.ID, Name: s.Name})
	}
	return points, nil
}

// SitesHandler returns GET /api/sites, the list behind the dashboard's
// site switcher.
func SitesHandler(db *gorm.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		sites, err := GetSites(db)
		if err != nil {
			http.Error(w, "query failed", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(sites)
	}
}
