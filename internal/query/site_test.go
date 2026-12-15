package query

import (
	"errors"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"

	"github.com/var-raphael/gnat/internal/storage"
)

// newTestDB is an in-memory SQLite database with Gnat's schema and the
// site-scope callbacks installed, exactly as storage.Open leaves it.
func newTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	// Every pooled connection to ":memory:" is its own empty database.
	sqlDB.SetMaxOpenConns(1)

	if err := storage.RegisterSiteScope(db); err != nil {
		t.Fatal(err)
	}
	if err := storage.AutoMigrate(db); err != nil {
		t.Fatal(err)
	}
	return db
}

func pageview(siteID uint, visitor, country string, at time.Time) storage.Event {
	return storage.Event{
		SiteID:     siteID,
		EventName:  "pageview",
		DistinctID: visitor,
		Country:    country,
		Timestamp:  at,
	}
}

func TestScopeToSiteIsolatesSites(t *testing.T) {
	db := newTestDB(t)

	a := storage.Site{Name: "a.example", Active: true}
	b := storage.Site{Name: "b.example", Active: true}
	if err := db.Create(&a).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&b).Error; err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	events := []storage.Event{
		pageview(a.ID, "v1", "NG", now),
		pageview(a.ID, "v2", "NG", now),
		pageview(a.ID, "v3", "GH", now),
		pageview(b.ID, "v4", "US", now),
	}
	for i := range events {
		if err := db.Create(&events[i]).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, siteID := range []uint{a.ID, b.ID, b.ID} {
		hit := storage.BotHit{SiteID: siteID, Source: "js", Timestamp: now}
		if err := db.Create(&hit).Error; err != nil {
			t.Fatal(err)
		}
	}

	count := func(d *gorm.DB, table string) int64 {
		t.Helper()
		var n int64
		if err := d.Table(table).Count(&n).Error; err != nil {
			t.Fatal(err)
		}
		return n
	}

	sa, siteA, err := ScopeToSite(db, "a.example")
	if err != nil || siteA.ID != a.ID {
		t.Fatalf("ScopeToSite(a) = %v, %v", siteA, err)
	}
	sb, _, err := ScopeToSite(db, "B.Example") // case-insensitive
	if err != nil {
		t.Fatal(err)
	}

	t.Run("unscoped handle still sees everything", func(t *testing.T) {
		if n := count(db, "events"); n != 4 {
			t.Errorf("events = %d, want 4", n)
		}
	})

	t.Run("counts", func(t *testing.T) {
		if n := count(sa, "events"); n != 3 {
			t.Errorf("site a events = %d, want 3", n)
		}
		if n := count(sb, "events"); n != 1 {
			t.Errorf("site b events = %d, want 1", n)
		}
		if n := count(sa, "bot_hits"); n != 1 {
			t.Errorf("site a bot_hits = %d, want 1", n)
		}
		if n := count(sb, "bot_hits"); n != 2 {
			t.Errorf("site b bot_hits = %d, want 2", n)
		}
	})

	t.Run("sites table is never filtered", func(t *testing.T) {
		if n := count(sa, "sites"); n != 2 {
			t.Errorf("sites = %d, want 2", n)
		}
	})

	t.Run("pluck", func(t *testing.T) {
		var ids []uint
		if err := sa.Table("events").Pluck("site_id", &ids).Error; err != nil {
			t.Fatal(err)
		}
		if len(ids) != 3 {
			t.Fatalf("got %d rows, want 3", len(ids))
		}
		for _, id := range ids {
			if id != a.ID {
				t.Errorf("row from site %d leaked into site %d", id, a.ID)
			}
		}
	})

	t.Run("rows", func(t *testing.T) {
		rows, err := sa.Table("events").Select("site_id").Rows()
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		n := 0
		for rows.Next() {
			var id uint
			if err := rows.Scan(&id); err != nil {
				t.Fatal(err)
			}
			if id != a.ID {
				t.Errorf("row from site %d leaked into site %d", id, a.ID)
			}
			n++
		}
		if n != 3 {
			t.Errorf("rows = %d, want 3", n)
		}
	})

	t.Run("an OR in a later Where can't escape the scope", func(t *testing.T) {
		// v4 belongs to site b, so site a must not match it.
		var n int64
		err := sa.Table("events").Where("event_name = ? OR distinct_id = ?", "nope", "v4").Count(&n).Error
		if err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Errorf("matched %d rows from another site", n)
		}
	})

	t.Run("a real statistic only counts its own site", func(t *testing.T) {
		from, to := now.Add(-time.Hour), now.Add(time.Hour)
		got, err := GetCountries(sa, from, to)
		if err != nil {
			t.Fatal(err)
		}
		byCode := map[string]int64{}
		for _, c := range got {
			byCode[c.Code] = c.Count
		}
		if byCode["NG"] != 2 || byCode["GH"] != 1 || byCode["US"] != 0 {
			t.Errorf("site a countries = %v, want NG:2 GH:1 and no US", byCode)
		}

		got, err = GetCountries(sb, from, to)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || got[0].Code != "US" || got[0].Count != 1 {
			t.Errorf("site b countries = %v, want only US:1", got)
		}
	})

	t.Run("an empty name means the first site", func(t *testing.T) {
		_, site, err := ScopeToSite(db, "")
		if err != nil || site.ID != a.ID {
			t.Errorf("default site = %v, %v; want %s", site, err, a.Name)
		}
	})

	t.Run("unknown site", func(t *testing.T) {
		if _, _, err := ScopeToSite(db, "nope.example"); !errors.Is(err, ErrUnknownSite) {
			t.Errorf("err = %v, want ErrUnknownSite", err)
		}
	})

	t.Run("funnels are per site and can't be touched from another", func(t *testing.T) {
		f := storage.Funnel{SiteID: b.ID, Name: "signup", Steps: "[]"}
		if err := db.Create(&f).Error; err != nil {
			t.Fatal(err)
		}

		var seen storage.Funnel
		if err := sa.First(&seen, f.ID).Error; !errors.Is(err, gorm.ErrRecordNotFound) {
			t.Errorf("site a can read site b's funnel (err = %v)", err)
		}

		res := sa.Delete(&storage.Funnel{}, f.ID)
		if res.Error != nil || res.RowsAffected != 0 {
			t.Errorf("site a delete: rows = %d, err = %v; want 0, nil", res.RowsAffected, res.Error)
		}
		if err := db.First(&seen, f.ID).Error; err != nil {
			t.Fatalf("funnel was deleted from the wrong site: %v", err)
		}

		res = sb.Delete(&storage.Funnel{}, f.ID)
		if res.Error != nil || res.RowsAffected != 1 {
			t.Errorf("site b delete: rows = %d, err = %v; want 1, nil", res.RowsAffected, res.Error)
		}
	})

	t.Run("scoped site id is readable", func(t *testing.T) {
		if id, ok := storage.ScopedSiteID(sb); !ok || id != b.ID {
			t.Errorf("ScopedSiteID = %d, %v; want %d, true", id, ok, b.ID)
		}
		if _, ok := storage.ScopedSiteID(db); ok {
			t.Error("the unscoped handle reports a site")
		}
	})

	t.Run("a site removed from GNAT_SITES is unknown and unlisted", func(t *testing.T) {
		gone := storage.Site{Name: "gone.example", Active: true}
		if err := db.Create(&gone).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Model(&gone).Update("active", false).Error; err != nil {
			t.Fatal(err)
		}

		if _, _, err := ScopeToSite(db, "gone.example"); !errors.Is(err, ErrUnknownSite) {
			t.Errorf("ScopeToSite(removed) err = %v, want ErrUnknownSite", err)
		}
		sites, err := GetSites(db)
		if err != nil {
			t.Fatal(err)
		}
		if len(sites) != 2 || sites[0].Name != "a.example" || sites[1].Name != "b.example" {
			t.Errorf("GetSites = %v, want only a.example and b.example", sites)
		}
	})

	t.Run("suspect events are left out of every statistic but can be asked for", func(t *testing.T) {
		scripted := pageview(a.ID, "scripted", "SG", now)
		scripted.Suspect = true
		if err := db.Create(&scripted).Error; err != nil {
			t.Fatal(err)
		}

		if n := count(sa, "events"); n != 3 {
			t.Errorf("site a events = %d, want 3 (the suspect one left out)", n)
		}
		if n := count(storage.IncludeSuspects(sa), "events"); n != 4 {
			t.Errorf("with suspects included = %d, want 4", n)
		}

		from, to := now.Add(-time.Hour), now.Add(time.Hour)
		got, err := GetCountries(sa, from, to)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range got {
			if c.Code == "SG" {
				t.Errorf("a suspect visitor's country appears in the country list: %v", got)
			}
		}
	})

	t.Run("the Bots & AI panel lists a visitor flagged for a country hop", func(t *testing.T) {
		from, to := now.Add(-time.Hour), now.Add(time.Hour)
		stats, err := GetBotStats(sa, from, to)
		if err != nil {
			t.Fatal(err)
		}
		if stats.SuspectedVisitors != 1 || len(stats.Suspected) != 1 {
			t.Fatalf("suspected visitors = %d, want 1 (%v)", stats.SuspectedVisitors, stats.Suspected)
		}
		got := stats.Suspected[0]
		if len(got.Reasons) != 1 || got.Reasons[0] != "Country changed during the visit" {
			t.Errorf("reasons = %v", got.Reasons)
		}
	})

	t.Run("the tracker's own events are not custom events", func(t *testing.T) {
		for _, name := range []string{"pageview_end", "heartbeat", "signup"} {
			ev := storage.Event{SiteID: a.ID, EventName: name, DistinctID: "v1", Country: "NG", Properties: "{}", Timestamp: now}
			if err := db.Create(&ev).Error; err != nil {
				t.Fatal(err)
			}
		}

		got, err := GetCustomEvents(sa, now.Add(-time.Hour), now.Add(time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || got[0].EventName != "signup" {
			t.Errorf("custom events = %v, want only signup", got)
		}
	})
}
