package update

import "testing"

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"v1.2.3", "v1.2.3", 0},
		{"v1.2.3", "1.2.3", 0},
		{"v1.2.3", "v1.2.4", -1},
		{"v1.10.0", "v1.9.9", 1},
		{"v2.0.0", "v1.99.99", 1},
		{"v1.0.0-rc.1", "v1.0.0", -1},
		{"v1.0.0", "v1.0.0-rc.1", 1},
		{"v1.0.0-rc.2", "v1.0.0-rc.10", -1},
		{"v1.0.0-alpha", "v1.0.0-beta", -1},
		{"v1.0.0-1", "v1.0.0-alpha", -1},
		{"v1.0.0+build5", "v1.0.0", 0},
	}
	for _, c := range cases {
		got, ok := compareVersions(c.a, c.b)
		if !ok || got != c.want {
			t.Errorf("compareVersions(%q, %q) = %d, %v; want %d", c.a, c.b, got, ok, c.want)
		}
	}
	for _, bad := range []string{"dev", "", "v1.2", "v1.2.x", "v1.2.3-", "latest"} {
		if _, ok := compareVersions(bad, "v1.0.0"); ok {
			t.Errorf("compareVersions(%q, ...) should not be comparable", bad)
		}
	}
}

func TestParsePolicy(t *testing.T) {
	cases := []struct {
		in     string
		mode   Mode
		pinned string
		bad    bool
	}{
		{"", ModeNotify, "", false},
		{"false", ModeNotify, "", false},
		{"OFF", ModeNotify, "", false},
		{"true", ModeLatest, "", false},
		{" True ", ModeLatest, "", false},
		{"v1.2.3", ModePinned, "v1.2.3", false},
		{"1.2.3", ModePinned, "v1.2.3", false},
		{"v2.0.0-rc.1", ModePinned, "v2.0.0-rc.1", false},
		{"latest", "", "", true},
		{"v1.2", "", "", true},
	}
	for _, c := range cases {
		got, err := ParsePolicy(c.in)
		if c.bad {
			if err == nil {
				t.Errorf("ParsePolicy(%q) should fail", c.in)
			}
			continue
		}
		if err != nil || got.Mode != c.mode || got.Pinned != c.pinned {
			t.Errorf("ParsePolicy(%q) = %+v, %v; want mode %s pinned %q", c.in, got, err, c.mode, c.pinned)
		}
	}
}
