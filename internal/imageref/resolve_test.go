package imageref

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

// fakeRegistry answers for a registry, its token service and its CDN by host and path.
type fakeRegistry struct {
	answers map[string]func(*http.Request) *http.Response // by host + path
	asked   []*http.Request
}

func (f *fakeRegistry) RoundTrip(r *http.Request) (*http.Response, error) {
	f.asked = append(f.asked, r)
	if h := f.answers[r.URL.Host+r.URL.Path]; h != nil {
		return h(r), nil
	}
	return answer(http.StatusNotFound, "", nil), nil
}

func answer(status int, body string, header map[string]string) *http.Response {
	h := http.Header{}
	for k, v := range header {
		h.Set(k, v)
	}
	return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(strings.NewReader(body))}
}

func sum(b string) string {
	s := sha256.Sum256([]byte(b))
	return "sha256:" + hex.EncodeToString(s[:])
}

func toJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

const (
	layerType  = "application/vnd.oci.image.layer.v1.tar+gzip"
	configType = "application/vnd.oci.image.config.v1+json"
)

// put adds an image for arch to repo and answers its manifest's digest. Its layer's blob is on
// another host.
func (f *fakeRegistry) put(host, repo, arch string, config map[string]any) string {
	cfg := map[string]any{"os": "linux", "architecture": arch, "created": "2026-05-01T10:00:00Z", "config": config}
	raw := toJSON(cfg)
	layer := sum("layer of " + arch)
	m := toJSON(map[string]any{"schemaVersion": 2, "config": map[string]any{"mediaType": configType, "digest": sum(raw), "size": len(raw)},
		"layers": []any{map[string]any{"mediaType": layerType, "digest": layer, "size": 5 << 20}}})
	f.needToken(host+"/v2/"+repo+"/blobs/"+sum(raw), func(*http.Request) *http.Response { return answer(200, raw, nil) })
	f.needToken(host+"/v2/"+repo+"/blobs/"+layer, func(*http.Request) *http.Response {
		return answer(307, "", map[string]string{"Location": "https://cdn.example.net/blob?sig=x"})
	})
	f.needToken(host+"/v2/"+repo+"/manifests/"+sum(m), func(*http.Request) *http.Response { return answer(200, m, nil) })
	return sum(m)
}

func (f *fakeRegistry) needToken(at string, h func(*http.Request) *http.Response) {
	if f.answers == nil {
		f.answers = map[string]func(*http.Request) *http.Response{
			"cdn.example.net/blob":   func(*http.Request) *http.Response { return answer(206, "x", nil) },
			"auth.example.com/token": func(*http.Request) *http.Response { return answer(200, `{"token":"tok"}`, nil) },
		}
	}
	f.answers[at] = func(r *http.Request) *http.Response {
		if r.Header.Get("Authorization") != "Bearer tok" {
			return answer(401, "", map[string]string{"WWW-Authenticate": `Bearer realm="https://auth.example.com/token",service="registry",scope="repository:other:push"`})
		}
		return h(r)
	}
}

func (f *fakeRegistry) index(host, repo, tag string, byPlatform map[string]string) string {
	var list []any
	for p, d := range byPlatform {
		os, arch, _ := strings.Cut(p, "/")
		list = append(list, map[string]any{"digest": d, "platform": map[string]any{"os": os, "architecture": arch}})
	}
	list = append(list, map[string]any{"digest": sum("attestation"), "platform": map[string]any{"os": "unknown", "architecture": "unknown"}})
	raw := toJSON(map[string]any{"schemaVersion": 2, "manifests": list})
	h := func(*http.Request) *http.Response { return answer(200, raw, nil) }
	f.needToken(host+"/v2/"+repo+"/manifests/"+tag, h)
	f.needToken(host+"/v2/"+repo+"/manifests/"+sum(raw), h)
	return sum(raw)
}

func mustParse(t *testing.T, s string) Ref {
	t.Helper()
	r, err := Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestResolve(t *testing.T) {
	f := &fakeRegistry{}
	amd := f.put("registry.example.com", "acme/tools", "amd64", map[string]any{"Volumes": map[string]any{"/data": struct{}{}, "/cache": struct{}{}}})
	arm := f.put("registry.example.com", "acme/tools", "arm64", nil)
	idx := f.index("registry.example.com", "acme/tools", "1.0", map[string]string{"linux/amd64": amd, "linux/arm64": arm, "windows/amd64": sum("w")})
	now := time.Unix(1000, 0)
	c := &Client{Transport: f, Arch: "amd64", UserAgent: "studio-test", Now: func() time.Time { return now }}

	img, err := c.Resolve(context.Background(), mustParse(t, "registry.example.com/acme/tools:1.0"), false)
	if err != nil {
		t.Fatal(err)
	}
	if img.Digest != amd || img.Size != 5<<20 || !slices.Equal(img.Volumes, []string{"/cache", "/data"}) || img.Created.Year() != 2026 {
		t.Errorf("image = %+v", img)
	}
	// The token is asked for pulling this repository only, and goes to the registry alone.
	for _, r := range f.asked {
		if r.URL.Host == "auth.example.com" && r.URL.Query().Get("scope") != "repository:acme/tools:pull" {
			t.Errorf("token asked for %s", r.URL)
		}
	}
	hosts, err := c.Downloads(context.Background(), img)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"registry.example.com", "auth.example.com", "cdn.example.net"}; !slices.Equal(hosts, want) {
		t.Errorf("hosts = %v, want %v", hosts, want)
	}
	for _, r := range f.asked {
		if r.URL.Host != "registry.example.com" && r.Header.Get("Authorization") != "" {
			t.Errorf("%s got the registry's token", r.URL.Host)
		}
	}
	// By the index's digest, and by the image's own.
	for _, d := range []string{idx, amd} {
		if img, err := c.Resolve(context.Background(), mustParse(t, "registry.example.com/acme/tools@"+d), false); err != nil || img.Digest != amd {
			t.Errorf("by %s: %s, %v", d, img.Digest, err)
		}
	}

	// The tag moves: the answer kept a while says the old one, a fresh one the new.
	f.index("registry.example.com", "acme/tools", "1.0", map[string]string{"linux/arm64": arm})
	if img, err := c.Resolve(context.Background(), mustParse(t, "registry.example.com/acme/tools:1.0"), false); err != nil || img.Digest != amd {
		t.Errorf("kept answer: %v, %v", img.Digest, err)
	}
	_, err = c.Resolve(context.Background(), mustParse(t, "registry.example.com/acme/tools:1.0"), true)
	if err == nil || !strings.Contains(err.Error(), "no build for linux/amd64") || !strings.Contains(err.Error(), "it has linux/arm64") {
		t.Errorf("no build for the architecture: %v", err)
	}
	now = now.Add(time.Hour)
	if _, err := c.Resolve(context.Background(), mustParse(t, "registry.example.com/acme/tools:1.0"), false); err == nil {
		t.Error("an old answer is still kept")
	}
	// An image without an index says its architecture in its configuration.
	if _, err := c.Resolve(context.Background(), mustParse(t, "registry.example.com/acme/tools@"+arm), false); err == nil || !strings.Contains(err.Error(), "it has linux/arm64") {
		t.Errorf("single image of another architecture: %v", err)
	}
}

func TestResolveRefusals(t *testing.T) {
	const at = "registry.example.com/v2/acme/tools/manifests/1.0"
	redirect := func(to string) func(*http.Request) *http.Response {
		return func(*http.Request) *http.Response { return answer(307, "", map[string]string{"Location": to}) }
	}
	realm := func(u string) func(*http.Request) *http.Response {
		return func(*http.Request) *http.Response {
			return answer(401, "", map[string]string{"WWW-Authenticate": `Bearer realm="` + u + `"`})
		}
	}
	say := func(status int, body string) func(*http.Request) *http.Response {
		return func(*http.Request) *http.Response { return answer(status, body, nil) }
	}
	for name, tc := range map[string]struct {
		h        func(*http.Request) *http.Response
		want     string
		registry bool
	}{
		"missing":   {say(404, ""), "registry.example.com has no image acme/tools:1.0", false},
		"private":   {say(401, ""), "is private or doesn't exist", false},
		"forbidden": {say(403, ""), "is private or doesn't exist", false},
		"basic login": {func(*http.Request) *http.Response {
			return answer(401, "", map[string]string{"WWW-Authenticate": `Basic realm="x"`})
		}, "is private", false},
		"too many":               {say(429, ""), "try again later", true},
		"broken":                 {say(500, ""), "answered 500", true},
		"too large":              {say(200, strings.Repeat(" ", maxManifest+1)), "larger than 4 MiB", false},
		"not JSON":               {say(200, "<html>"), "doesn't parse", false},
		"not an image":           {say(200, `{"schemaVersion":1}`), "isn't a container image", false},
		"no layers":              {say(200, `{"schemaVersion":2,"config":{"digest":"`+someDigest+`"}}`), "0 layers", false},
		"a chart":                {say(200, `{"schemaVersion":2,"config":{"digest":"`+someDigest+`"},"layers":[{"mediaType":"application/wasm","digest":"`+someDigest+`"}]}`), "isn't an image Docker runs", false},
		"redirect to http":       {redirect("http://registry.example.com/x"), "want https", false},
		"redirect to an address": {redirect("https://169.254.169.254/latest"), "not an address", false},
		"redirect to IPv6":       {redirect("https://[::1]/latest"), "not an address", false},
		"redirect to the host":   {redirect("https://host.studio.internal/x"), "local network", false},
		"redirect to a port":     {redirect("https://registry.example.com:8443/x"), "want 443", false},
		"redirect with a user":   {redirect("https://a:b@registry.example.com/x"), "user name", false},
		"redirect loop":          {redirect("https://" + at), "redirects too often", false},
		"realm on http":          {realm("http://auth.example.com/token"), "want https", false},
		"realm on an address":    {realm("https://10.0.0.1/token"), "not an address", false},
		"realm on localhost":     {realm("https://localhost/token"), "public host name", false},
		"no realm":               {realm(""), "doesn't say where", true},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeRegistry{answers: map[string]func(*http.Request) *http.Response{at: tc.h}}
			c := &Client{Transport: f, Arch: "amd64"}
			_, err := c.Resolve(context.Background(), mustParse(t, "registry.example.com/acme/tools:1.0"), false)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			if errors.Is(err, ErrRegistry) != tc.registry {
				t.Errorf("%v: is the registry's failing = %v", err, !tc.registry)
			}
		})
	}
}

func TestResolveChecksDigests(t *testing.T) {
	f := &fakeRegistry{}
	d := f.put("registry.example.com", "acme/tools", "amd64", nil)
	at := "registry.example.com/v2/acme/tools/manifests/" + d
	was := f.answers[at]
	f.needToken(at, func(*http.Request) *http.Response { return answer(200, `{"schemaVersion":2}`, nil) })
	c := &Client{Transport: f, Arch: "amd64"}
	if _, err := c.Resolve(context.Background(), mustParse(t, "registry.example.com/acme/tools@"+d), true); err == nil || !strings.Contains(err.Error(), "another image") {
		t.Errorf("a swapped manifest: %v", err)
	}
	f.answers[at] = was
	for k := range f.answers {
		if strings.Contains(k, "/blobs/") {
			f.needToken(k, func(*http.Request) *http.Response {
				return answer(200, `{"os":"linux","architecture":"amd64"}`, nil)
			})
		}
	}
	if _, err := c.Resolve(context.Background(), mustParse(t, "registry.example.com/acme/tools@"+d), true); err == nil || !strings.Contains(err.Error(), "another configuration") {
		t.Errorf("a swapped configuration: %v", err)
	}
}

func TestParseChallenge(t *testing.T) {
	got := parseChallenge(`realm="https://a.example/token?x=1,2",service=reg, scope="repository:a:pull"`)
	if got["realm"] != "https://a.example/token?x=1,2" || got["service"] != "reg" || got["scope"] != "repository:a:pull" {
		t.Errorf("challenge = %v", got)
	}
}

// A repository's tags come page by page, from the registry alone.
func TestTags(t *testing.T) {
	f := &fakeRegistry{}
	f.needToken("ghcr.io/v2/acme/mcp/tags/list", func(r *http.Request) *http.Response {
		if r.URL.Query().Get("last") == "v2" {
			return answer(200, `{"tags":["v3","not a tag"]}`, nil)
		}
		return answer(200, `{"tags":["v1","v2"]}`, map[string]string{"Link": `<https://elsewhere.example/v2/x/tags/list?last=v2&n=1000>; rel="next"`})
	})
	c := &Client{Transport: f, Arch: "amd64"}
	got, err := c.Tags(context.Background(), mustParse(t, "ghcr.io/acme/mcp:v1"))
	if err != nil || !slices.Equal(got, []string{"v1", "v2", "v3"}) {
		t.Errorf("tags %v %v", got, err)
	}
	for _, r := range f.asked {
		if r.URL.Host == "elsewhere.example" {
			t.Error("followed a page's address to another host")
		}
	}
	if _, err := c.Tags(context.Background(), mustParse(t, "ghcr.io/acme/none:v1")); err == nil {
		t.Error("a repository that isn't there has tags")
	}
}
