package ingest

import (
	"time"

	"gorm.io/gorm"

	"github.com/var-raphael/gnat/internal/storage"
)

const (
	// hopWindow is how close together two requests under one visitor id
	// must be for a change of country between them to count. A person
	// can't cross a border in two minutes; a scraper that sends every
	// request through a different proxy exit does it constantly.
	hopWindow = 2 * time.Minute

	// flagLookback is how far back a flagged visitor's earlier events
	// are swept up along with the one that gave it away.
	flagLookback = time.Hour

	// flagMemory is how long a flagged visitor id stays flagged, so the
	// events it sends afterwards are marked as they arrive.
	flagMemory = 24 * time.Hour
)

// flagCountryHop runs once an event's country is known. If another
// request from the same visitor id, within hopWindow, came from a
// different country, the visitor is flagged: its recent events are
// marked Suspect so no statistic counts them, and visitorFlagged keeps
// marking the ones that follow.
//
// It's checked after the lookup, by whichever of the two requests
// finishes its lookup last, so it doesn't matter which one that is. The
// geolocation lookups run in the background, so the country isn't known
// at insert time.
//
// Nothing is deleted: a visitor flagged by mistake (someone toggling a
// VPN) is still in the database and still listed on the Bots & AI tab.
func flagCountryHop(db *gorm.DB, ev storage.Event, country string) {
	if country == "" || ev.DistinctID == "" {
		return
	}

	var other int64
	err := db.Model(&storage.Event{}).
		Where("site_id = ? AND distinct_id = ? AND id <> ?", ev.SiteID, ev.DistinctID, ev.ID).
		Where("country <> '' AND country <> ?", country).
		Where("timestamp BETWEEN ? AND ?", ev.Timestamp.Add(-hopWindow), ev.Timestamp.Add(hopWindow)).
		Count(&other).Error
	if err != nil || other == 0 {
		return
	}

	db.Model(&storage.Event{}).
		Where("site_id = ? AND distinct_id = ? AND timestamp >= ?", ev.SiteID, ev.DistinctID, ev.Timestamp.Add(-flagLookback)).
		Update("suspect", true)
}

// visitorFlagged reports whether this visitor id was flagged recently,
// so a new event from it can be marked on arrival.
func visitorFlagged(db *gorm.DB, siteID uint, distinctID string) bool {
	if distinctID == "" {
		return false
	}
	var n int64
	err := db.Model(&storage.Event{}).
		Where("site_id = ? AND distinct_id = ? AND suspect = ? AND timestamp >= ?",
			siteID, distinctID, true, time.Now().UTC().Add(-flagMemory)).
		Limit(1).
		Count(&n).Error
	return err == nil && n > 0
}
