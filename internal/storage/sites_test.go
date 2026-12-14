package storage

import (
	"reflect"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func newSyncTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1) // every ":memory:" connection is its own database
	if err := AutoMigrate(db); err != nil {
		t.Fatal(err)
	}
	return db
}

func activeSites(t *testing.T, db *gorm.DB) []string {
	t.Helper()
	var names []string
	if err := db.Model(&Site{}).Where("active = ?", true).Order("id").Pluck("name", &names).Error; err != nil {
		t.Fatal(err)
	}
	return names
}

func TestSyncSitesSwitchesSitesOnAndOff(t *testing.T) {
	db := newSyncTestDB(t)

	mustSync := func(sites ...string) {
		t.Helper()
		if err := SyncSites(db, sites); err != nil {
			t.Fatal(err)
		}
	}
	want := func(names ...string) {
		t.Helper()
		if got := activeSites(t, db); !reflect.DeepEqual(got, names) {
			t.Errorf("active sites = %v, want %v", got, names)
		}
	}

	mustSync("a.example", "b.example")
	want("a.example", "b.example")

	var b Site
	if err := db.Where("name = ?", "b.example").First(&b).Error; err != nil {
		t.Fatal(err)
	}
	ev := Event{SiteID: b.ID, EventName: "pageview", DistinctID: "v1", Timestamp: time.Now().UTC()}
	if err := db.Create(&ev).Error; err != nil {
		t.Fatal(err)
	}

	// Removing b switches it off but deletes nothing.
	mustSync("a.example")
	want("a.example")

	var sites, events int64
	db.Model(&Site{}).Count(&sites)
	db.Model(&Event{}).Where("site_id = ?", b.ID).Count(&events)
	if sites != 2 || events != 1 {
		t.Errorf("after removing b: %d site rows and %d of b's events; want 2 and 1", sites, events)
	}

	// Syncing again changes nothing.
	mustSync("a.example")
	want("a.example")

	// Adding b back switches the same row on again, history included.
	mustSync("a.example", "b.example")
	want("a.example", "b.example")

	var again Site
	if err := db.Where("name = ?", "b.example").First(&again).Error; err != nil {
		t.Fatal(err)
	}
	db.Model(&Site{}).Count(&sites)
	if again.ID != b.ID || sites != 2 {
		t.Errorf("re-adding b made a new row (id %d vs %d, %d rows)", again.ID, b.ID, sites)
	}
}

func TestSyncSitesLeavesEverythingAloneForAnEmptyList(t *testing.T) {
	db := newSyncTestDB(t)
	if err := SyncSites(db, []string{"a.example"}); err != nil {
		t.Fatal(err)
	}
	if err := SyncSites(db, nil); err != nil {
		t.Fatal(err)
	}
	if got := activeSites(t, db); !reflect.DeepEqual(got, []string{"a.example"}) {
		t.Errorf("active sites = %v, want [a.example]", got)
	}
}
