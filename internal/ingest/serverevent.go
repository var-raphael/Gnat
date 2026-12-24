package ingest

import (
	"crypto/subtle"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/dracory/botdetect"
	"gorm.io/gorm"

	"github.com/var-raphael/gnat/internal/geo"
	"github.com/var-raphael/gnat/internal/storage"
)

// serverEventPayload is what a site's own server reports about one
// request it served. Crawlers (GPTBot, ClaudeBot and the like) fetch
// HTML without running JavaScript, so tracker.js never fires for them
// and only the server that served the page can say they came.
type serverEventPayload struct {
	Host      string     `json:"host"`       // site hostname, matched against GNAT_SITES
	Path      string     `json:"path"`       // request path
	UserAgent string     `json:"user_agent"` // the visitor's User-Agent header
	IP        string     `json:"ip"`         // the visitor's IP, as the server saw it
	Referrer  string     `json:"referrer"`
	Timestamp *time.Time `json:"timestamp"`
}

// ServerEventHandler serves POST /api/server-event. It is authenticated
// with GNAT_SERVER_KEY, a secret that lives only in the reporting
// server's environment (unlike the public tracker key), so unlike
// /api/event it can trust the IP and user agent in the payload.
//
// Only requests identified as bots are stored; human requests are
// acknowledged and discarded, since the JavaScript tracker already
// counts them and double-counting would inflate visitor numbers.
func ServerEventHandler(db *gorm.DB, serverKey string, geoClient *geo.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if serverKey == "" {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		key := r.Header.Get("X-Server-Key")
		if key == "" {
			if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
				key = strings.TrimPrefix(auth, "Bearer ")
			}
		}
		if subtle.ConstantTimeCompare([]byte(key), []byte(serverKey)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}

		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
		if err != nil {
			http.Error(w, "request body too large or unreadable", http.StatusBadRequest)
			return
		}
		var p serverEventPayload
		if err := json.Unmarshal(body, &p); err != nil {
			http.Error(w, "invalid json body", http.StatusBadRequest)
			return
		}
		p.Host = strings.ToLower(strings.TrimSpace(p.Host))
		if p.Host == "" || p.Path == "" || p.UserAgent == "" {
			http.Error(w, "host, path and user_agent are required", http.StatusBadRequest)
			return
		}

		var site storage.Site
		if err := db.Where("name = ? AND active = ?", p.Host, true).First(&site).Error; err != nil {
			http.Error(w, "unknown site: host must match GNAT_SITES", http.StatusNotFound)
			return
		}

		verdict := classifyUA(p.UserAgent)
		if !verdict.Bot && botdetect.IsBotPath(p.Path) {
			// Browsers never request things like /robots.txt or
			// /llms.txt, so a client that does is a bot even though
			// its user agent doesn't say so.
			verdict = botVerdict{Bot: true, Name: "Unidentified bot", Class: "other"}
		}

		w.Header().Set("Content-Type", "application/json")
		if !verdict.Bot {
			w.Write([]byte(`{"bot":false}`))
			return
		}

		ts := time.Now().UTC()
		if p.Timestamp != nil {
			ts = *p.Timestamp
		}
		ip := validIP(p.IP)
		verdict = checkImpostor(verdict, p.UserAgent, ip)

		recordBotHit(db, geoClient, botHitInput{
			SiteID:    site.ID,
			Source:    "server",
			Verdict:   verdict,
			Path:      p.Path,
			Referrer:  p.Referrer,
			UserAgent: p.UserAgent,
			IP:        ip,
			Timestamp: ts,
		})

		json.NewEncoder(w).Encode(map[string]any{
			"bot":   true,
			"name":  verdict.Name,
			"class": verdict.Class,
		})
	}
}
