package imageref

import (
	"strings"
	"testing"
)

const someDigest = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func TestParse(t *testing.T) {
	for in, want := range map[string]Ref{
		"ghcr.io/acme/tools:1.0.0":                  {"ghcr.io", "acme/tools", "1.0.0", ""},
		"ghcr.io/acme/tools":                        {"ghcr.io", "acme/tools", "latest", ""},
		"ghcr.io/acme/tools@" + someDigest:          {"ghcr.io", "acme/tools", "", someDigest},
		"ghcr.io/acme/tools:1.0.0@" + someDigest:    {"ghcr.io", "acme/tools", "1.0.0", someDigest},
		"acme/tools:v2":                             {"docker.io", "acme/tools", "v2", ""},
		"alpine":                                    {"docker.io", "library/alpine", "latest", ""},
		"docker.io/alpine:3":                        {"docker.io", "library/alpine", "3", ""},
		"registry-1.docker.io/acme/tools":           {"docker.io", "acme/tools", "latest", ""},
		"GHCR.io:443/acme/a/b__c:x":                 {"ghcr.io", "acme/a/b__c", "x", ""},
		"europe-docker.pkg.dev/proj/repo/image:1-2": {"europe-docker.pkg.dev", "proj/repo/image", "1-2", ""},
	} {
		got, err := Parse(in)
		if err != nil || got != want {
			t.Errorf("Parse(%q) = %+v, %v, want %+v", in, got, err, want)
		}
		if again, err := Parse(got.String()); err != nil || again != got {
			t.Errorf("Parse(%q) again = %+v, %v", got, again, err)
		}
	}
	for in, want := range map[string]string{
		"":                                    "no name",
		"https://ghcr.io/acme/tools":          "is an address",
		"ghcr.io/Acme/tools":                  "isn't an image's name",
		"ghcr.io/acme/tools:":                 "isn't a tag",
		"ghcr.io/acme/tools:a b":              "isn't a tag",
		"ghcr.io/acme/tools@sha256:abc":       "isn't a digest",
		"ghcr.io/acme/tools@md5:abc":          "isn't a digest",
		"ghcr.io/acme/../tools":               "isn't an image's name",
		"ghcr.io//tools":                      "isn't an image's name",
		"ghcr.io/":                            "isn't an image's name",
		"-v/tools":                            "isn't an image's name",
		"--privileged":                        "isn't an image's name",
		"acme/tools --privileged":             "isn't an image's name",
		"localhost/acme/tools":                "public host name",
		"localhost:5000/acme/tools":           "port 443 only",
		"registry.example.com:5000/a/b":       "port 443 only",
		"127.0.0.1/acme/tools":                "not an address",
		"169.254.169.254/acme/tools":          "not an address",
		"2130706433.1/acme/tools":             "public host name",
		"registry.local/acme/tools":           "local network",
		"host.studio.internal/acme/tools":     "local network",
		"nas.lan/acme/tools":                  "local network",
		strings.Repeat("a", 600):              "too long",
		"ghcr.io/" + strings.Repeat("a", 300): "isn't an image's name",
	} {
		if r, err := Parse(in); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Parse(%q) = %+v, %v, want an error with %q", in, r, err, want)
		}
	}
}
