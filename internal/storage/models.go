package storage

import (
	"time"

	"gorm.io/gorm"
)

// Site represents a single tracked property. One instance tracks every
// domain listed in GNAT_SITES; see ScopeToSite for how reads are kept
// to one site at a time.
type Site struct {
	ID uint `gorm:"primaryKey"`

	Name string `gorm:"uniqueIndex;not null;size:255"`
	// Active is true while the site is listed in GNAT_SITES. Removing a
	// domain from the list clears it: the site stops accepting events and
	// drops out of the dashboard, but its rows are kept, and adding the
	// domain back switches it on again. See SyncSites.
	Active    bool `gorm:"not null;default:true"`
	CreatedAt time.Time
}


type Event struct {
	ID     uint `gorm:"primaryKey"`
	SiteID uint `gorm:"index;not null"`
	// The size tags below are all for the same MySQL indexed-TEXT
	// reason as Site.Name — GORM's MySQL dialector defaults a bare
	// `string` to LONGTEXT, which MySQL/InnoDB can't put any index
	// (unique or not) on without an explicit key-length prefix.
	// SQLite and Postgres both allow indexing unbounded text directly,
	// so this only surfaces on MySQL.
	EventName   string    `gorm:"index;not null;size:255"`
	DistinctID  string    `gorm:"index;not null;size:255"`
	Properties  string    `gorm:"type:text"`
	Country     string    `gorm:"index;size:255"`
	VisitorHash string    `gorm:"index;size:255"`
	Browser     string    `gorm:"index;size:255"`
	OS          string    `gorm:"index;size:255"`
	DeviceType  string    `gorm:"index;size:255"` // "desktop", "mobile", "tablet", "bot", "unknown"
	// DataCenter is true when the request came from a known hosting or
	// cloud IP range. Real visitors rarely do (VPNs aside), so it's one
	// signal the Bots & AI panel weighs, never a verdict on its own.
	DataCenter bool `gorm:"index;default:false"`
	// Suspect marks events from a visitor that looks scripted because
	// requests under one visitor id arrived from different countries
	// within moments of each other (see ingest.flagCountryHop). Suspect
	// events are kept, but every dashboard statistic leaves them out; the
	// Bots & AI panel is where they show up.
	Suspect   bool      `gorm:"index;not null;default:false"`
	Timestamp time.Time `gorm:"index;not null"`
	CreatedAt  time.Time
}

// BotHit is one request identified as automated traffic: a crawler, an
// AI agent, a scanner. It lives in its own table on purpose. Bots that
// announce themselves are never written to events, so every existing
// visitor, page, referrer and country statistic stays free of them
// without any query having to remember to filter them out.
type BotHit struct {
	ID     uint `gorm:"primaryKey"`
	SiteID uint `gorm:"index;not null"`
	// Source is "js" when the bot executed the tracker script, or
	// "server" when a server-side reporter (see ServerEventHandler)
	// told Gnat about the request.
	Source      string    `gorm:"index;not null;size:16"`
	BotName     string    `gorm:"index;size:255"`
	BotClass    string    `gorm:"index;size:64"` // "ai", "ai-user", "search", "scraper", ...
	Path        string    `gorm:"size:1024"`
	Referrer    string    `gorm:"type:text"`
	UserAgent   string    `gorm:"type:text"`
	Country     string    `gorm:"index;size:255"`
	VisitorHash string    `gorm:"index;size:255"`
	DataCenter  bool      `gorm:"default:false"`
	Timestamp   time.Time `gorm:"index;not null"`
	CreatedAt   time.Time
}

// PathSummary stores precomputed multi-branch path analysis results,
// written by a background job rather than computed per-request.
type PathSummary struct {
	ID     uint `gorm:"primaryKey"`
	SiteID uint `gorm:"index;not null"`
	// size:255 for the same MySQL indexed-TEXT reason as Event above.
	AnchorEvent string `gorm:"index;not null;size:255"`
	Path        string `gorm:"type:text;not null"`
	Count       int    `gorm:"not null"`
	ComputedAt  time.Time
}

// Funnel is an operator-defined conversion funnel: an ordered sequence
// of event names to track visitors through. Steps are stored as JSON
// text (list of {event_name, label}) rather than a separate table,
// since they're always read/written as a whole ordered unit, never
// queried individually.
type Funnel struct {
	ID          uint   `gorm:"primaryKey"`
	SiteID      uint   `gorm:"index;not null"`
	Name        string `gorm:"not null"`
	Steps       string `gorm:"type:text;not null"`
	WindowHours int    `gorm:"not null;default:168"`
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

type McpToken struct {
	ID uint `gorm:"primaryKey"`
	// size:64 for the same MySQL indexed-TEXT reason as Site.Name
	// above — and a SHA-256 hex digest is always exactly 64 chars
	// regardless of driver, so this is also just the correct type,
	// not merely a MySQL workaround.
	TokenHash string `gorm:"uniqueIndex;not null;size:64"`
	CreatedAt time.Time
}

type ShareLink struct {
	ID        uint   `gorm:"primaryKey"`
	SiteID    uint   `gorm:"uniqueIndex;not null"`
	TokenHash string `gorm:"uniqueIndex;not null;size:64"`
	CreatedAt time.Time
}

// AutoMigrate runs GORM's schema migration for all models.
func AutoMigrate(db *gorm.DB) error {
	return db.AutoMigrate(&Site{}, &Event{}, &BotHit{}, &PathSummary{}, &Funnel{}, &McpToken{}, &ShareLink{})
}
