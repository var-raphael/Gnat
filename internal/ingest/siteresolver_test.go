package ingest

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"

	"github.com/var-raphael/gnat/internal/storage"
)

func originRequest(origin string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/api/event", nil)
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	return r
}

func TestResolveSiteOnlyAcceptsListedSites(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	if err := storage.AutoMigrate(db); err != nil {
		t.Fatal(err)
	}

	if err := storage.SyncSites(db, []string{"a.example", "b.example"}); err != nil {
		t.Fatal(err)
	}

	if _, ok := resolveSite(db, originRequest("https://a.example")); !ok {
		t.Error("a listed site was refused")
	}
	if _, ok := resolveSite(db, originRequest("https://b.example")); !ok {
		t.Error("a listed site was refused")
	}
	if _, ok := resolveSite(db, originRequest("https://other.example")); ok {
		t.Error("an unlisted site was accepted")
	}
	if _, ok := resolveSite(db, originRequest("")); ok {
		t.Error("a request with no Origin was accepted")
	}

	// b is removed from GNAT_SITES: its events must stop being accepted.
	if err := storage.SyncSites(db, []string{"a.example"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := resolveSite(db, originRequest("https://b.example")); ok {
		t.Error("a removed site is still being accepted")
	}
	if _, ok := resolveSite(db, originRequest("https://a.example")); !ok {
		t.Error("removing b broke a")
	}

	// Listing it again turns it back on.
	if err := storage.SyncSites(db, []string{"a.example", "b.example"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := resolveSite(db, originRequest("https://b.example")); !ok {
		t.Error("a re-added site is still refused")
	}
}
