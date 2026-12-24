package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/joho/godotenv"

	"github.com/var-raphael/gnat/internal/auth"
	"github.com/var-raphael/gnat/internal/botverify"
	"github.com/var-raphael/gnat/internal/config"
	"github.com/var-raphael/gnat/internal/geo"
	"github.com/var-raphael/gnat/internal/ingest"
	gnatmcp "github.com/var-raphael/gnat/internal/mcp"
	"github.com/var-raphael/gnat/internal/query"
	"github.com/var-raphael/gnat/internal/storage"
	"github.com/var-raphael/gnat/internal/update"
	"github.com/var-raphael/gnat/web"
)

// version is stamped at build time by the release workflow
// (-ldflags "-X main.version=<tag>"). A plain `go build` or `go run`
// leaves it as "dev", which switches update checks off.
var version = "dev"

func main() {
	// Handled before anything else (no .env, no database) so the
	// self-updater can safely ask a freshly downloaded binary who it is.
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "--version", "-version", "version", "-v":
			fmt.Printf("gnat %s\n", version)
			return
		}
	}

	if err := godotenv.Load(); err != nil {
		log.Println("no .env file found, using existing environment")
	}

	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("config error: %v", err)
	}

	db, err := storage.Open(cfg.Database)
	if err != nil {
		log.Fatalf("storage error: %v", err)
	}

	if err := storage.AutoMigrate(db); err != nil {
		log.Fatalf("migration error: %v", err)
	}

	if err := storage.SyncSites(db, cfg.Sites); err != nil {
		log.Fatalf("site sync error: %v", err)
	}

	policy, err := update.ParsePolicy(cfg.AutoUpdate)
	if err != nil {
		log.Fatalf("config error: %v", err)
	}
	updater := update.New(update.Config{
		Current: version,
		Policy:  policy,
	})
	updater.Start(context.Background())

	botverify.Default.Start(context.Background())

	geoClient := geo.NewClient()

	ingest.SetIPHeader(cfg.IPHeader)

	sessionStore := auth.NewSessionStore()
	dashAuth := auth.NewDashboardAuth(cfg.DashboardPassword, sessionStore, cfg.Server.PublicURL)
	mcpTokenStore := auth.NewMcpTokenStore(db)

	log.Printf("gnat %s starting on :%d (db: %s, sites: %v)", version, cfg.Server.BindPort, cfg.Database.Driver, cfg.Sites)

	mux := http.NewServeMux()

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		http.Redirect(w, r, "/dashboard", http.StatusFound)
	})

	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("ok"))
	})

	mux.HandleFunc("/api/event", ingest.Handler(db, cfg.APIKey, geoClient))
	mux.HandleFunc("/api/server-event", ingest.ServerEventHandler(db, cfg.ServerKey, geoClient))

	mux.HandleFunc("/api/dashboard/login", dashAuth.LoginHandler())
	mux.HandleFunc("/api/dashboard/logout", dashAuth.LogoutHandler())
	mux.HandleFunc("/api/dashboard/session", dashAuth.SessionHandler())

	mux.HandleFunc("/api/sites", dashAuth.RequireSession(query.SitesHandler(db)))

	mux.HandleFunc("/api/stats/pageviews", dashAuth.RequireSession(query.PageviewsHandler(db)))
	mux.HandleFunc("/api/stats/events", dashAuth.RequireSession(query.EventsHandler(db)))
	mux.HandleFunc("/api/stats/referrers", dashAuth.RequireSession(query.ReferrersHandler(db)))
	mux.HandleFunc("/api/stats/funnels", dashAuth.RequireSession(query.FunnelResultsHandler(db)))
	mux.HandleFunc("/api/stats/funnels-adhoc", dashAuth.RequireSession(query.FunnelsHandler(db)))
	mux.HandleFunc("/api/stats/paths", dashAuth.RequireSession(query.PathsHandler(db)))
	mux.HandleFunc("/api/stats/retention", dashAuth.RequireSession(query.RetentionHandler(db)))
	mux.HandleFunc("/api/stats/countries", dashAuth.RequireSession(query.CountriesHandler(db)))
	mux.HandleFunc("/api/stats/country-detail", dashAuth.RequireSession(query.CountryDetailHandler(db)))
	mux.HandleFunc("/api/stats/detail", dashAuth.RequireSession(query.DetailHandler(db)))
	mux.HandleFunc("/api/stats/bots", dashAuth.RequireSession(query.BotsHandler(db)))
	mux.HandleFunc("/api/stats/devices", dashAuth.RequireSession(query.DevicesHandler(db)))
	mux.HandleFunc("/api/stats/browsers", dashAuth.RequireSession(query.BrowsersHandler(db)))
	mux.HandleFunc("/api/stats/os", dashAuth.RequireSession(query.OSHandler(db)))
	mux.HandleFunc("/api/stats/pages", dashAuth.RequireSession(query.TopPagesHandler(db)))
	mux.HandleFunc("/api/stats/traffic-sources", dashAuth.RequireSession(query.TrafficSourcesHandler(db)))
	mux.HandleFunc("/api/stats/not-found-paths", dashAuth.RequireSession(query.NotFoundPathsHandler(db)))
	mux.HandleFunc("/api/stats/outbound", dashAuth.RequireSession(query.OutboundHandler(db)))
	mux.HandleFunc("/api/stats/custom-events", dashAuth.RequireSession(query.CustomEventsHandler(db)))

	// A page is flagged as slow past this many milliseconds; the
	// dashboard can try another value per request.
	defaultSlowMS := query.ClampSlowThresholdMS(int64(cfg.Performance.SlowPageSeconds * 1000))
	mux.HandleFunc("/api/stats/health", dashAuth.RequireSession(query.HealthHandler(db, defaultSlowMS)))
	mux.HandleFunc("/api/stats/summary", dashAuth.RequireSession(query.StatsSummaryHandler(db)))
	mux.HandleFunc("/api/stats/live", dashAuth.RequireSession(query.LiveVisitorsHandler(db)))
	mux.HandleFunc("/api/export", dashAuth.RequireSession(query.ExportHandler(db)))
	mux.HandleFunc("/api/event-names", dashAuth.RequireSession(query.EventNamesHandler(db)))
	mux.HandleFunc("/api/shares", dashAuth.RequireSession(query.ShareAdminHandler(db)))
	mux.HandleFunc("GET /api/share/{token}/{endpoint...}", query.SharedHandler(db, map[string]http.HandlerFunc{
		"stats/pageviews": query.PageviewsHandler(db),
		"stats/referrers": query.ReferrersHandler(db),
		"stats/funnels": query.FunnelResultsHandler(db),
		"stats/retention": query.RetentionHandler(db),
		"stats/countries": query.CountriesHandler(db),
		"stats/country-detail": query.CountryDetailHandler(db),
		"stats/detail": query.DetailHandler(db),
		"stats/devices": query.DevicesHandler(db),
		"stats/browsers": query.BrowsersHandler(db),
		"stats/os": query.OSHandler(db),
		"stats/pages": query.TopPagesHandler(db),
		"stats/traffic-sources": query.TrafficSourcesHandler(db),
		"stats/custom-events": query.CustomEventsHandler(db),
		"stats/summary": query.StatsSummaryHandler(db),
		"stats/live": query.LiveVisitorsHandler(db),
		"stats/not-found-paths": query.NotFoundPathsHandler(db),
		"stats/outbound": query.OutboundHandler(db),
		"stats/health": query.HealthHandler(db, defaultSlowMS),
	}))
	mux.HandleFunc("GET /share/{token}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("Referrer-Policy", "no-referrer")
		serveDashboard(w, r)
	})
	mux.HandleFunc("/api/funnels", dashAuth.RequireSession(query.FunnelDefsHandler(db)))
	mux.HandleFunc("/api/funnels/{id}", dashAuth.RequireSession(query.FunnelDefHandler(db)))

	mux.HandleFunc("/api/dashboard/update", dashAuth.RequireSession(updater.Handler()))
	mux.HandleFunc("/api/dashboard/mcp-token", dashAuth.RequireSession(auth.McpTokenStatusHandler(mcpTokenStore)))
	mux.HandleFunc("/api/dashboard/mcp-token/generate", dashAuth.RequireSession(auth.McpTokenGenerateHandler(mcpTokenStore)))

	mcpHandler := gnatmcp.Handler(db, defaultSlowMS, func(h http.HandlerFunc) http.HandlerFunc {
		return auth.McpTokenMiddleware(mcpTokenStore, h)
	})
	mux.Handle("/mcp/sse", mcpHandler)
	mux.Handle("/mcp/{token}/sse", mcpHandler)

	// Dashboard assets are compiled into the binary via web.Files
	// (see web/embed.go), not read from disk, so the release archive
	// needs nothing beyond the gnat binary itself to serve any of
	// these routes correctly, regardless of the working directory
	// the binary is launched from.
	mux.HandleFunc("/tracker.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/javascript")
		// Sites embed this URL themselves, so it can't carry a version:
		// make browsers check back instead.
		w.Header().Set("Cache-Control", "no-cache")
		serveEmbedded(w, r, "static/tracker.js")
	})

	mux.HandleFunc("/dashboard", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		serveDashboard(w, r)
	})
	mux.HandleFunc("/dashboard.css", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/css")
		serveEmbedded(w, r, "static/dashboard.css")
	})
	mux.HandleFunc("/dashboard.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/javascript")
		serveEmbedded(w, r, "static/dashboard.js")
	})

	mux.HandleFunc("/country-tiers.json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		serveEmbedded(w, r, "static/country-tiers.json")
	})

	mux.HandleFunc("/alpine.min.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/javascript")
		serveEmbedded(w, r, "static/alpine.min.js")
	})

	addr := ":" + strconv.Itoa(cfg.Server.BindPort)
	if err := http.ListenAndServe(addr, mux); err != nil {
		log.Fatalf("server error: %v", err)
	}
}

// serveDashboard writes the dashboard page with a fresh query string on
// its own scripts and stylesheet, so a browser never runs old ones
// against a new binary.
func serveDashboard(w http.ResponseWriter, r *http.Request) {
	data, err := web.Files.ReadFile("templates/dashboard.html")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	v := "?v=" + strconv.FormatInt(time.Now().UnixNano(), 36)
	w.Header().Set("Cache-Control", "no-store")
	strings.NewReplacer(
		`"/dashboard.css"`, `"/dashboard.css`+v+`"`,
		`"/dashboard.js"`, `"/dashboard.js`+v+`"`,
		`"/alpine.min.js"`, `"/alpine.min.js`+v+`"`,
	).WriteString(w, string(data))
}

// serveEmbedded writes a file from the embedded web.Files filesystem
// (see web/embed.go) to the response. path is relative to web/, e.g.
// "static/dashboard.css" or "templates/dashboard.html".
func serveEmbedded(w http.ResponseWriter, r *http.Request, path string) {
	data, err := web.Files.ReadFile(path)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Write(data)
}
