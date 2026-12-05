package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/version"
)

// RegistryURL is the official MCP Registry. Its API (v0.1) is a preview, and its data may be
// reset, so Studio keeps the server.json a server was set up from.
const RegistryURL = "https://registry.modelcontextprotocol.io"

// How long the registry's answers are kept, how many of them at most, and how much of one
// Studio reads.
const (
	registryTTL     = 5 * time.Minute
	registryEntries = 200
	registryMaxBody = 4 << 20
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
}

type registryCached struct {
	at   time.Time
	body []byte
}

// RegistryPage is one page of a search.
type RegistryPage struct {
	Servers    []RegistryServer `json:"servers"`
	NextCursor string           `json:"nextCursor,omitempty" doc:"Asks for the next page, with the same search"`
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
	Local     bool       `json:"local" doc:"It has an npm or PyPI package Studio can install and run in a VM of its own"`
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
	Unusable     string `json:"unusable,omitempty" doc:"Why Studio can't run it, such as an OCI image"`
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

// Search finds servers whose name holds q, at their latest versions. The registry wants at
// least 3 characters.
func (r *Registry) Search(ctx context.Context, q, cursor string) (RegistryPage, error) {
	q = strings.TrimSpace(q)
	if len(q) < 3 {
		return RegistryPage{}, invalid("search the registry with at least 3 characters")
	}
	v := url.Values{"search": {q}, "version": {"latest"}, "limit": {"30"}}
	if cursor != "" {
		v.Set("cursor", cursor)
	}
	body, err := r.get(ctx, "/v0.1/servers?"+v.Encode())
	if err != nil {
		return RegistryPage{}, err
	}
	var list struct {
		Servers  []registryEntry `json:"servers"`
		Metadata struct {
			NextCursor string `json:"nextCursor"`
		} `json:"metadata"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		return RegistryPage{}, fmt.Errorf("%w answered what Studio can't read: %v", ErrRegistry, err)
	}
	out := RegistryPage{Servers: []RegistryServer{}, NextCursor: list.Metadata.NextCursor}
	for _, e := range list.Servers {
		s, err := readRegistryEntry(e)
		if err != nil || s.Status == "deleted" {
			continue
		}
		out.Servers = append(out.Servers, s)
	}
	return out, nil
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
	if len(r.cache) >= registryEntries {
		for k, c := range r.cache {
			if now.Sub(c.at) >= registryTTL || len(r.cache) >= registryEntries {
				delete(r.cache, k)
			}
		}
	}
	r.cache[path] = registryCached{at: now, body: body}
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
