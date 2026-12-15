package ingest

import (
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"

	"github.com/var-raphael/gnat/internal/storage"
)

func newHopTestDB(t *testing.T) *gorm.DB {
	t.Helper()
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
	return db
}

func addEvent(t *testing.T, db *gorm.DB, visitor, country string, at time.Time) storage.Event {
	t.Helper()
	ev := storage.Event{SiteID: 1, EventName: "pageview", DistinctID: visitor, Country: country, Timestamp: at}
	if err := db.Create(&ev).Error; err != nil {
		t.Fatal(err)
	}
	return ev
}

func suspectCount(t *testing.T, db *gorm.DB, visitor string) int64 {
	t.Helper()
	var n int64
	if err := db.Model(&storage.Event{}).Where("distinct_id = ? AND suspect = ?", visitor, true).Count(&n).Error; err != nil {
		t.Fatal(err)
	}
	return n
}

func TestFlagCountryHop(t *testing.T) {
	now := time.Now().UTC()

	t.Run("a visitor whose country changes within seconds is flagged", func(t *testing.T) {
		db := newHopTestDB(t)
		pv := addEvent(t, db, "bot", "US", now)
		click := addEvent(t, db, "bot", "SG", now.Add(1500*time.Millisecond))

		// the lookup that finishes last notices; here that's the click's
		flagCountryHop(db, click, "SG")

		if n := suspectCount(t, db, "bot"); n != 2 {
			t.Errorf("flagged %d of the visitor's 2 events", n)
		}
		_ = pv
	})

	t.Run("it doesn't matter which lookup finishes last", func(t *testing.T) {
		db := newHopTestDB(t)
		pv := addEvent(t, db, "bot", "US", now)
		addEvent(t, db, "bot", "SG", now.Add(time.Second))

		flagCountryHop(db, pv, "US")

		if n := suspectCount(t, db, "bot"); n != 2 {
			t.Errorf("flagged %d of 2 events", n)
		}
	})

	t.Run("the same country is never a hop", func(t *testing.T) {
		db := newHopTestDB(t)
		addEvent(t, db, "person", "NG", now)
		second := addEvent(t, db, "person", "NG", now.Add(time.Second))

		flagCountryHop(db, second, "NG")

		if n := suspectCount(t, db, "person"); n != 0 {
			t.Errorf("flagged %d events of a visitor who stayed in one country", n)
		}
	})

	t.Run("an event whose country isn't known yet proves nothing", func(t *testing.T) {
		db := newHopTestDB(t)
		addEvent(t, db, "v", "", now)
		second := addEvent(t, db, "v", "SG", now.Add(time.Second))

		flagCountryHop(db, second, "SG")

		if n := suspectCount(t, db, "v"); n != 0 {
			t.Errorf("flagged %d events against a request with no country", n)
		}
	})

	t.Run("a change of country long after the first request is not a hop", func(t *testing.T) {
		db := newHopTestDB(t)
		addEvent(t, db, "traveller", "NG", now)
		later := addEvent(t, db, "traveller", "GB", now.Add(10*time.Minute))

		flagCountryHop(db, later, "GB")

		if n := suspectCount(t, db, "traveller"); n != 0 {
			t.Errorf("flagged %d events across a 10-minute gap", n)
		}
	})

	t.Run("other visitors are left alone", func(t *testing.T) {
		db := newHopTestDB(t)
		addEvent(t, db, "bot", "US", now)
		click := addEvent(t, db, "bot", "SG", now.Add(time.Second))
		addEvent(t, db, "person", "NG", now)

		flagCountryHop(db, click, "SG")

		if n := suspectCount(t, db, "person"); n != 0 {
			t.Errorf("flagged %d events of an unrelated visitor", n)
		}
	})
}

func TestVisitorFlaggedMarksLaterEvents(t *testing.T) {
	db := newHopTestDB(t)
	now := time.Now().UTC()

	if visitorFlagged(db, 1, "bot") {
		t.Fatal("a visitor we've never seen is flagged")
	}

	addEvent(t, db, "bot", "US", now)
	click := addEvent(t, db, "bot", "SG", now.Add(time.Second))
	flagCountryHop(db, click, "SG")

	if !visitorFlagged(db, 1, "bot") {
		t.Error("a flagged visitor isn't remembered")
	}
	if visitorFlagged(db, 2, "bot") {
		t.Error("the flag leaked to another site")
	}
	if visitorFlagged(db, 1, "someone-else") {
		t.Error("the flag leaked to another visitor")
	}
}
