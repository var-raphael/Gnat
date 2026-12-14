package storage

import "gorm.io/gorm"

// SyncSites makes the Site table match GNAT_SITES:
//
//   - every listed domain gets a row (created if new) and is switched on;
//   - every site that is no longer listed is switched off.
//
// A switched-off site stops accepting events (see ingest) and disappears
// from the dashboard and MCP tools, but nothing is deleted: its history
// stays in the database, and listing the domain again brings it all back.
// An env var edit should never be able to destroy data.
//
// Safe to call on every startup.
func SyncSites(db *gorm.DB, sites []string) error {
	for _, domain := range sites {
		site := Site{Name: domain}
		if err := db.Where(Site{Name: domain}).FirstOrCreate(&site).Error; err != nil {
			return err
		}
	}
	if len(sites) == 0 {
		// Config validation requires at least one site; if that ever
		// changes, an empty list must not silently switch everything off.
		return nil
	}
	if err := db.Model(&Site{}).Where("name IN ?", sites).Update("active", true).Error; err != nil {
		return err
	}
	return db.Model(&Site{}).Where("name NOT IN ?", sites).Update("active", false).Error
}
