// Package botverify checks a request that claims to be a known AI bot
// against the IP ranges its operator publishes, since anyone can send a
// bot's user agent.
package botverify

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
)

// sources maps a user agent token to the operator's published list.
var sources = map[string]string{
	"gptbot":           "https://openai.com/gptbot.json",
	"oai-searchbot":    "https://openai.com/searchbot.json",
	"chatgpt-user":     "https://openai.com/chatgpt-user.json",
	"claudebot":        "https://claude.com/crawling/bots.json",
	"claude-user":      "https://claude.com/crawling/bots.json",
	"claude-searchbot": "https://claude.com/crawling/bots.json",
	"perplexitybot":    "https://www.perplexity.com/perplexitybot.json",
	"perplexity-user":  "https://www.perplexity.com/perplexity-user.json",
	"mistralai-user":   "https://mistral.ai/mistralai-user-ips.json",
	"mistralai-index":  "https://mistral.ai/mistralai-index-ips.json",
}

const (
	refreshEvery = 24 * time.Hour
	retryEvery   = 10 * time.Minute
)

// Verifier holds the last good copy of each published list.
type Verifier struct {
	mu     sync.RWMutex
	ranges map[string][]netip.Prefix // by list URL
}

// Default is the verifier the ingest handlers use. It flags nothing
// until Start has loaded its lists.
var Default = &Verifier{}

// Impostor reports whether ua claims to be a bot with a published list
// and ip is not on it. It answers false whenever it can't tell: no
// list for that bot, list not loaded, or no usable IP.
func (v *Verifier) Impostor(ua, ip string) bool {
	ua = strings.ToLower(ua)
	// Claude Code fetches from its user's own machine, so its address
	// is never on Anthropic's list.
	if strings.Contains(ua, "claude-code") {
		return false
	}
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	if addr.IsLoopback() || addr.IsPrivate() {
		return false
	}

	v.mu.RLock()
	defer v.mu.RUnlock()
	for token, url := range sources {
		if !strings.Contains(ua, token) {
			continue
		}
		list := v.ranges[url]
		if len(list) == 0 {
			return false
		}
		for _, p := range list {
			if p.Contains(addr) {
				return false
			}
		}
		return true
	}
	return false
}

// Start loads the lists in the background and keeps them fresh until
// ctx ends. A failed download keeps the previous copy.
func (v *Verifier) Start(ctx context.Context) {
	go func() {
		client := &http.Client{Timeout: 15 * time.Second}
		for {
			wait := refreshEvery
			if !v.refresh(ctx, client) {
				wait = retryEvery
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
		}
	}()
}

func (v *Verifier) refresh(ctx context.Context, client *http.Client) bool {
	ok := true
	done := map[string]bool{}
	for _, url := range sources {
		if done[url] {
			continue
		}
		done[url] = true
		list, err := fetch(ctx, client, url)
		if err != nil {
			log.Printf("botverify: %s: %v", url, err)
			ok = false
			continue
		}
		v.set(url, list)
		log.Printf("botverify: loaded %d ranges from %s", len(list), url)
	}
	return ok
}

func (v *Verifier) set(url string, list []netip.Prefix) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.ranges == nil {
		v.ranges = map[string][]netip.Prefix{}
	}
	v.ranges[url] = list
}

func fetch(ctx context.Context, client *http.Client, url string) ([]netip.Prefix, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Gnat (+https://github.com/var-raphael/gnat)")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	return parse(body)
}

// parse collects every address or CIDR in the document. The operators'
// files differ in their key names, so it reads values, not keys.
func parse(body []byte) ([]netip.Prefix, error) {
	var doc any
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, err
	}
	var out []netip.Prefix
	var walk func(any)
	walk = func(n any) {
		switch t := n.(type) {
		case map[string]any:
			for _, child := range t {
				walk(child)
			}
		case []any:
			for _, child := range t {
				walk(child)
			}
		case string:
			if p, err := netip.ParsePrefix(t); err == nil {
				// a catch-all range would verify anyone
				if p.Bits() >= 8 {
					out = append(out, p.Masked())
				}
			} else if a, err := netip.ParseAddr(t); err == nil {
				out = append(out, netip.PrefixFrom(a, a.BitLen()))
			}
		}
	}
	walk(doc)
	if len(out) == 0 {
		return nil, fmt.Errorf("no IP ranges in the response")
	}
	return out, nil
}
