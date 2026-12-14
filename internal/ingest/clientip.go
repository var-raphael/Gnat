package ingest

import (
	"net"
	"net/http"
	"strings"
	"sync/atomic"
)

// ipHeader holds the operator's GNAT_IP_HEADER choice. It's a package
// variable rather than a parameter so the several handlers that need a
// client IP don't each have to be threaded a config value.
var ipHeader atomic.Value // string

// SetIPHeader applies GNAT_IP_HEADER. See config.Config.IPHeader.
func SetIPHeader(h string) {
	ipHeader.Store(strings.TrimSpace(h))
}

// trustedClientIP returns the best available client IP, or "" if none
// could be determined.
//
// X-Forwarded-For can't be taken at face value. Proxies append to it
// rather than replace it, so anything a client puts at the front
// survives, and anyone can send "X-Forwarded-For: <any address>" to
// have their visit filed under a country of their choosing. The first
// entry, which this function used to trust, is exactly the one the
// client controls. Headers that the CDN edge overwrites on every
// request (CF-Connecting-IP, True-Client-IP) are preferred, and the
// fallback reads X-Forwarded-For from the right, where the proxy's own
// entry sits.
func trustedClientIP(r *http.Request) string {
	mode, _ := ipHeader.Load().(string)

	if strings.EqualFold(mode, "remote") {
		return remoteHost(r)
	}

	if mode != "" {
		if ip := validIP(r.Header.Get(mode)); ip != "" {
			return ip
		}
		return remoteHost(r)
	}

	for _, h := range []string{"CF-Connecting-IP", "True-Client-IP"} {
		if ip := validIP(r.Header.Get(h)); ip != "" {
			return ip
		}
	}

	if ip := lastForwardedIP(r.Header.Values("X-Forwarded-For")); ip != "" {
		return ip
	}

	return remoteHost(r)
}

// lastForwardedIP returns the rightmost valid public address across all
// X-Forwarded-For headers. Skipping private addresses steps over
// internal hops (a platform's own load balancer) to the first address a
// trusted proxy actually observed.
func lastForwardedIP(headers []string) string {
	var entries []string
	for _, h := range headers {
		for _, part := range strings.Split(h, ",") {
			entries = append(entries, strings.TrimSpace(part))
		}
	}
	for i := len(entries) - 1; i >= 0; i-- {
		ip := validIP(entries[i])
		if ip != "" && !isLoopbackOrPrivate(ip) {
			return ip
		}
	}
	return ""
}

func remoteHost(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return validIP(r.RemoteAddr)
	}
	return validIP(host)
}

// validIP returns the address when s parses as an IP, otherwise "".
func validIP(s string) string {
	s = strings.TrimSpace(s)
	if net.ParseIP(s) == nil {
		return ""
	}
	return s
}
