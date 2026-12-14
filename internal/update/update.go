// Package update tells the dashboard when a newer Gnat release exists
// and, when the operator opts in, installs releases by itself.
//
// What happens is decided by GNAT_AUTO_UPDATE (see ParsePolicy):
// notice only, follow the latest release, or stay pinned to one exact
// version, in which case Gnat upgrades or downgrades to reach it.
package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"
)

// DefaultRepo is the GitHub repository releases are read from.
const DefaultRepo = "var-raphael/Gnat"

const (
	defaultInterval = 6 * time.Hour
	firstCheckDelay = 15 * time.Second

	// loopGuardEnv survives the exec into a freshly installed binary.
	// If the new process is still told to install the same target (a
	// release that reports the wrong version, say), it sees this and
	// stops instead of replacing itself forever.
	loopGuardEnv = "GNAT_UPDATE_TARGET"
)

var (
	apiBase = "https://api.github.com"

	errNoRelease = errors.New("release not found")

	// errRestartRequired means the new binary is installed but this
	// process could not hand over to it by itself.
	errRestartRequired = errors.New("restart required")
)

// Config configures a Manager.
type Config struct {
	Repo     string // "owner/name"; DefaultRepo when empty
	Current  string // the running version, e.g. "v1.2.3" or "dev"
	Policy   Policy
	Interval time.Duration // between checks; 6h when zero
}

// Status is what the dashboard shows. State is "idle", "updating",
// "restart_required" or "failed"; Message explains the last two.
type Status struct {
	Enabled         bool   `json:"enabled"`
	Current         string `json:"current"`
	Latest          string `json:"latest,omitempty"`
	UpdateAvailable bool   `json:"update_available"`
	ReleaseURL      string `json:"release_url,omitempty"`
	DownloadURL     string `json:"download_url,omitempty"`
	Mode            string `json:"mode"`
	Pinned          string `json:"pinned,omitempty"`
	SelfUpdate      bool   `json:"self_update"`
	State           string `json:"state"`
	Message         string `json:"message,omitempty"`
	CheckedAt       string `json:"checked_at,omitempty"`
}

type releaseAsset struct {
	Name string `json:"name"`
	URL  string `json:"browser_download_url"`
}

type release struct {
	TagName string         `json:"tag_name"`
	HTMLURL string         `json:"html_url"`
	Draft   bool           `json:"draft"`
	Assets  []releaseAsset `json:"assets"`
}

func (r *release) asset(name string) *releaseAsset {
	for i := range r.Assets {
		if r.Assets[i].Name == name {
			return &r.Assets[i]
		}
	}
	return nil
}

// Manager checks for releases on a timer and applies the policy.
type Manager struct {
	cfg    Config
	client *http.Client

	mu        sync.RWMutex
	status    Status
	attempted map[string]bool // targets already tried by this process
}

func New(cfg Config) *Manager {
	if cfg.Repo == "" {
		cfg.Repo = DefaultRepo
	}
	if cfg.Interval <= 0 {
		cfg.Interval = defaultInterval
	}
	if cfg.Policy.Mode == "" {
		cfg.Policy.Mode = ModeNotify
	}

	m := &Manager{
		cfg:       cfg,
		client:    &http.Client{},
		attempted: make(map[string]bool),
	}
	if t := os.Getenv(loopGuardEnv); t != "" {
		m.attempted[t] = true
	}

	_, valid := parseVersion(cfg.Current)
	m.status = Status{
		Enabled:    valid,
		Current:    cfg.Current,
		Mode:       string(cfg.Policy.Mode),
		Pinned:     cfg.Policy.Pinned,
		SelfUpdate: m.selfUpdateBlocked() == "",
		State:      "idle",
	}
	if !valid {
		m.status.Message = "This is a development build, so update checks are off."
	}
	return m
}

// Status returns a copy of the current status.
func (m *Manager) Status() Status {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.status
}

func (m *Manager) mutate(f func(*Status)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	f(&m.status)
}

// Handler serves the status as JSON.
func (m *Manager) Handler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		json.NewEncoder(w).Encode(m.Status())
	}
}

// Start runs the first check shortly after startup, then every
// Interval, until ctx is cancelled. It returns immediately.
func (m *Manager) Start(ctx context.Context) {
	if !m.Status().Enabled {
		return
	}
	switch m.cfg.Policy.Mode {
	case ModeLatest:
		log.Printf("update: following the latest release (running %s)", m.cfg.Current)
	case ModePinned:
		log.Printf("update: pinned to %s (running %s)", m.cfg.Policy.Pinned, m.cfg.Current)
	}
	go func() {
		select {
		case <-time.After(firstCheckDelay):
		case <-ctx.Done():
			return
		}
		for {
			m.check(ctx)
			select {
			case <-time.After(m.cfg.Interval):
			case <-ctx.Done():
				return
			}
		}
	}()
}

// selfUpdateBlocked returns why this build can't replace itself, or ""
// when it can. Releases exist for linux, macOS and Windows on amd64 and
// arm64; everything else (Android/Termux builds in particular, which
// resolve DNS differently from the plain linux binary) must be updated
// by hand.
func (m *Manager) selfUpdateBlocked() string {
	if _, ok := parseVersion(m.cfg.Current); !ok {
		return "this is a development build"
	}
	switch runtime.GOOS {
	case "linux", "darwin", "windows":
	default:
		return fmt.Sprintf("self-update isn't supported on %s", runtime.GOOS)
	}
	switch runtime.GOARCH {
	case "amd64", "arm64":
	default:
		return fmt.Sprintf("self-update isn't supported on %s", runtime.GOARCH)
	}
	return ""
}

// assetName is the archive a release publishes for this platform; it
// matches the names .github/workflows/release.yml produces.
func assetName(tag string) string {
	ext := "tar.gz"
	if runtime.GOOS == "windows" {
		ext = "zip"
	}
	return fmt.Sprintf("gnat-%s-%s-%s.%s", tag, runtime.GOOS, runtime.GOARCH, ext)
}

func (m *Manager) check(ctx context.Context) {
	current := m.cfg.Current
	pol := m.cfg.Policy
	now := time.Now().UTC().Format(time.RFC3339)

	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	latest, err := m.fetchRelease(cctx, "releases/latest")
	cancel()
	if err != nil && !errors.Is(err, errNoRelease) {
		log.Printf("update: check failed: %v", err)
		m.mutate(func(s *Status) { s.CheckedAt = now })
		return
	}

	// Is there a release newer than what's running? In pinned mode
	// "newer" also has to be newer than the pin, since the operator
	// chose to stay on it.
	available := false
	latestTag, releaseURL, downloadURL := "", "", ""
	if latest != nil {
		latestTag, releaseURL = latest.TagName, latest.HTMLURL
		if a := latest.asset(assetName(latest.TagName)); a != nil {
			downloadURL = a.URL
		}
		if c, ok := compareVersions(latestTag, current); ok && c > 0 {
			available = true
			if pol.Mode == ModePinned {
				if p, ok := compareVersions(latestTag, pol.Pinned); ok && p <= 0 {
					available = false
				}
			}
		}
	}

	m.mutate(func(s *Status) {
		s.Latest = latestTag
		s.UpdateAvailable = available
		s.ReleaseURL = releaseURL
		s.DownloadURL = downloadURL
		s.CheckedAt = now
	})

	// Decide whether to install something.
	target := ""
	switch pol.Mode {
	case ModeLatest:
		if available {
			target = latestTag
		}
	case ModePinned:
		if c, ok := compareVersions(pol.Pinned, current); ok && c != 0 {
			target = pol.Pinned
		}
	}
	if target == "" {
		return
	}

	if reason := m.selfUpdateBlocked(); reason != "" {
		m.mutate(func(s *Status) {
			s.State = "failed"
			s.Message = fmt.Sprintf("Can't switch to %s automatically: %s. Install it manually.", target, reason)
		})
		return
	}
	if m.attempted[target] {
		return // already tried (and reported) during this run
	}
	m.attempted[target] = true

	rel := latest
	if latest == nil || latest.TagName != target {
		tctx, tcancel := context.WithTimeout(ctx, 20*time.Second)
		rel, err = m.fetchRelease(tctx, "releases/tags/"+target)
		tcancel()
		if err != nil {
			msg := fmt.Sprintf("Couldn't look up release %s: %v", target, err)
			if errors.Is(err, errNoRelease) {
				msg = fmt.Sprintf("Release %s doesn't exist, so Gnat can't switch to it.", target)
			}
			log.Printf("update: %s", msg)
			m.mutate(func(s *Status) { s.State = "failed"; s.Message = msg })
			return
		}
	}

	verb := "updating"
	if c, ok := compareVersions(target, current); ok && c < 0 {
		verb = "downgrading"
	}
	log.Printf("update: %s from %s to %s", verb, current, target)
	m.mutate(func(s *Status) {
		s.State = "updating"
		s.Message = fmt.Sprintf("Switching to %s. Gnat will restart in a moment.", target)
	})

	// On Linux and macOS a successful apply never returns: the process
	// is replaced by the new binary.
	err = m.apply(ctx, rel)
	switch {
	case errors.Is(err, errRestartRequired):
		log.Printf("update: %s installed; restart Gnat to run it", target)
		m.mutate(func(s *Status) {
			s.State = "restart_required"
			s.Message = fmt.Sprintf("%s is installed. Restart Gnat to start running it.", target)
		})
	case err != nil:
		log.Printf("update: switching to %s failed: %v", target, err)
		m.mutate(func(s *Status) {
			s.State = "failed"
			s.Message = fmt.Sprintf("Switching to %s failed: %v", target, err)
		})
	}
}

func (m *Manager) fetchRelease(ctx context.Context, path string) (*release, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiBase+"/repos/"+m.cfg.Repo+"/"+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "gnat/"+m.cfg.Current)

	resp, err := m.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	switch {
	case resp.StatusCode == http.StatusNotFound:
		return nil, errNoRelease
	case resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests:
		return nil, errors.New("GitHub's rate limit was reached; will retry later")
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("GitHub answered %s", resp.Status)
	}

	var rel release
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&rel); err != nil {
		return nil, fmt.Errorf("unreadable release data: %w", err)
	}
	if rel.Draft || strings.TrimSpace(rel.TagName) == "" {
		return nil, errNoRelease
	}
	return &rel, nil
}
