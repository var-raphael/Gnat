package update

import (
	"fmt"
	"strings"
)

// Mode is what Gnat does when it learns of a different version.
type Mode string

const (
	// ModeNotify only shows a notice in the dashboard. It's the default.
	ModeNotify Mode = "notify"
	// ModeLatest installs every newer release automatically.
	ModeLatest Mode = "latest"
	// ModePinned keeps Gnat on exactly one version, upgrading or
	// downgrading to it, and only shows a notice about anything newer.
	ModePinned Mode = "pinned"
)

// Policy is the parsed form of GNAT_AUTO_UPDATE.
type Policy struct {
	Mode   Mode
	Pinned string // release tag such as "v1.2.3"; set only for ModePinned
}

// ParsePolicy reads GNAT_AUTO_UPDATE:
//
//	unset, false, 0, no, off  -> notice only
//	true, 1, yes, on          -> follow the latest release
//	v1.2.3 (or 1.2.3)         -> pin to that exact version
func ParsePolicy(raw string) (Policy, error) {
	v := strings.TrimSpace(raw)
	switch strings.ToLower(v) {
	case "", "false", "0", "no", "off":
		return Policy{Mode: ModeNotify}, nil
	case "true", "1", "yes", "on":
		return Policy{Mode: ModeLatest}, nil
	}
	if _, ok := parseVersion(v); ok {
		return Policy{Mode: ModePinned, Pinned: normalizeTag(v)}, nil
	}
	return Policy{}, fmt.Errorf("GNAT_AUTO_UPDATE must be true, false, or a version such as v1.2.3 (got %q)", raw)
}
