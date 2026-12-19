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

	"github.com/lukaskoebe/sandbox-studio/internal/version"
)

// RegistryURL is the official MCP Registry. Its API (v0.1) is a preview, and its data may be
// reset, so Studio keeps the server.json a server was set up from.
const RegistryURL = "https://registry.modelcontextprotocol.io"

// How long the registry's answers are kept, how many of them and how many bytes at most, and how
// much of one Studio reads.
const (
	registryTTL        = 5 * time.Minute
	registryEntries    = 200
	registryCacheBytes = 32 << 20
	registryMaxBody    = 4 << 20
)

// How many of the registry's pages of 100 a name search reads to rank, and how many of the best
// it shows. The registry answers by name, in alphabetical order: a word every io.github.* or
// app.vercel.* name holds would otherwise show those first.
const (
	registryPages = 3
	registryShown = 100
)

// ErrRegistry is the registry failing or answering in a way Studio can't read.
var ErrRegistry = errors.New("the MCP Registry")

// Registry searches the official MCP Registry from Studio's side; the browser never calls it.
// Answers are kept in memory for a few minutes.
type Registry struct {
	// BaseURL is the registry; empty is RegistryURL.
	BaseURL string
	// HTTPClient reaches it; nil dials public addresses only.
	HTTPClient *http.Client
	// Now is the clock; nil is time.Now.
	Now func() time.Time

	mu    sync.Mutex
	cache map[string]registryCached
	size  int
}

type registryCached struct {
	at   time.Time
	body []byte
}

// RegistryPage is what a search finds, best first.
type RegistryPage struct {
	Servers []RegistryServer `json:"servers"`
	More    bool             `json:"more,omitempty" doc:"The registry has more servers whose name holds the search than Studio ranked: search more precisely"`
	Domain  string           `json:"domain,omitempty" doc:"The search was a link to a website: the servers found are named after its domain or one above it, reversed (com.example/…)"`
	// Publishers are the domains the servers a link found are named after, which the registry
	// checked their publishers own: the link's, or one above it.
	Publishers []string `json:"publishers,omitempty" doc:"The domains the servers a link found are named after, which the registry checked their publishers own"`
}

// RegistryServer is one server of the registry, at its latest version.
type RegistryServer struct {
	Name        string           `json:"name" doc:"Its name in the registry, in reverse-DNS form: io.github.owner/server"`
	Title       string           `json:"title,omitempty"`
	Description string           `json:"description,omitempty"`
	Version     string           `json:"version"`
	WebsiteURL  string           `json:"websiteUrl,omitempty"`
	Repository  string           `json:"repository,omitempty" doc:"Its source code"`
	Remotes     []RegistryRemote `json:"remotes"`
	Packages    []RegistryPkg    `json:"packages"`
	// Remote and Local say whether Studio can set it up: it has a remote Studio reaches, or a
	// package Studio can run.
	Remote    bool       `json:"remote" doc:"It has a remote Studio reaches"`
	Local     bool       `json:"local" doc:"It has an npm or PyPI package or a container image Studio can install and run in a VM of its own"`
	Status    string     `json:"status,omitempty" doc:"The registry's status: active, deprecated or deleted"`
	UpdatedAt *time.Time `json:"updatedAt,omitempty"`
}

// RegistryRemote is a URL a server is reached at.
type RegistryRemote struct {
	Type    string   `json:"type" doc:"streamable-http or sse"`
	URL     string   `json:"url"`
	Headers []string `json:"headers" doc:"The headers it takes, by name"`
	Usable  bool     `json:"usable" doc:"Studio can reach it: https, with secrets in headers only"`
}

// RegistryPkg is a package a server runs from on the user's side.
type RegistryPkg struct {
	RegistryType string `json:"registryType" doc:"npm, pypi, oci, nuget, mcpb or cargo"`
	Identifier   string `json:"identifier"`
	Version      string `json:"version,omitempty"`
	Transport    string `json:"transport,omitempty" doc:"stdio, streamable-http or sse"`
	Usable       bool   `json:"usable" doc:"Studio can install it and run it in a VM of its own"`
	Unusable     string `json:"unusable,omitempty" doc:"Why Studio can't run it, such as one that serves HTTP itself"`
}

// registryEntry is one entry of the registry's answers: a server.json and the registry's own
// metadata.
type registryEntry struct {
	Server json.RawMessage `json:"server"`
	Meta   struct {
		Official struct {
			Status    string     `json:"status"`
			UpdatedAt *time.Time `json:"updatedAt"`
			IsLatest  bool       `json:"isLatest"`
		} `json:"io.modelcontextprotocol.registry/official"`
	} `json:"_meta"`
}

func (r *Registry) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *Registry) client() *http.Client {
	if r.HTTPClient != nil {
		return r.HTTPClient
	}
	return &http.Client{Transport: defaultTransport, Timeout: 20 * time.Second}
}

// Search finds servers whose name holds q, at their latest versions, best first: the
// publisher's own (com.q/… or io.github.q/…), then those whose own name holds q, then the rest,
// such as sites hosted under a domain that holds it (app.q.…). The registry wants at least 3
// characters. A link to a website (https://docs.example.com/…) finds what the site's owner
// published, under com.example or com.example.docs: the registry checks that a publisher owns
// the domain its servers are named after. A bare domain (example.com) finds both.
func (r *Registry) Search(ctx context.Context, q string) (RegistryPage, error) {
	q = strings.TrimSpace(q)
	host, link := siteHost(q)
	if link {
		found := map[string]RegistryServer{}
		more, err := r.searchSite(ctx, host, found)
		if err != nil {
			return RegistryPage{}, err
		}
		list := slices.Collect(maps.Values(found))
		rankServers(list, "", siteNamespaces(host))
		return RegistryPage{Servers: list, More: more, Domain: host, Publishers: publishers(list)}, nil
	}
	if len(q) < 3 {
		return RegistryPage{}, invalid("search the registry with at least 3 characters")
	}
	low := strings.ToLower(q)
	found := map[string]RegistryServer{}
	more, err := r.searchPages(ctx, low, registryPages, found, nil)
	if err != nil {
		return RegistryPage{}, err
	}
	own := map[string]bool{low: true}
	if label.MatchString(low) {
		// A word's publisher: a name search holding the word too often reads past it.
		if _, err := r.searchPages(ctx, "."+low+"/", 1, found, nil); err != nil {
			return RegistryPage{}, err
		}
		own["io.github."+low] = true
	}
	if host != "" {
		if _, err := r.searchSite(ctx, host, found); err != nil {
			return RegistryPage{}, err
		}
		maps.Copy(own, siteNamespaces(host))
	}
	list := slices.Collect(maps.Values(found))
	rankServers(list, low, own)
	if len(list) > registryShown {
		list, more = list[:registryShown], true
	}
	return RegistryPage{Servers: list, More: more}, nil
}

var (
	// label is a word that can be a publisher's name: a label of a domain, or a GitHub owner.
	label = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
	// hostName is a domain of two labels or more.
	hostName = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]{1,62}$`)
)

// siteHost reads the website a search names: a link with a scheme is only that (link), and a
// bare domain, with or without a path, may also be part of a name.
func siteHost(q string) (host string, link bool) {
	s := strings.ToLower(q)
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") {
			return "", false
		}
		s, link = u.Hostname(), true
	} else {
		s, _, _ = strings.Cut(s, "/")
	}
	s = strings.TrimPrefix(strings.TrimSuffix(s, "."), "www.")
	if !hostName.MatchString(s) {
		return "", false
	}
	return s, link
}

// siteNamespaces are the registry namespaces a site's owner publishes under: its domain and the
// domains above it, reversed, of two labels or more (docs.example.com: com.example and
// com.example.docs), at most four.
func siteNamespaces(host string) map[string]bool {
	labels := strings.Split(host, ".")
	slices.Reverse(labels)
	out := map[string]bool{}
	for n := 2; n <= len(labels) && n <= 5; n++ {
		out[strings.Join(labels[:n], ".")] = true
	}
	return out
}

// publishers are the domains servers are named after, shortest first: com.example/x is
// example.com's.
func publishers(list []RegistryServer) []string {
	seen := map[string]bool{}
	for _, s := range list {
		ns, _, _ := strings.Cut(strings.ToLower(s.Name), "/")
		labels := strings.Split(ns, ".")
		slices.Reverse(labels)
		seen[strings.Join(labels, ".")] = true
	}
	out := slices.Collect(maps.Keys(seen))
	slices.SortFunc(out, func(a, b string) int { return cmp.Or(cmp.Compare(len(a), len(b)), strings.Compare(a, b)) })
	return out
}

// searchSite adds the servers named after a site's domain, or a domain above it, and says
// whether the registry has more.
func (r *Registry) searchSite(ctx context.Context, host string, found map[string]RegistryServer) (bool, error) {
	more := false
	for ns := range siteNamespaces(host) {
		m, err := r.searchPages(ctx, ns+"/", 1, found, func(name string) bool { return strings.HasPrefix(name, ns+"/") })
		if err != nil {
			return false, err
		}
		more = more || m
	}
	return more, nil
}

// searchPages adds up to pages of the registry's answers to a name search to found, those keep
// holds when it's set, and says whether the registry has more.
func (r *Registry) searchPages(ctx context.Context, q string, pages int, found map[string]RegistryServer, keep func(string) bool) (bool, error) {
	cursor := ""
	for range pages {
		v := url.Values{"search": {q}, "version": {"latest"}, "limit": {"100"}}
		if cursor != "" {
			v.Set("cursor", cursor)
		}
		body, err := r.get(ctx, "/v0.1/servers?"+v.Encode())
		if err != nil {
			return false, err
		}
		var list struct {
			Servers  []registryEntry `json:"servers"`
			Metadata struct {
				NextCursor string `json:"nextCursor"`
			} `json:"metadata"`
		}
		if err := json.Unmarshal(body, &list); err != nil {
			return false, fmt.Errorf("%w answered what Studio can't read: %v", ErrRegistry, err)
		}
		for _, e := range list.Servers {
			s, err := readRegistryEntry(e)
			if err != nil || s.Status == "deleted" || (keep != nil && !keep(strings.ToLower(s.Name))) {
				continue
			}
			found[s.Name] = s
		}
		if cursor = list.Metadata.NextCursor; cursor == "" {
			return false, nil
		}
	}
	return true, nil
}

// rankServers orders a search's servers: first a publisher's own (a namespace in own, or one of
// two labels ending in q: com.q, dev.q), then those whose own name, after the slash, is q, then
// those whose own name holds it, then the rest. Within each, deprecated ones last, those Studio
// can set up first, then by name.
func rankServers(list []RegistryServer, q string, own map[string]bool) {
	tier := func(s RegistryServer) int {
		ns, name, _ := strings.Cut(strings.ToLower(s.Name), "/")
		_, last, two := strings.Cut(ns, ".")
		switch {
		case own[ns] || (q != "" && two && last == q):
			return 0
		case q != "" && (name == q || strings.EqualFold(s.Title, q)):
			return 1
		case q != "" && strings.Contains(name, q):
			return 2
		}
		return 3
	}
	rank := func(s RegistryServer) [3]int {
		r := [3]int{tier(s), 0, 0}
		if s.Status == "deprecated" {
			r[1] = 1
		}
		if !s.Remote && !s.Local {
			r[2] = 1
		}
		return r
	}
	ranks := map[string][3]int{}
	for _, s := range list {
		ranks[s.Name] = rank(s)
	}
	slices.SortFunc(list, func(a, b RegistryServer) int {
		ra, rb := ranks[a.Name], ranks[b.Name]
		return cmp.Or(cmp.Compare(ra[0], rb[0]), cmp.Compare(ra[1], rb[1]), cmp.Compare(ra[2], rb[2]), strings.Compare(a.Name, b.Name))
	})
}

// Get returns one version of a server ("latest" for the newest): what Studio shows of it, and
// its server.json as the registry has it, which a setup keeps.
func (r *Registry) Get(ctx context.Context, name, version string) (RegistryServer, json.RawMessage, error) {
	if name == "" || strings.Count(name, "/") != 1 {
		return RegistryServer{}, nil, invalid("%q is no registry name: want namespace/name", name)
	}
	if version == "" {
		version = "latest"
	}
	body, err := r.get(ctx, "/v0.1/servers/"+url.PathEscape(name)+"/versions/"+url.PathEscape(version))
	if err != nil {
		return RegistryServer{}, nil, err
	}
	var e registryEntry
	if err := json.Unmarshal(body, &e); err != nil {
		return RegistryServer{}, nil, fmt.Errorf("%w answered what Studio can't read: %v", ErrRegistry, err)
	}
	s, err := readRegistryEntry(e)
	if err != nil {
		return RegistryServer{}, nil, err
	}
	return s, e.Server, nil
}

// readRegistryEntry reads what Studio shows of an entry.
func readRegistryEntry(e registryEntry) (RegistryServer, error) {
	var sj struct {
		Name        string `json:"name"`
		Title       string `json:"title"`
		Description string `json:"description"`
		Version     string `json:"version"`
		WebsiteURL  string `json:"websiteUrl"`
		Repository  struct {
			URL string `json:"url"`
		} `json:"repository"`
		Remotes  []Remote  `json:"remotes"`
		Packages []Package `json:"packages"`
	}
	if err := json.Unmarshal(e.Server, &sj); err != nil {
		return RegistryServer{}, fmt.Errorf("%w has an entry Studio can't read: %v", ErrRegistry, err)
	}
	if sj.Name == "" {
		return RegistryServer{}, fmt.Errorf("%w has an entry without a name", ErrRegistry)
	}
	s := RegistryServer{Name: sj.Name, Title: sj.Title, Description: sj.Description, Version: sj.Version, WebsiteURL: sj.WebsiteURL,
		Repository: sj.Repository.URL, Remotes: []RegistryRemote{}, Packages: []RegistryPkg{}, Status: e.Meta.Official.Status,
		UpdatedAt: e.Meta.Official.UpdatedAt}
	for _, rm := range sj.Remotes {
		x := RegistryRemote{Type: rm.Type, URL: rm.URL, Headers: []string{}, Usable: checkRemote(rm) == nil}
		for _, h := range rm.Headers {
			x.Headers = append(x.Headers, h.Name)
		}
		s.Remotes = append(s.Remotes, x)
		s.Remote = s.Remote || x.Usable
	}
	for _, p := range sj.Packages {
		x := RegistryPkg{RegistryType: p.RegistryType, Identifier: p.Identifier, Version: p.Version, Usable: true}
		if p.Transport != nil {
			x.Transport = p.Transport.Type
		}
		if err := checkPackage(p); err != nil {
			x.Usable, x.Unusable = false, err.Error()
		}
		s.Packages = append(s.Packages, x)
		s.Local = s.Local || x.Usable
	}
	return s, nil
}

// get fetches a path of the registry, or its answer of the last few minutes.
func (r *Registry) get(ctx context.Context, path string) ([]byte, error) {
	now := r.now()
	r.mu.Lock()
	if c, ok := r.cache[path]; ok && now.Sub(c.at) < registryTTL {
		r.mu.Unlock()
		return c.body, nil
	}
	r.mu.Unlock()
	base := r.BaseURL
	if base == "" {
		base = RegistryURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(base, "/")+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "sandbox-studio/"+version.Version)
	resp, err := r.client().Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w can't be reached: %v", ErrRegistry, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, registryMaxBody+1))
	if err != nil {
		return nil, fmt.Errorf("%w can't be read: %v", ErrRegistry, err)
	}
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return nil, invalid("the MCP Registry has no such server")
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("%w answered %s", ErrRegistry, resp.Status)
	case len(body) > registryMaxBody:
		return nil, fmt.Errorf("%w answered with more than %d MiB", ErrRegistry, registryMaxBody>>20)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cache == nil {
		r.cache = map[string]registryCached{}
	}
	if old, ok := r.cache[path]; ok {
		r.size -= len(old.body)
		delete(r.cache, path)
	}
	full := func() bool { return len(r.cache) >= registryEntries || r.size+len(body) > registryCacheBytes }
	if full() {
		for k, c := range r.cache {
			if now.Sub(c.at) >= registryTTL || full() {
				r.size -= len(c.body)
				delete(r.cache, k)
			}
		}
	}
	r.cache[path] = registryCached{at: now, body: body}
	r.size += len(body)
	return body, nil
}

// ParseRegistry reads a registry entry's server.json as custom JSON is read, keeping only the
// remotes Studio reaches. Its packages stay: those Studio can't run say why.
func ParseRegistry(raw json.RawMessage) (Parsed, error) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		return Parsed{}, fmt.Errorf("%w has an entry Studio can't read: %v", ErrRegistry, err)
	}
	var remotes []json.RawMessage
	_ = json.Unmarshal(doc["remotes"], &remotes)
	usable := []json.RawMessage{}
	for _, r := range remotes {
		var rm Remote
		if json.Unmarshal(r, &rm) == nil && checkRemote(rm) == nil {
			usable = append(usable, r)
		}
	}
	var packages []json.RawMessage
	_ = json.Unmarshal(doc["packages"], &packages)
	if len(usable) == 0 && len(packages) == 0 {
		if len(remotes) > 0 {
			return Parsed{}, invalid("none of the server's remotes is one Studio reaches: it wants https, with secrets in headers only")
		}
		return Parsed{}, invalid("the entry has no remotes and no packages")
	}
	if len(usable) < len(remotes) {
		if len(usable) == 0 {
			delete(doc, "remotes")
		} else {
			doc["remotes"], _ = json.Marshal(usable)
		}
		var err error
		if raw, err = json.Marshal(doc); err != nil {
			return Parsed{}, err
		}
	}
	return parseServerJSON(raw)
}
