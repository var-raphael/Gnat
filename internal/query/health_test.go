package query

import (
	"fmt"
	"testing"
	"time"

	"github.com/var-raphael/gnat/internal/storage"
)

func TestParseSlowThreshold(t *testing.T) {
	const def = 5000
	cases := []struct {
		raw     string
		want    int64
		wantErr bool
	}{
		{"", def, false},
		{"  ", def, false},
		{"2.5", 2500, false},
		{"10", 10000, false},
		{"0.1", 500, false},   // pulled up to the lowest allowed
		{"999", 120000, false}, // pulled down to the highest allowed
		{"abc", 0, true},
		{"NaN", 0, true},
	}
	for _, c := range cases {
		got, err := ParseSlowThreshold(c.raw, def)
		if (err != nil) != c.wantErr || (!c.wantErr && got != c.want) {
			t.Errorf("ParseSlowThreshold(%q) = %d, %v; want %d (error: %v)", c.raw, got, err, c.want, c.wantErr)
		}
	}
}

func TestPercentile(t *testing.T) {
	sorted := []int64{800, 900, 1000, 3000, 7000}
	if got := percentile(sorted, 0.75); got != 3000 {
		t.Errorf("p75 = %d, want 3000", got)
	}
	if got := percentile(sorted, 1); got != 7000 {
		t.Errorf("p100 = %d, want 7000", got)
	}
	if got := percentile(nil, 0.75); got != 0 {
		t.Errorf("p75 of nothing = %d, want 0", got)
	}
}

func TestGetHealth(t *testing.T) {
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
	add := func(siteID uint, name, visitor, props string) {
		t.Helper()
		ev := storage.Event{SiteID: siteID, EventName: name, DistinctID: visitor, Properties: props, Timestamp: now}
		if err := db.Create(&ev).Error; err != nil {
			t.Fatal(err)
		}
	}
	load := func(siteID uint, path string, ms int) {
		add(siteID, "page_load", "v", fmt.Sprintf(`{"path":%q,"load_ms":%d}`, path, ms))
	}

	// site a: one slow page with a fast visit too, and a fast page
	load(a.ID, "/slow", 7000)
	load(a.ID, "/slow", 3000)
	load(a.ID, "/fast", 800)
	load(a.ID, "/fast", 900)
	load(a.ID, "/fast", 1000)
	// measurements that aren't real loads are ignored
	load(a.ID, "/slow", 0)
	load(a.ID, "/slow", -5)
	load(a.ID, "/slow", 99999999)
	add(a.ID, "page_load", "v", `{"path":"/slow","load_ms":"abc"}`)
	add(a.ID, "page_load", "v", `{"load_ms":9000}`)
	// another site's slow load must not leak in
	load(b.ID, "/other", 20000)

	// 404s on site a
	add(a.ID, "page_not_found", "v1", `{"path":"/old","referrer":"https://x.example/post"}`)
	add(a.ID, "page_not_found", "v1", `{"path":"/old","referrer":"https://x.example/post"}`)
	add(a.ID, "page_not_found", "v2", `{"path":"/old","referrer":null}`)
	add(a.ID, "page_not_found", "v3", `{"path":"/gone","referrer":"https://y.example/"}`)
	add(b.ID, "page_not_found", "v9", `{"path":"/b-only"}`)

	sa, _, err := ScopeToSite(db, "a.example")
	if err != nil {
		t.Fatal(err)
	}
	from, to := now.Add(-time.Hour), now.Add(time.Hour)

	t.Run("load times", func(t *testing.T) {
		r, err := GetHealth(sa, from, to, 5000)
		if err != nil {
			t.Fatal(err)
		}
		if r.Loads != 5 || r.AvgMS != 2540 || r.P75MS != 3000 {
			t.Errorf("loads=%d avg=%d p75=%d, want 5, 2540, 3000", r.Loads, r.AvgMS, r.P75MS)
		}
		if r.SlowLoads != 1 || r.SlowPct != 20 {
			t.Errorf("slow loads=%d (%v%%), want 1 (20%%)", r.SlowLoads, r.SlowPct)
		}
		if len(r.SlowPages) != 1 {
			t.Fatalf("slow pages = %v, want just /slow", r.SlowPages)
		}
		p := r.SlowPages[0]
		if p.Path != "/slow" || p.Loads != 2 || p.SlowLoads != 1 || p.AvgMS != 5000 || p.SlowestMS != 7000 {
			t.Errorf("slow page = %+v", p)
		}
	})

	t.Run("a lower threshold flags more", func(t *testing.T) {
		r, err := GetHealth(sa, from, to, 2500)
		if err != nil {
			t.Fatal(err)
		}
		if r.SlowLoads != 2 || r.SlowPct != 40 || r.SlowThresholdMS != 2500 {
			t.Errorf("slow loads=%d (%v%%) at %dms, want 2 (40%%) at 2500ms", r.SlowLoads, r.SlowPct, r.SlowThresholdMS)
		}
	})

	t.Run("a higher threshold flags nothing", func(t *testing.T) {
		r, err := GetHealth(sa, from, to, 10000)
		if err != nil {
			t.Fatal(err)
		}
		if r.SlowLoads != 0 || len(r.SlowPages) != 0 {
			t.Errorf("slow loads=%d pages=%v, want none", r.SlowLoads, r.SlowPages)
		}
	})

	t.Run("404 pages", func(t *testing.T) {
		r, err := GetHealth(sa, from, to, 5000)
		if err != nil {
			t.Fatal(err)
		}
		if r.NotFoundVisits != 4 || r.NotFoundVisitors != 3 {
			t.Errorf("404 visits=%d visitors=%d, want 4 and 3", r.NotFoundVisits, r.NotFoundVisitors)
		}
		if len(r.NotFoundPages) != 2 {
			t.Fatalf("404 pages = %v", r.NotFoundPages)
		}
		old := r.NotFoundPages[0]
		if old.Path != "/old" || old.Visits != 3 || old.Visitors != 2 || old.TopReferrer != "https://x.example/post" {
			t.Errorf("most visited 404 = %+v", old)
		}
		if r.NotFoundPages[1].Path != "/gone" {
			t.Errorf("second 404 = %+v", r.NotFoundPages[1])
		}
	})

	t.Run("another site's data stays out", func(t *testing.T) {
		rb, _, err := ScopeToSite(db, "b.example")
		if err != nil {
			t.Fatal(err)
		}
		r, err := GetHealth(rb, from, to, 5000)
		if err != nil {
			t.Fatal(err)
		}
		if r.Loads != 1 || len(r.SlowPages) != 1 || r.SlowPages[0].Path != "/other" {
			t.Errorf("site b report = %+v", r)
		}
		if len(r.NotFoundPages) != 1 || r.NotFoundPages[0].Path != "/b-only" {
			t.Errorf("site b 404s = %+v", r.NotFoundPages)
		}
	})

	t.Run("an empty range is an empty report", func(t *testing.T) {
		r, err := GetHealth(sa, now.Add(-48*time.Hour), now.Add(-24*time.Hour), 5000)
		if err != nil {
			t.Fatal(err)
		}
		if r.Loads != 0 || r.SlowPages == nil || r.NotFoundPages == nil {
			t.Errorf("empty report = %+v (lists must be non-nil so they encode as [])", r)
		}
	})

	t.Run("the tracker's load and 404 events are not custom events", func(t *testing.T) {
		add(a.ID, "signup", "v1", `{}`)
		got, err := GetCustomEvents(sa, from, to)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || got[0].EventName != "signup" {
			t.Errorf("custom events = %v, want only signup", got)
		}
	})
}
