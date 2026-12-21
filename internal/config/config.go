package config

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
)

type ServerConfig struct {
	BindPort  int
	PublicURL string
}

type DatabaseConfig struct {
	Driver   string // sqlite, postgres, mysql
	Path     string // used for sqlite
	URL      string // postgres connection string, replaces the fields below when set
	MaxConns int    // 0 means no limit
	Host     string
	Port     int
	User     string
	Password string
	DBName   string
	SSLMode  string // postgres only, defaults to "disable"
}

type RetentionConfig struct {
	RawEventsDays int
}

// The slowest a page may be before it is flagged as slow, in seconds.
// GNAT_SLOW_PAGE_SECONDS sets the default; the dashboard lets anyone
// try another value without touching the config.
const (
	DefaultSlowPageSeconds = 5.0
	MinSlowPageSeconds     = 0.5
	MaxSlowPageSeconds     = 120.0
)

type PerformanceConfig struct {
	SlowPageSeconds float64
}

type AIConfig struct {
	Provider string // anthropic, openai, mistral, ollama
	Model    string
}

// Config holds every setting Gnat needs, sourced entirely from
// environment variables. There is no config file: secrets and settings
// living in one place, rather than split across a yaml file and env
// overrides, is a deliberate security/simplicity choice.
type Config struct {
	Server    ServerConfig
	Database  DatabaseConfig
	Retention RetentionConfig
	AI        AIConfig

	// Performance holds the page-speed settings (see PerformanceConfig).
	Performance PerformanceConfig

	// APIKey authorizes writes to /api/event only. It is never used to
	// protect the dashboard or stats endpoints — see DashboardPassword.
	APIKey string

	// DashboardPassword gates the dashboard page and every /api/stats
	// and /api/export endpoint. Deliberately separate from APIKey so
	// rotating one never affects the other.
	DashboardPassword string

	// ServerKey authorizes /api/server-event, the endpoint a site's own
	// server calls to report requests (crawlers never run the tracker
	// script, so only the server sees them). It is a secret that lives in
	// server environment variables and is never shipped to a browser,
	// unlike APIKey, which is public by design. Optional: when empty the
	// endpoint is disabled.
	ServerKey string

	// IPHeader controls where the client IP comes from. Empty means
	// auto (CF-Connecting-IP, then True-Client-IP, then the last
	// X-Forwarded-For entry, then the socket address). "remote" uses
	// only the socket address, for gnat exposed directly to the internet.
	// Any other value names a single trusted header, e.g. "Fly-Client-IP".
	IPHeader string

	// AutoUpdate is the raw GNAT_AUTO_UPDATE value: "true" follows the
	// latest release, "false" (or unset) only shows a notice, and a
	// version such as "v1.2.3" pins Gnat to exactly that version. It's
	// parsed by update.ParsePolicy.
	AutoUpdate string

	// Sites is the operator-controlled allowlist of domains permitted
	// to send events, e.g. "example.com,app.example.com". Incoming
	// events are matched against this list via the Origin header; any
	// origin not on this list is silently dropped at ingest.
	Sites []string

	// aiAPIKey is sourced only from its own env var, deliberately kept
	// unexported so nothing accidentally logs or serializes it alongside
	// the rest of Config.
	aiAPIKey string
}

// Load builds Config entirely from environment variables and validates
// the result. It does not read any file itself; call godotenv.Load()
// earlier in main() if you want local .env support, this function only
// ever looks at the process environment.
func Load() (*Config, error) {
	slowPageSeconds, err := parseSlowPageSeconds(os.Getenv("GNAT_SLOW_PAGE_SECONDS"))
	if err != nil {
		return nil, fmt.Errorf("invalid config: %w", err)
	}

	cfg := &Config{
		Performance: PerformanceConfig{SlowPageSeconds: slowPageSeconds},
		Server: ServerConfig{
			// PORT takes priority when present: most PaaS hosts
			// (Render, Heroku, Railway) inject PORT and require the
			// app to bind to whatever value they assign, which can
			// vary per deploy. GNAT_BIND_PORT remains the primary
			// setting for self-hosted use, where there is no
			// platform-injected PORT and the operator picks the
			// port explicitly.
			BindPort:  envInt("PORT", envInt("GNAT_BIND_PORT", 8080)),
			PublicURL: envString("GNAT_PUBLIC_URL", "http://localhost:8080"),
		},
		Database: DatabaseConfig{
			Driver:   envString("GNAT_DB_DRIVER", "sqlite"),
			Path:     envString("GNAT_DB_PATH", "./analytics.db"),
			Host:     envString("GNAT_DB_HOST", ""),
			Port:     envInt("GNAT_DB_PORT", 0),
			User:     envString("GNAT_DB_USER", ""),
			Password: envString("GNAT_DB_PASSWORD", ""),
			DBName:   envString("GNAT_DB_NAME", ""),
			SSLMode:  envString("GNAT_DB_SSLMODE", "disable"),
			URL:      os.Getenv("GNAT_DB_URL"),
			MaxConns: envInt("GNAT_DB_MAX_CONNS", 0),
		},
		Retention: RetentionConfig{
			RawEventsDays: envInt("GNAT_RETENTION_RAW_EVENTS_DAYS", 0),
		},
		AI: AIConfig{
			Provider: envString("GNAT_AI_PROVIDER", ""),
			Model:    envString("GNAT_AI_MODEL", ""),
		},
		APIKey:            os.Getenv("GNAT_API_KEY"),
		DashboardPassword: os.Getenv("GNAT_DASHBOARD_PASSWORD"),
		ServerKey:         os.Getenv("GNAT_SERVER_KEY"),
		IPHeader:          strings.TrimSpace(os.Getenv("GNAT_IP_HEADER")),
		AutoUpdate:        strings.TrimSpace(os.Getenv("GNAT_AUTO_UPDATE")),
		Sites:             parseSites(os.Getenv("GNAT_SITES")),
		aiAPIKey:          os.Getenv("GNAT_AI_API_KEY"),
	}

	if cfg.Database.URL != "" && os.Getenv("GNAT_DB_DRIVER") == "" {
		cfg.Database.Driver = "postgres"
	}

	if err := cfg.validate(); err != nil {
		return nil, fmt.Errorf("invalid config: %w", err)
	}

	return cfg, nil
}

// parseSlowPageSeconds reads GNAT_SLOW_PAGE_SECONDS. Unset means the
// default. A value that isn't a sensible number is an error rather than
// a silent fallback: someone who typed "10s" or "0" should find out at
// startup, not wonder why pages are flagged at 5.
func parseSlowPageSeconds(raw string) (float64, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return DefaultSlowPageSeconds, nil
	}
	f, err := strconv.ParseFloat(raw, 64)
	if err != nil || !(f >= MinSlowPageSeconds && f <= MaxSlowPageSeconds) {
		return 0, fmt.Errorf("GNAT_SLOW_PAGE_SECONDS must be a number of seconds between %g and %g (got %q)",
			MinSlowPageSeconds, MaxSlowPageSeconds, raw)
	}
	return f, nil
}

func envString(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envInt(key string, def int) int {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	parsed, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return parsed
}

// parseSites splits a comma-separated domain list into a clean slice,
// trimming whitespace, lower-casing, and dropping empty or repeated
// entries (e.g. from trailing commas or accidental double commas).
func parseSites(raw string) []string {
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	sites := make([]string, 0, len(parts))
	seen := make(map[string]bool, len(parts))
	for _, p := range parts {
		// Lower-cased because ingest matches the browser's Origin host,
		// which is always lower-case, against these names.
		p = strings.ToLower(strings.TrimSpace(p))
		if p != "" && !seen[p] {
			seen[p] = true
			sites = append(sites, p)
		}
	}
	return sites
}

// validate fails fast on any missing setting that would otherwise leave
// Gnat running in a silently broken or insecure state: no ingest key
// means anyone could write events, no dashboard password means anyone
// could read them, and no sites means every event would be dropped with
// no way to tell why, same as never registering a property with any
// other analytics tool.
func (c *Config) validate() error {
	if c.APIKey == "" {
		return fmt.Errorf("GNAT_API_KEY must be set")
	}
	if c.DashboardPassword == "" {
		return fmt.Errorf("GNAT_DASHBOARD_PASSWORD must be set")
	}
	if c.ServerKey != "" {
		if len(c.ServerKey) < 16 {
			return fmt.Errorf("GNAT_SERVER_KEY must be at least 16 characters")
		}
		if c.ServerKey == c.APIKey {
			return fmt.Errorf("GNAT_SERVER_KEY must differ from GNAT_API_KEY: one is public, the other is a secret")
		}
	}
	if len(c.Sites) == 0 {
		return fmt.Errorf("GNAT_SITES must be set to at least one domain (comma-separated for more), e.g. GNAT_SITES=example.com")
	}

	if c.Database.MaxConns < 0 {
		return fmt.Errorf("GNAT_DB_MAX_CONNS must be 0 or greater")
	}

	switch c.Database.Driver {
	case "sqlite":
		// path has a default, nothing further required
	case "postgres":
		if c.Database.URL != "" {
			if err := validatePostgresURL(c.Database.URL); err != nil {
				return err
			}
		} else if c.Database.Host == "" || c.Database.User == "" || c.Database.DBName == "" {
			return fmt.Errorf("postgres requires GNAT_DB_URL, or GNAT_DB_HOST, GNAT_DB_USER, and GNAT_DB_NAME")
		}
	case "mysql":
		if c.Database.URL != "" {
			return fmt.Errorf("GNAT_DB_URL only supports postgres")
		}
		if c.Database.Host == "" || c.Database.User == "" || c.Database.DBName == "" {
			return fmt.Errorf("mysql requires GNAT_DB_HOST, GNAT_DB_USER, and GNAT_DB_NAME")
		}
	default:
		return fmt.Errorf("unsupported GNAT_DB_DRIVER: %s", c.Database.Driver)
	}

	return nil
}

// validatePostgresURL never echoes the URL or the parser error back,
// because both would put the password in the logs.
func validatePostgresURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("GNAT_DB_URL is not a valid URL (special characters in the password must be percent-encoded)")
	}
	if u.Scheme != "postgres" && u.Scheme != "postgresql" {
		return fmt.Errorf("GNAT_DB_URL must start with postgres:// or postgresql://")
	}
	if u.Hostname() == "" {
		return fmt.Errorf("GNAT_DB_URL is missing a host")
	}
	if strings.Trim(u.Path, "/") == "" {
		return fmt.Errorf("GNAT_DB_URL is missing a database name")
	}
	return nil
}

// AIAPIKey returns the AI provider API key, sourced only from
// GNAT_AI_API_KEY.
func (c *Config) AIAPIKey() string {
	return c.aiAPIKey
}
