package storage

import (
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// siteScopeKey is the GORM setting that carries the chosen site through
// a query chain. See ScopeToSite.
const siteScopeKey = "gnat:site_id"

// includeSuspectsKey, when set, lets a scoped handle see events flagged
// as Suspect. See IncludeSuspects.
const includeSuspectsKey = "gnat:include_suspects"

// siteScopedTables are the tables whose rows belong to exactly one site.
// Anything else (sites itself, MCP tokens) is never filtered.
var siteScopedTables = map[string]bool{
	"events":         true,
	"bot_hits":       true,
	"funnels":        true,
	"path_summaries": true,
}

// RegisterSiteScope installs the callbacks that make ScopeToSite work.
// Open calls it once; it must run before any scoped handle is used.
//
// A handle that was never scoped is left alone, so ingest and every
// other unscoped code path behave exactly as before.
func RegisterSiteScope(db *gorm.DB) error {
	cb := db.Callback()
	if err := cb.Query().Before("gorm:query").Register("gnat:site_scope", applySiteScope); err != nil {
		return err
	}
	if err := cb.Row().Before("gorm:row").Register("gnat:site_scope", applySiteScope); err != nil {
		return err
	}
	if err := cb.Update().Before("gorm:update").Register("gnat:site_scope", applySiteScope); err != nil {
		return err
	}
	return cb.Delete().Before("gorm:delete").Register("gnat:site_scope", applySiteScope)
}

// ScopeToSite returns a handle that only ever sees one site's rows.
// Every read, update and delete on events, bot_hits, funnels and
// path_summaries made through it gets "site_id = <siteID>" added
// automatically, including queries written long after this one, so a
// new statistic can't forget the filter and quietly blend two sites.
//
// Reads of events also leave out events flagged Suspect, for the same
// reason: no statistic can forget to. Use IncludeSuspects for the few
// places that need to see them.
//
// The returned handle is safe to share and to start fresh chains from,
// like any other *gorm.DB.
func ScopeToSite(db *gorm.DB, siteID uint) *gorm.DB {
	return db.Set(siteScopeKey, siteID).Session(&gorm.Session{})
}

// IncludeSuspects returns a copy of a scoped handle that also sees
// events flagged Suspect. Only the Bots & AI panel needs this, to list
// the visitors that every other statistic leaves out.
func IncludeSuspects(db *gorm.DB) *gorm.DB {
	return db.Set(includeSuspectsKey, true).Session(&gorm.Session{})
}

func suspectsIncluded(db *gorm.DB) bool {
	v, ok := db.Get(includeSuspectsKey)
	if !ok {
		return false
	}
	included, _ := v.(bool)
	return included
}

// ScopedSiteID reports which site db was scoped to, if any.
func ScopedSiteID(db *gorm.DB) (uint, bool) {
	v, ok := db.Get(siteScopeKey)
	if !ok {
		return 0, false
	}
	id, ok := v.(uint)
	return id, ok
}

func applySiteScope(tx *gorm.DB) {
	if tx.Error != nil {
		return
	}
	id, ok := ScopedSiteID(tx)
	if !ok {
		return
	}
	table := tx.Statement.Table
	if !siteScopedTables[table] {
		return
	}
	exprs := []clause.Expression{
		clause.Eq{Column: clause.Column{Table: table, Name: "site_id"}, Value: id},
	}
	if table == "events" && !suspectsIncluded(tx) {
		exprs = append(exprs, clause.Eq{Column: clause.Column{Table: table, Name: "suspect"}, Value: false})
	}
	tx.Statement.AddClause(clause.Where{Exprs: exprs})
}
