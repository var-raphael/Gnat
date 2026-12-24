package ingest

import (
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/dracory/botdetect"
	"gorm.io/gorm"

	"github.com/var-raphael/gnat/internal/botverify"
	"github.com/var-raphael/gnat/internal/geo"
	"github.com/var-raphael/gnat/internal/storage"
)

// botVerdict is what Gnat concluded about a request's user agent.
type botVerdict struct {
	Bot   bool
	Name  string
	Class string // "ai", "ai-user", "search", "scraper", ... (botdetect's classes)
}

// classifyUA asks botdetect whether a user agent is a known bot. It
// only catches clients that identify themselves; the behavioral
// scoring in the query package handles the ones that don't.
func classifyUA(ua string) botVerdict {
	d := botdetect.Detect(ua)
	if !d.Bot {
		return botVerdict{}
	}
	v := botVerdict{Bot: true, Name: d.Name, Class: string(d.Class)}
	if v.Name == "" {
		v.Name = "Unknown bot"
	}
	if v.Class == "" {
		v.Class = "other"
	}
	return v
}

// checkImpostor reclassifies a hit that uses a bot's name from an
// address its operator doesn't publish. "spoofed" is outside the AI
// classes, so AI counts leave it out.
func checkImpostor(v botVerdict, ua, ip string) botVerdict {
	if botverify.Default.Impostor(ua, ip) {
		v.Class = "spoofed"
	}
	return v
}

// isDataCenter reports whether ip belongs to a hosting/cloud range.
func isDataCenter(ip string) bool {
	return ip != "" && botdetect.IsDataCenterIP(ip)
}

// pageviewFields pulls the path and referrer out of a pageview's
// properties JSON.
func pageviewFields(props json.RawMessage) (path, referrer string) {
	var p struct {
		Path     string  `json:"path"`
		Referrer *string `json:"referrer"`
	}
	if json.Unmarshal(props, &p) != nil {
		return "", ""
	}
	if p.Referrer != nil {
		referrer = *p.Referrer
	}
	return p.Path, referrer
}

type botHitInput struct {
	SiteID    uint
	Source    string // "js" or "server"
	Verdict   botVerdict
	Path      string
	Referrer  string
	UserAgent string
	IP        string
	Timestamp time.Time
}

// recordBotHit stores one bot request. The raw IP is hashed (same salted
// daily hash as events) and only used in memory for the country lookup.
func recordBotHit(db *gorm.DB, geoClient *geo.Client, in botHitInput) {
	in.Verdict = checkImpostor(in.Verdict, in.UserAgent, in.IP)
	hit := storage.BotHit{
		SiteID:      in.SiteID,
		Source:      in.Source,
		BotName:     clip(in.Verdict.Name, 255),
		BotClass:    clip(in.Verdict.Class, 64),
		Path:        clip(in.Path, 1024),
		Referrer:    clip(in.Referrer, 1024),
		UserAgent:   clip(in.UserAgent, 512),
		VisitorHash: hashVisitorIP(in.IP),
		DataCenter:  in.IP != "" && in.IP != devFallbackIP && isDataCenter(in.IP),
		Timestamp:   in.Timestamp,
	}
	if err := db.Create(&hit).Error; err != nil {
		return
	}
	if geoClient != nil && in.IP != "" && in.IP != devFallbackIP {
		id, ip := hit.ID, in.IP
		go func() {
			country := cachedCountry(geoClient, ip)
			if country == "" {
				return
			}
			db.Model(&storage.BotHit{}).Where("id = ?", id).Update("country", country)
		}()
	}
}

// clip shortens s to at most n bytes without splitting a UTF-8
// character, which Postgres would reject.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "")
}

// A crawler can request hundreds of pages from one IP in a minute, and
// each country lookup is a call to a third-party API, so lookups are
// remembered per IP for the life of the process (bounded).
var (
	countryCacheMu sync.Mutex
	countryCache   = make(map[string]string)
)

const countryCacheMax = 10000

func cachedCountry(geoClient *geo.Client, ip string) string {
	countryCacheMu.Lock()
	c, ok := countryCache[ip]
	countryCacheMu.Unlock()
	if ok {
		return c
	}

	c = geoClient.Lookup(ip)
	if c == "" {
		// Don't remember failures: the lookup services are flaky and
		// a miss shouldn't stick for the life of the process.
		return ""
	}

	countryCacheMu.Lock()
	if len(countryCache) >= countryCacheMax {
		countryCache = make(map[string]string)
	}
	countryCache[ip] = c
	countryCacheMu.Unlock()
	return c
}
