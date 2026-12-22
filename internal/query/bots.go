package query

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/var-raphael/gnat/internal/dialect"
	"github.com/var-raphael/gnat/internal/storage"
)

// aiBotClasses are the botdetect classes counted as "AI": crawlers that
// collect training or search data ("ai") and agents that fetch a page
// because a person asked an assistant about it ("ai-user").
var aiBotClasses = []string{"ai", "ai-user"}

// suspectThreshold is the score at which a visitor is listed as
// suspected. The weak signals can't reach it alone, because each has
// innocent explanations (mobile browsers drop leave beacons, VPNs exit
// from datacenters, campuses share one IP), so they need company. The
// two strong ones, a bot user agent and a country hop, score the full 3.
const suspectThreshold = 3

const (
	maxSuspectedListed = 100
	maxRecentBotHits   = 50
)

type BotCount struct {
	Value string  `json:"value"`
	Count int64   `json:"count"`
	Pct   float64 `json:"pct"`
}

type BotAgent struct {
	Name     string `json:"name"`
	Class    string `json:"class"`
	Hits     int64  `json:"hits"`
	Paths    int64  `json:"paths"`
	LastSeen string `json:"last_seen"`
}

type BotDay struct {
	Date  string `json:"date"`
	AI    int64  `json:"ai"`
	Other int64  `json:"other"`
}

type BotHitRow struct {
	Timestamp  string `json:"timestamp"`
	Name       string `json:"name"`
	Class      string `json:"class"`
	Path       string `json:"path"`
	Country    string `json:"country"`
	Source     string `json:"source"`
	DataCenter bool   `json:"data_center"`
	UserAgent  string `json:"user_agent"`
}

// SuspectedVisitor is a visitor that passed itself off as a browser but
// behaves like a script, with the reasons it was flagged.
type SuspectedVisitor struct {
	ID        string   `json:"id"`
	FirstSeen string   `json:"first_seen"`
	Country   string   `json:"country"`
	Device    string   `json:"device"`
	Browser   string   `json:"browser"`
	OS        string   `json:"os"`
	Views     int64    `json:"views"`
	Score     int      `json:"score"`
	Reasons   []string `json:"reasons"`
}

// BotFilters narrows the identified-bot statistics. Values within a
// field are OR'd, fields are AND'd.
type BotFilters struct {
	Bot     []string
	Country []string
	Path    []string
}

func (f BotFilters) apply(q *gorm.DB) *gorm.DB {
	if len(f.Bot) > 0 {
		q = q.Where("bot_name IN ?", f.Bot)
	}
	if len(f.Country) > 0 {
		q = q.Where("country IN ?", f.Country)
	}
	if len(f.Path) > 0 {
		var conds []string
		var args []any
		for _, p := range f.Path {
			if strings.HasSuffix(p, "*") {
				conds = append(conds, "path LIKE ?")
				args = append(args, strings.TrimSuffix(p, "*")+"%")
			} else {
				conds = append(conds, "path = ?")
				args = append(args, p)
			}
		}
		q = q.Where("("+strings.Join(conds, " OR ")+")", args...)
	}
	return q
}

// BotOption is one bot the filter sheet can offer.
type BotOption struct {
	Name  string `json:"name"`
	Class string `json:"class"`
	Hits  int64  `json:"hits"`
}

type BotStats struct {
	// AllBots ignores the filters, so the choices don't shrink once one is picked.
	AllBots []BotOption `json:"all_bots"`

	// Bots that identified themselves (stored in bot_hits).
	TotalHits      int64 `json:"total_hits"`
	AIHits         int64 `json:"ai_hits"`
	IdentifiedBots int64 `json:"identified_bots"`
	// ServerIngest is true once any server-reported hit exists, so the
	// dashboard can explain why crawlers are missing until it's set up.
	ServerIngest bool `json:"server_ingest"`

	Classes   []BotCount  `json:"classes"`
	Agents    []BotAgent  `json:"agents"`
	Countries []BotCount  `json:"countries"`
	Paths     []BotCount  `json:"paths"`
	Timeline  []BotDay    `json:"timeline"`
	Recent    []BotHitRow `json:"recent"`

	// Visitors that look human but score as bots (stored in events).
	TotalVisitors      int64              `json:"total_visitors"`
	SuspectedVisitors  int64              `json:"suspected_visitors"`
	SuspectedPct       float64            `json:"suspected_pct"`
	SuspectedCountries []BotCount         `json:"suspected_countries"`
	Suspected          []SuspectedVisitor `json:"suspected"`
}

// BotsHandler returns GET /api/stats/bots?from=...&to=...
func BotsHandler(db *gorm.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		db, siteOK := siteScoped(db, w, r)
		if !siteOK {
			return
		}

		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		from, to, err := parseRange(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		q := r.URL.Query()
		stats, err := GetBotStats(db, from, to, BotFilters{
			Bot:     cleanValues(q["bot"]),
			Country: cleanValues(q["country"]),
			Path:    cleanValues(q["path"]),
		})
		if err != nil {
			http.Error(w, "query failed", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(stats)
	}
}

func GetBotStats(db *gorm.DB, from, to time.Time, filters ...BotFilters) (BotStats, error) {
	var f BotFilters
	if len(filters) > 0 {
		f = filters[0]
	}
	stats := BotStats{
		AllBots:            []BotOption{},
		Classes:            []BotCount{},
		Agents:             []BotAgent{},
		Countries:          []BotCount{},
		Paths:              []BotCount{},
		Timeline:           []BotDay{},
		Recent:             []BotHitRow{},
		SuspectedCountries: []BotCount{},
		Suspected:          []SuspectedVisitor{},
	}

	if err := identifiedBots(db, from, to, f, &stats); err != nil {
		return stats, err
	}
	if err := suspectedVisitors(db, from, to, &stats); err != nil {
		return stats, err
	}
	return stats, nil
}

// identifiedBots fills in everything that comes from the bot_hits table.
func identifiedBots(db *gorm.DB, from, to time.Time, f BotFilters, stats *BotStats) error {
	driver := db.Dialector.Name()
	const rng = "timestamp BETWEEN ? AND ?"
	hits := func() *gorm.DB { return f.apply(db.Table("bot_hits")) }

	var options []struct {
		BotName  string
		BotClass string
		Hits     int64
	}
	if err := db.Table("bot_hits").
		Select("bot_name, bot_class, count(*) as hits").
		Where(rng, from, to).
		Group("bot_name, bot_class").
		Order("hits DESC").
		Limit(100).
		Scan(&options).Error; err != nil {
		return err
	}
	for _, o := range options {
		stats.AllBots = append(stats.AllBots, BotOption{Name: o.BotName, Class: o.BotClass, Hits: o.Hits})
	}

	if err := hits().Where(rng, from, to).Count(&stats.TotalHits).Error; err != nil {
		return err
	}
	if err := hits().
		Where(rng+" AND bot_class IN ?", from, to, aiBotClasses).
		Count(&stats.AIHits).Error; err != nil {
		return err
	}
	if err := hits().Where(rng, from, to).
		Distinct("bot_name").Count(&stats.IdentifiedBots).Error; err != nil {
		return err
	}

	var serverHits int64
	if err := db.Table("bot_hits").Where("source = ?", "server").Count(&serverHits).Error; err != nil {
		return err
	}
	stats.ServerIngest = serverHits > 0

	if stats.TotalHits == 0 {
		return nil
	}

	// Breakdowns: bot class, country, path.
	breakdown := func(column string, extraWhere string, limit int) ([]BotCount, error) {
		var rows []countRow
		q := hits().
			Select(column+" as value, count(*) as count").
			Where(rng, from, to)
		if extraWhere != "" {
			q = q.Where(extraWhere)
		}
		err := q.Group(column).Order("count DESC").Limit(limit).Scan(&rows).Error
		if err != nil {
			return nil, err
		}
		out := make([]BotCount, 0, len(rows))
		for _, r := range rows {
			out = append(out, BotCount{Value: r.Value, Count: r.Count, Pct: pctOfTotal(r.Count, stats.TotalHits)})
		}
		return out, nil
	}

	var err error
	if stats.Classes, err = breakdown("bot_class", "", 20); err != nil {
		return err
	}
	if stats.Countries, err = breakdown("country", "country IS NOT NULL AND country <> ''", 10); err != nil {
		return err
	}
	if stats.Paths, err = breakdown("path", "path IS NOT NULL AND path <> ''", 10); err != nil {
		return err
	}

	// Per-bot table.
	var agentRows []struct {
		BotName  string
		BotClass string
		Hits     int64
		Paths    int64
		LastSeen string
	}
	err = hits().
		Select("bot_name, bot_class, count(*) as hits, count(distinct path) as paths, MAX(timestamp) as last_seen").
		Where(rng, from, to).
		Group("bot_name, bot_class").
		Order("hits DESC").
		Limit(30).
		Scan(&agentRows).Error
	if err != nil {
		return err
	}
	for _, a := range agentRows {
		seen := a.LastSeen
		if t, perr := parseAggregateTime(a.LastSeen); perr == nil {
			seen = t.Format("2006-01-02 15:04:05")
		}
		stats.Agents = append(stats.Agents, BotAgent{
			Name: a.BotName, Class: a.BotClass, Hits: a.Hits, Paths: a.Paths, LastSeen: seen,
		})
	}

	// Daily timeline, AI vs everything else.
	var dayRows []struct {
		Day  string
		Flag int
		N    int64
	}
	err = hits().
		Select(dialect.DateTrunc(driver, "timestamp")+" as day, CASE WHEN bot_class IN ('ai','ai-user') THEN 1 ELSE 0 END as flag, count(*) as n").
		Where(rng, from, to).
		Group("day, flag").
		Scan(&dayRows).Error
	if err != nil {
		return err
	}
	byDay := make(map[string]*BotDay)
	for _, r := range dayRows {
		d, ok := byDay[r.Day]
		if !ok {
			d = &BotDay{Date: r.Day}
			byDay[r.Day] = d
		}
		if r.Flag == 1 {
			d.AI += r.N
		} else {
			d.Other += r.N
		}
	}
	for day := from; !day.After(to); day = day.AddDate(0, 0, 1) {
		key := day.Format("2006-01-02")
		if d, ok := byDay[key]; ok {
			stats.Timeline = append(stats.Timeline, *d)
		} else {
			stats.Timeline = append(stats.Timeline, BotDay{Date: key})
		}
	}

	// Most recent hits.
	var recent []struct {
		Timestamp  time.Time
		BotName    string
		BotClass   string
		Path       string
		Country    string
		Source     string
		UserAgent  string
		DataCenter *bool
	}
	err = hits().
		Select("timestamp, bot_name, bot_class, COALESCE(path,'') as path, COALESCE(country,'') as country, source, COALESCE(user_agent,'') as user_agent, data_center").
		Where(rng, from, to).
		Order("timestamp DESC").
		Limit(maxRecentBotHits).
		Scan(&recent).Error
	if err != nil {
		return err
	}
	for _, r := range recent {
		stats.Recent = append(stats.Recent, BotHitRow{
			Timestamp:  r.Timestamp.Format("2006-01-02 15:04:05"),
			Name:       r.BotName,
			Class:      r.BotClass,
			Path:       r.Path,
			Country:    r.Country,
			Source:     r.Source,
			DataCenter: r.DataCenter != nil && *r.DataCenter,
			UserAgent:  r.UserAgent,
		})
	}
	return nil
}

// suspectedVisitors scores every visitor in the range on how much their
// behavior looks scripted, and fills in the suspected-visitor fields.
//
// The signals, and why each is only a signal:
//
//	+3 user agent was already flagged as a bot (older events, from
//	   before bots were split out at ingest)
//	+2 request came from a datacenter IP range (VPN users do too)
//	+2 no leave signal (pageview_end) and no heartbeat, more than 10
//	   minutes after arriving (some mobile browsers drop the beacon)
//	+1 left in 1 second or less (people bounce too)
//	+1 five or more distinct visitors share one IP hash (campus and
//	   mobile-carrier NAT do this legitimately)
//	+3 requests under one visitor id came from different countries
//	   within two minutes (set at ingest, see ingest.flagCountryHop;
//	   scripts behind rotating proxies do this, people don't)
//
// A visitor is listed at suspectThreshold. Most signals alone fall short
// of it, so they need company; a bot user agent or a country hop doesn't.
//
// Visitors flagged for a country hop are left out of every other
// statistic, so this is where they stay visible.
func suspectedVisitors(db *gorm.DB, from, to time.Time, stats *BotStats) error {
	db = storage.IncludeSuspects(db)

	var pvs []struct {
		DistinctID  string
		Timestamp   time.Time
		Country     string
		VisitorHash string
		DataCenter  *bool
		Suspect     bool
		DeviceType  string
		Browser     string
		OS          string
	}
	err := db.Table("events").
		Select("distinct_id, timestamp, COALESCE(country,'') as country, COALESCE(visitor_hash,'') as visitor_hash, data_center, suspect, COALESCE(device_type,'') as device_type, COALESCE(browser,'') as browser, COALESCE(os,'') as os").
		Where("event_name = ? AND timestamp BETWEEN ? AND ?", "pageview", from, to).
		Order("timestamp").
		Scan(&pvs).Error
	if err != nil {
		return err
	}

	var endRows []struct {
		DistinctID string
		Properties string
	}
	err = db.Table("events").
		Select("distinct_id, properties").
		Where("event_name = ? AND timestamp BETWEEN ? AND ?", "pageview_end", from, to).
		Scan(&endRows).Error
	if err != nil {
		return err
	}

	var hbRows []struct{ DistinctID string }
	err = db.Table("events").
		Select("distinct_id").
		Where("event_name = ? AND timestamp BETWEEN ? AND ?", "heartbeat", from, to).
		Group("distinct_id").
		Scan(&hbRows).Error
	if err != nil {
		return err
	}

	hasEnd := make(map[string]bool)
	maxSecs := make(map[string]float64)
	for _, r := range endRows {
		hasEnd[r.DistinctID] = true
		var p struct {
			Timespent *float64 `json:"timespent"`
		}
		if json.Unmarshal([]byte(r.Properties), &p) == nil && p.Timespent != nil && *p.Timespent > maxSecs[r.DistinctID] {
			maxSecs[r.DistinctID] = *p.Timespent
		}
	}
	hasHeartbeat := make(map[string]bool, len(hbRows))
	for _, r := range hbRows {
		hasHeartbeat[r.DistinctID] = true
	}

	type visitor struct {
		first      time.Time
		country    string
		device     string
		browser    string
		os         string
		hash       string
		views      int64
		dataCenter bool
		botUA      bool
		hopped     bool
	}
	visitors := make(map[string]*visitor)
	idsPerHash := make(map[string]map[string]struct{})

	for _, pv := range pvs {
		v, ok := visitors[pv.DistinctID]
		if !ok {
			v = &visitor{first: pv.Timestamp, device: pv.DeviceType, browser: pv.Browser, os: pv.OS, hash: pv.VisitorHash}
			visitors[pv.DistinctID] = v
		}
		v.views++
		if v.country == "" {
			v.country = pv.Country
		}
		if pv.DataCenter != nil && *pv.DataCenter {
			v.dataCenter = true
		}
		if pv.DeviceType == "bot" {
			v.botUA = true
		}
		if pv.Suspect {
			v.hopped = true
		}
		if pv.VisitorHash != "" {
			set, ok := idsPerHash[pv.VisitorHash]
			if !ok {
				set = make(map[string]struct{})
				idsPerHash[pv.VisitorHash] = set
			}
			set[pv.DistinctID] = struct{}{}
		}
	}

	stats.TotalVisitors = int64(len(visitors))
	now := time.Now().UTC()

	var suspected []SuspectedVisitor
	byCountry := make(map[string]int64)

	for id, v := range visitors {
		score := 0
		var reasons []string

		if v.botUA {
			score += 3
			reasons = append(reasons, "Bot user agent")
		}
		if v.hopped {
			score += 3
			reasons = append(reasons, "Country changed during the visit")
		}
		if v.dataCenter {
			score += 2
			reasons = append(reasons, "Datacenter IP")
		}
		if !hasEnd[id] && !hasHeartbeat[id] && now.Sub(v.first) > 10*time.Minute {
			score += 2
			reasons = append(reasons, "Never sent a leave signal")
		} else if hasEnd[id] && maxSecs[id] <= 1 {
			score++
			reasons = append(reasons, "Left within 1 second")
		}
		if fan := len(idsPerHash[v.hash]); v.hash != "" && fan >= 5 {
			score++
			reasons = append(reasons, fmt.Sprintf("%d visitors from one IP", fan))
		}

		if score < suspectThreshold {
			continue
		}
		suspected = append(suspected, SuspectedVisitor{
			ID:        shortID(id),
			FirstSeen: v.first.Format("2006-01-02 15:04:05"),
			Country:   v.country,
			Device:    v.device,
			Browser:   v.browser,
			OS:        v.os,
			Views:     v.views,
			Score:     score,
			Reasons:   reasons,
		})
		if v.country != "" {
			byCountry[v.country]++
		}
	}

	stats.SuspectedVisitors = int64(len(suspected))
	stats.SuspectedPct = pctOfTotal(stats.SuspectedVisitors, stats.TotalVisitors)

	for country, n := range byCountry {
		stats.SuspectedCountries = append(stats.SuspectedCountries, BotCount{
			Value: country, Count: n, Pct: pctOfTotal(n, stats.SuspectedVisitors),
		})
	}
	sort.Slice(stats.SuspectedCountries, func(i, j int) bool {
		a, b := stats.SuspectedCountries[i], stats.SuspectedCountries[j]
		if a.Count != b.Count {
			return a.Count > b.Count
		}
		return a.Value < b.Value
	})
	if len(stats.SuspectedCountries) > 10 {
		stats.SuspectedCountries = stats.SuspectedCountries[:10]
	}

	sort.Slice(suspected, func(i, j int) bool {
		if suspected[i].Score != suspected[j].Score {
			return suspected[i].Score > suspected[j].Score
		}
		return suspected[i].FirstSeen > suspected[j].FirstSeen
	})
	if len(suspected) > maxSuspectedListed {
		suspected = suspected[:maxSuspectedListed]
	}
	if suspected != nil {
		stats.Suspected = suspected
	}
	return nil
}
