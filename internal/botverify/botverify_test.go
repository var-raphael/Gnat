package botverify

import "testing"

func TestImpostor(t *testing.T) {
	list, err := parse([]byte(`{"creationTime":"2026-01-01","prefixes":[{"ipv4Prefix":"203.0.113.0/24"},{"ipv6Prefix":"2001:db8::/32"}]}`))
	if err != nil || len(list) != 2 {
		t.Fatalf("parse: %v %v", list, err)
	}
	v := &Verifier{}
	v.set(sources["gptbot"], list)

	cases := []struct {
		ua, ip string
		want   bool
	}{
		{"compatible; GPTBot/1.4", "203.0.113.9", false},
		{"compatible; GPTBot/1.4", "::ffff:203.0.113.9", false},
		{"compatible; GPTBot/1.4", "2001:db8::1", false},
		{"compatible; GPTBot/1.4", "198.51.100.7", true},
		{"compatible; GPTBot/1.4", "", false},
		{"compatible; ClaudeBot/1.0", "198.51.100.7", false}, // list not loaded
		{"Claude-User (claude-code/2.1)", "198.51.100.7", false},
		{"Mozilla/5.0 Chrome", "198.51.100.7", false},
	}
	for _, c := range cases {
		if got := v.Impostor(c.ua, c.ip); got != c.want {
			t.Errorf("Impostor(%q, %q) = %v, want %v", c.ua, c.ip, got, c.want)
		}
	}
}
