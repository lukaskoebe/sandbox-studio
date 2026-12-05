package gateway

import "testing"

// Each connection names its registrable domain, so the Connections panel can group a site's
// hosts: by the public suffix list, so co.uk and github.io are suffixes too.
func TestConnLogNamesTheSite(t *testing.T) {
	var l ConnLog
	for host, site := range map[string]string{
		"api.github.com":      "github.com",
		"github.com":          "github.com",
		"www.bbc.co.uk":       "bbc.co.uk",
		"lukas.github.io":     "lukas.github.io",
		"registry.npmjs.org.": "npmjs.org",
		"10.0.0.7":            "10.0.0.7",
		"localhost":           "localhost",
	} {
		if c := l.add("sb", Conn{Host: host}); c.Site != site {
			t.Errorf("%s: site %q, want %q", host, c.Site, site)
		}
	}
}
