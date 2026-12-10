package policy

import "testing"

const doc = `{
  "common": [{"host": "repo.maven.apache.org"}],
  "assignments": {
    "a3-minispotify": {"description": "collections refactor", "allow": []},
    "project-weather": {"description": "weather app", "allow": [{"host": "api.open-meteo.com"}, {"host": "*.tile.openstreetmap.org", "ports": [80, 443]}]}
  }
}`

func TestCheck(t *testing.T) {
	p, err := Parse([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		asg, host string
		port      int
		want      bool
	}{
		{"project-weather", "api.open-meteo.com", 443, true},
		{"project-weather", "API.Open-Meteo.com.", 443, true},
		{"project-weather", "api.open-meteo.com", 80, false},
		{"a3-minispotify", "api.open-meteo.com", 443, false},
		{"a3-minispotify", "repo.maven.apache.org", 443, true},
		{"project-weather", "a.tile.openstreetmap.org", 80, true},
		{"project-weather", "tile.openstreetmap.org", 80, false}, // wildcard excludes apex
		{"project-weather", "evil.com.tile.openstreetmap.org.attacker.net", 443, false},
		{"a3-minispotify", "pastebin.com", 443, false},
		{"a3-minispotify", "169.254.169.254", 80, false},
		{"a3-minispotify", "151.101.0.215", 443, false},
		{"nope", "repo.maven.apache.org", 443, false},
	}
	for _, c := range cases {
		if got := p.Check(c.asg, c.host, c.port); got.Allowed != c.want {
			t.Errorf("Check(%s, %s:%d) = %+v, want allowed=%v", c.asg, c.host, c.port, got, c.want)
		}
	}
}

func TestParseRejectsBadPatterns(t *testing.T) {
	for _, bad := range []string{
		`{"assignments": {"a": {"allow": [{"host": "foo.*.com"}]}}}`,
		`{"assignments": {"a": {"allow": [{"host": "x.com", "ports": [0]}]}}}`,
		`{"assignments": {}}`,
		`{"assignments": {"a": {"allow": []}}, "typo": true}`,
	} {
		if _, err := Parse([]byte(bad)); err == nil {
			t.Errorf("Parse(%s) succeeded, want error", bad)
		}
	}
}
