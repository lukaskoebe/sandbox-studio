package mcp

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/version"
)

// Index reads packages from npm and PyPI, and repositories from GitHub, from Studio's side: a
// release's metadata, a package's latest version, a search, a repository's files. It only
// reads public APIs, with a timeout and a size limit, and keeps answers for a few minutes.
// What it reads is data: Studio parses it, and runs none of it on the host.
type Index struct {
	// NPMURL, PyPIURL and GitHubRaw are where Studio reads; empty are the public ones:
	// registry.npmjs.org, pypi.org and raw.githubusercontent.com.
	NPMURL, PyPIURL, GitHubRaw string
	// HTTPClient reaches them; nil dials public addresses only.
	HTTPClient *http.Client
	// Now is the clock; nil is time.Now.
	Now func() time.Time

	mu    sync.Mutex
	cache map[string]registryCached
	// cached is the bytes of the answers kept; maxCached what it may be, 0 for
	// indexMaxCached.
	cached, maxCached int
}

// How much of an answer the index reads: a PyPI project's JSON lists every release's files.
const indexMaxBody = 8 << 20

// indexMaxCached is how many bytes of answers the index keeps, in at most registryEntries: the
// oldest go first.
const indexMaxCached = 64 << 20

// ErrIndex is npm, PyPI or GitHub failing, or answering what Studio can't read.
var ErrIndex = errors.New("the package index")

// errIndexNotFound is a 404: no such package, release or file.
var errIndexNotFound = errors.New("not found")

// Release is a release of an npm or PyPI package, as its registry describes it.
type Release struct {
	Registry    string `json:"registry" enum:"npm,pypi"`
	Package     string `json:"package"`
	Version     string `json:"version"`
	Description string `json:"description,omitempty"`
	// Repository is the source code's address, when the package names one on GitHub or
	// elsewhere over https.
	Repository string `json:"repository,omitempty"`
	Website    string `json:"website,omitempty"`
	// RequiresPython is a PyPI release's requires-python, a PEP 440 specifier.
	RequiresPython string `json:"requiresPython,omitempty"`
	// Bins are an npm release's programs.
	Bins []string `json:"bins,omitempty"`
	// Keywords are the package's own.
	Keywords []string `json:"keywords,omitempty"`
}

func (x *Index) now() time.Time {
	if x.Now != nil {
		return x.Now()
	}
	return time.Now()
}

// forget drops the answers kept, for a look the user asked for.
func (x *Index) forget() {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.cache, x.cached = nil, 0
}

func (x *Index) client() *http.Client {
	if x.HTTPClient != nil {
		return x.HTTPClient
	}
	return &http.Client{Transport: defaultTransport, Timeout: 15 * time.Second}
}

func or(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return strings.TrimSuffix(s, "/")
}

// get fetches u, or its answer of the last few minutes. A 404 is errIndexNotFound.
func (x *Index) get(ctx context.Context, what, u, accept string, limit int) ([]byte, error) {
	now := x.now()
	x.mu.Lock()
	if c, ok := x.cache[u]; ok && now.Sub(c.at) < registryTTL {
		x.mu.Unlock()
		if c.body == nil {
			return nil, errIndexNotFound
		}
		return c.body, nil
	}
	x.mu.Unlock()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", "sandbox-studio/"+version.Version)
	resp, err := x.client().Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %s can't be reached: %v", ErrIndex, what, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, int64(limit)+1))
	if err != nil {
		return nil, fmt.Errorf("%w: %s can't be read: %v", ErrIndex, what, err)
	}
	switch {
	case resp.StatusCode == http.StatusNotFound:
		body = nil
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("%w: %s answered %s", ErrIndex, what, resp.Status)
	case len(body) > limit:
		return nil, fmt.Errorf("%w: %s answered with more than %d MiB", ErrIndex, what, max(limit>>20, 1))
	}
	x.keep(u, body, now)
	if body == nil {
		return nil, errIndexNotFound
	}
	return body, nil
}

// keep keeps an answer for registryTTL, within registryEntries and the bytes of maxCached: the
// answers that ran out go first, then the oldest.
func (x *Index) keep(u string, body []byte, now time.Time) {
	x.mu.Lock()
	defer x.mu.Unlock()
	limit := cmp.Or(x.maxCached, indexMaxCached)
	if len(body) > limit {
		return
	}
	if x.cache == nil {
		x.cache = map[string]registryCached{}
	}
	drop := func(k string) {
		x.cached -= len(x.cache[k].body)
		delete(x.cache, k)
	}
	drop(u)
	for k, c := range x.cache {
		if now.Sub(c.at) >= registryTTL {
			drop(k)
		}
	}
	for len(x.cache) > 0 && (len(x.cache) >= registryEntries || x.cached+len(body) > limit) {
		oldest := ""
		for k, c := range x.cache {
			if oldest == "" || c.at.Before(x.cache[oldest].at) {
				oldest = k
			}
		}
		drop(oldest)
	}
	x.cache[u] = registryCached{at: now, body: body}
	x.cached += len(body)
}

// Release reads a release of a package: version "" is its latest. The version comes back
// exact, so a setup can pin it.
func (x *Index) Release(ctx context.Context, registry, name, version string) (Release, error) {
	if !agentproto.ValidPackage(registry, name) {
		return Release{}, invalid("%q isn't a valid %s package name", name, registry)
	}
	switch registry {
	case agentproto.RegistryNPM:
		return x.npmRelease(ctx, name, version)
	case agentproto.RegistryPyPI:
		return x.pypiRelease(ctx, name, version)
	}
	return Release{}, invalid("registry %q: Studio installs npm and PyPI packages only", registry)
}

func (x *Index) npmRelease(ctx context.Context, name, version string) (Release, error) {
	tag := version
	if tag == "" {
		tag = "latest"
	}
	body, err := x.get(ctx, "npm", or(x.NPMURL, "https://registry.npmjs.org")+"/"+strings.Replace(name, "/", "%2f", 1)+"/"+url.PathEscape(tag), "application/json", indexMaxBody)
	if errors.Is(err, errIndexNotFound) {
		if version == "" {
			return Release{}, invalid("npm has no package %s", name)
		}
		return Release{}, invalid("npm has no release %s of %s", version, name)
	}
	if err != nil {
		return Release{}, err
	}
	return readNPMRelease(body)
}

// readNPMRelease reads one version's package.json as the npm registry serves it.
func readNPMRelease(body []byte) (Release, error) {
	var doc struct {
		Name        string          `json:"name"`
		Version     string          `json:"version"`
		Description string          `json:"description"`
		Homepage    string          `json:"homepage"`
		Repository  json.RawMessage `json:"repository"`
		Bin         json.RawMessage `json:"bin"`
		Keywords    json.RawMessage `json:"keywords"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return Release{}, fmt.Errorf("%w: npm answered what Studio can't read: %v", ErrIndex, err)
	}
	if !agentproto.ValidPackage(agentproto.RegistryNPM, doc.Name) || !agentproto.ExactVersion(agentproto.RegistryNPM, doc.Version) {
		return Release{}, fmt.Errorf("%w: npm answered a release Studio can't read", ErrIndex)
	}
	r := Release{Registry: agentproto.RegistryNPM, Package: doc.Name, Version: doc.Version, Description: clip(doc.Description, 500),
		Website: httpsURL(doc.Homepage), Repository: repositoryURL(doc.Repository), Bins: npmBins(doc.Name, doc.Bin)}
	var keywords []string
	if json.Unmarshal(doc.Keywords, &keywords) == nil {
		r.Keywords = clipList(keywords)
	}
	return r, nil
}

// npmBins are the program names of a package.json's bin: a string is one named like the
// package without its scope.
func npmBins(name string, raw json.RawMessage) []string {
	var one string
	if json.Unmarshal(raw, &one) == nil && one != "" {
		return []string{name[strings.LastIndexByte(name, '/')+1:]}
	}
	var bins map[string]string
	if json.Unmarshal(raw, &bins) != nil {
		return nil
	}
	var out []string
	for b := range bins {
		if programName.MatchString(b) {
			out = append(out, b)
		}
	}
	slices.Sort(out)
	return out
}

func (x *Index) pypiRelease(ctx context.Context, name, version string) (Release, error) {
	path := "/pypi/" + url.PathEscape(name) + "/json"
	if version != "" {
		path = "/pypi/" + url.PathEscape(name) + "/" + url.PathEscape(version) + "/json"
	}
	body, err := x.get(ctx, "PyPI", or(x.PyPIURL, "https://pypi.org")+path, "application/json", indexMaxBody)
	if errors.Is(err, errIndexNotFound) {
		if version == "" {
			return Release{}, invalid("PyPI has no project %s", name)
		}
		return Release{}, invalid("PyPI has no release %s of %s", version, name)
	}
	if err != nil {
		return Release{}, err
	}
	return readPyPIRelease(body)
}

// readPyPIRelease reads PyPI's JSON of a project or one of its releases.
func readPyPIRelease(body []byte) (Release, error) {
	var doc struct {
		Info struct {
			Name           string            `json:"name"`
			Version        string            `json:"version"`
			Summary        string            `json:"summary"`
			HomePage       string            `json:"home_page"`
			RequiresPython *string           `json:"requires_python"`
			ProjectURLs    map[string]string `json:"project_urls"`
			Keywords       *string           `json:"keywords"`
		} `json:"info"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return Release{}, fmt.Errorf("%w: PyPI answered what Studio can't read: %v", ErrIndex, err)
	}
	in := doc.Info
	if !agentproto.ValidPackage(agentproto.RegistryPyPI, in.Name) || !agentproto.ExactVersion(agentproto.RegistryPyPI, in.Version) {
		return Release{}, fmt.Errorf("%w: PyPI answered a release Studio can't read", ErrIndex)
	}
	r := Release{Registry: agentproto.RegistryPyPI, Package: in.Name, Version: in.Version, Description: clip(in.Summary, 500), Website: httpsURL(in.HomePage)}
	if in.RequiresPython != nil {
		r.RequiresPython = clip(strings.TrimSpace(*in.RequiresPython), 200)
	}
	// The source is the project URL that names it so, or failing that one on GitHub.
	for _, k := range slices.Sorted(maps.Keys(in.ProjectURLs)) {
		u := httpsURL(in.ProjectURLs[k])
		switch key := strings.ToLower(k); {
		case u == "":
		case key == "source" || key == "source code" || key == "repository" || key == "code":
			r.Repository = u
		case r.Repository == "" && strings.HasPrefix(u, "https://github.com/"):
			r.Repository = u
		case r.Website == "" && key == "homepage":
			r.Website = u
		}
	}
	if in.Keywords != nil {
		r.Keywords = clipList(strings.FieldsFunc(*in.Keywords, func(c rune) bool { return c == ',' || c == ' ' }))
	}
	return r, nil
}

// gitHubShorthand is package.json's owner/repo for a GitHub repository.
var gitHubShorthand = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9._-]{1,100}$`)

// repositoryURL reads package.json's repository: a URL, git+https://…, a {url} object, or a
// github:owner/repo or owner/repo shorthand. Only https addresses come back.
func repositoryURL(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		var obj struct {
			URL string `json:"url"`
		}
		if json.Unmarshal(raw, &obj) != nil {
			return ""
		}
		s = obj.URL
	}
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "git+")
	if rest, ok := strings.CutPrefix(s, "github:"); ok {
		s = "https://github.com/" + rest
	} else if gitHubShorthand.MatchString(s) {
		s = "https://github.com/" + s
	} else if rest, ok := strings.CutPrefix(s, "git://"); ok {
		s = "https://" + rest
	} else if rest, ok := strings.CutPrefix(s, "ssh://git@"); ok {
		s = "https://" + rest
	} else if rest, ok := strings.CutPrefix(s, "git@github.com:"); ok {
		s = "https://github.com/" + rest
	}
	return strings.TrimSuffix(httpsURL(s), ".git")
}

// httpsURL is s when it is an https URL with a host, else empty.
func httpsURL(s string) string {
	u, err := url.Parse(strings.TrimSpace(s))
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || len(s) > 2000 {
		return ""
	}
	return u.String()
}

func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "…"
}

func clipList(list []string) []string {
	var out []string
	for _, s := range list {
		if s = clip(s, 40); s != "" && len(out) < 12 {
			out = append(out, s)
		}
	}
	return out
}

// pythonOf picks the Python release r of a PyPI package runs on (PythonFor).
func pythonOf(r Release) (string, error) { return PythonFor(r.Package, r.Version, r.RequiresPython) }
