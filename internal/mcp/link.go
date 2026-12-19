package mcp

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// A server no registry lists is added by its link or its package's name
// (docs/mcp.md#adding-a-server-by-its-link): a GitHub repository, an npm package or a PyPI
// project. Studio reads what the repository or the package says about running it, its
// server.json, the package it publishes, or the mcpServers entries of its README, and drafts
// Custom JSON of each, every package pinned to an exact version. A draft is then read as pasted
// Custom JSON is. Everything fetched is data: Studio parses it and runs none of it.

// Limits of a lookup.
const (
	linkMaxFile    = 1 << 20          // bytes read of a file
	linkMaxBlocks  = 32               // code blocks read of a document
	linkMaxLinked  = 4                // documents the README links to, read when it has no entry
	linkMaxDrafts  = 8                // drafts kept
	linkMaxSkipped = 8                // configurations kept that Studio can't set up
	linkTimeout    = 30 * time.Second // for the whole lookup
)

// LinkLookup is what a link or a package name points at, and the drafts Studio made of it.
type LinkLookup struct {
	Name        string `json:"name" doc:"What was looked up, such as github.com/owner/repo or npm some-mcp 1.2.3"`
	Description string `json:"description,omitempty"`
	Source      string `json:"source,omitempty" doc:"The source code's address"`
	Search      string `json:"search,omitempty" doc:"The repository's name, to search the MCP Registry for when Studio can't set the repository up"`
	// Drafts are Custom JSON, best first.
	Drafts []LinkDraft `json:"drafts" doc:"Custom JSON for parseMCPServer and createMCPServer, each package pinned to an exact version, best first"`
	// Skipped are configurations the source shows that Studio can't set up.
	Skipped []LinkSkipped `json:"skipped" doc:"Configurations the source shows that Studio can't set up, and why"`
}

// LinkDraft is Custom JSON Studio made of what a repository or package says.
type LinkDraft struct {
	JSON   string   `json:"json" doc:"Custom JSON: a server.json, or an mcpServers entry"`
	Title  string   `json:"title" doc:"What it runs or reaches: a command line or a URL"`
	Label  string   `json:"label,omitempty" doc:"The heading the document puts above it, such as Using a bot token"`
	From   string   `json:"from" doc:"Where Studio read it: server.json, a document of the repository, or npm or PyPI"`
	Fields []string `json:"fields" doc:"The values it takes, which the setup form asks for"`
	Notes  []string `json:"notes" doc:"What Studio changed, such as a version it pinned"`
}

// LinkSkipped is a configuration Studio can't set up.
type LinkSkipped struct {
	Title string `json:"title"`
	Label string `json:"label,omitempty"`
	From  string `json:"from"`
	Why   string `json:"why"`
	// FromSource is a server that runs from its repository's checkout, not a published package.
	FromSource bool `json:"fromSource,omitempty" doc:"It runs from the repository's source, which Studio can't install yet"`
	// JSON is the document's entry, to change in Custom JSON into something Studio runs.
	JSON string `json:"json,omitempty" doc:"The document's entry as Custom JSON, its example values as fields, to change before it is read"`
}

// PackageHit is an npm package a search found.
type PackageHit struct {
	Package         string `json:"package"`
	Version         string `json:"version" doc:"Its latest release"`
	Description     string `json:"description,omitempty"`
	Repository      string `json:"repository,omitempty"`
	WeeklyDownloads int    `json:"weeklyDownloads"`
}

// linkRef is what a link or a name points at: a GitHub repository, or a package.
type linkRef struct {
	gitHub           bool
	owner, repo, ref string // ref is HEAD for the default branch
	dir, file        string // a directory of the repository, or one of its documents
	registry         string // empty for a bare name, which npm or PyPI may have
	pkg, version     string // version is empty for the latest
	endpoint         string // a link elsewhere: taken as the server's own address
}

var (
	gitHubOwner = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}$`)
	gitHubRepo  = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)
	gitRef      = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)
	repoPath    = regexp.MustCompile(`^[A-Za-z0-9._ -]+(/[A-Za-z0-9._ -]+)*$`)
)

// parseLinkRef reads a GitHub repository's link or owner/repo, an npm package's link or name
// (npm:name, @scope/name, name@1.2.3), or a PyPI project's (pypi:name, name==1.2.3). A bare
// name may be either's.
func parseLinkRef(text string) (linkRef, error) {
	s := strings.TrimSpace(text)
	if s == "" || len(s) > 500 {
		return linkRef{}, invalid("give a link to a GitHub repository, an npm package or a PyPI project, or a package's name")
	}
	s = strings.TrimPrefix(s, "git+")
	if reg, rest, ok := strings.Cut(s, ":"); ok && (reg == agentproto.RegistryNPM || reg == agentproto.RegistryPyPI) {
		return packageRef(reg, rest)
	}
	low := strings.ToLower(s)
	for _, host := range []string{"github.com/", "www.github.com/", "npmjs.com/", "www.npmjs.com/", "pypi.org/", "registry.npmjs.org/"} {
		if strings.HasPrefix(low, host) {
			s = "https://" + s
		}
	}
	if strings.Contains(s, "://") {
		return parseLinkURL(s)
	}
	if rest, ok := strings.CutPrefix(s, "git@github.com:"); ok {
		return parseLinkURL("https://github.com/" + rest)
	}
	if !strings.HasPrefix(s, "@") && strings.Count(s, "/") == 1 {
		owner, repo, _ := strings.Cut(s, "/")
		return gitHubRef(owner, repo, nil)
	}
	return packageRef("", s)
}

func parseLinkURL(s string) (linkRef, error) {
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return linkRef{}, invalid("Studio reads https links to github.com, npmjs.com and pypi.org")
	}
	var parts []string
	for p := range strings.SplitSeq(u.Path, "/") {
		if p != "" {
			parts = append(parts, p)
		}
	}
	switch strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.") {
	case "github.com":
		if len(parts) < 2 {
			return linkRef{}, invalid("a GitHub link names a repository, such as https://github.com/owner/repo")
		}
		return gitHubRef(parts[0], parts[1], parts[2:])
	case "npmjs.com":
		if len(parts) < 2 || parts[0] != "package" {
			return linkRef{}, invalid("an npm link names a package, such as https://www.npmjs.com/package/name")
		}
		name, rest := parts[1], parts[2:]
		if strings.HasPrefix(name, "@") && len(rest) > 0 {
			name, rest = name+"/"+rest[0], rest[1:]
		}
		version := ""
		if len(rest) >= 2 && rest[0] == "v" {
			version = rest[1]
		}
		return packageRef(agentproto.RegistryNPM, name+versionSuffix("@", version))
	case "registry.npmjs.org":
		name, err := url.PathUnescape(strings.Join(parts, "/"))
		if err != nil {
			return linkRef{}, invalid("%q isn't an npm package's link", s)
		}
		return packageRef(agentproto.RegistryNPM, name)
	case "pypi.org":
		if len(parts) < 2 || parts[0] != "project" {
			return linkRef{}, invalid("a PyPI link names a project, such as https://pypi.org/project/name/")
		}
		version := ""
		if len(parts) >= 3 {
			version = parts[2]
		}
		return packageRef(agentproto.RegistryPyPI, parts[1]+versionSuffix("==", version))
	}
	// A link elsewhere is the address a server answers at, such as https://mcp.example.com/mcp.
	if u.Hostname() == "" || u.User != nil {
		return linkRef{}, invalid("%q isn't a server's address", s)
	}
	return linkRef{endpoint: s}, nil
}

func versionSuffix(sep, version string) string {
	if version == "" {
		return ""
	}
	return sep + version
}

// gitHubRef is a repository, with the rest of a link's path: tree/<ref>/<dir> or
// blob/<ref>/<file>.
func gitHubRef(owner, repo string, rest []string) (linkRef, error) {
	repo = strings.TrimSuffix(repo, ".git")
	if !gitHubOwner.MatchString(owner) || !gitHubRepo.MatchString(repo) || repo == "." || repo == ".." {
		return linkRef{}, invalid("%s/%s isn't a GitHub repository's name", owner, repo)
	}
	r := linkRef{gitHub: true, owner: owner, repo: repo, ref: "HEAD"}
	if len(rest) >= 2 && (rest[0] == "tree" || rest[0] == "blob") {
		if !gitRef.MatchString(rest[1]) || strings.Contains(rest[1], "..") {
			return linkRef{}, invalid("%q isn't a branch or tag Studio reads", rest[1])
		}
		r.ref = rest[1]
		p := strings.Join(rest[2:], "/")
		if p != "" && (!repoPath.MatchString(p) || slices.Contains(rest[2:], "..") || slices.Contains(rest[2:], ".")) {
			return linkRef{}, invalid("%q isn't a path Studio reads", p)
		}
		switch {
		case rest[0] == "tree":
			r.dir = p
		case isMarkdown(p):
			r.file = p
		default:
			r.dir = strings.TrimPrefix(path.Dir(p), ".")
		}
	}
	return r, nil
}

// packageRef reads name, name@version (npm) or name==version (PyPI) of registry, or of either
// when registry is empty. latest, or no version, is the newest release.
func packageRef(registry, spec string) (linkRef, error) {
	name, version := spec, ""
	if n, v, ok := strings.Cut(spec, "=="); ok {
		name, version = n, v
		if registry == "" {
			registry = agentproto.RegistryPyPI
		}
	} else if at := strings.LastIndex(spec, "@"); at > 0 {
		name, version = spec[:at], spec[at+1:]
	}
	if version == "latest" {
		version = ""
	}
	valid := slices.ContainsFunc(registries(registry), func(reg string) bool {
		return agentproto.ValidPackage(reg, name) && (version == "" || agentproto.ExactVersion(reg, version))
	})
	if !valid {
		return linkRef{}, invalid("%q isn't a package Studio reads: give its name, such as some-mcp, or one release of it, such as some-mcp@1.2.3", spec)
	}
	return linkRef{registry: registry, pkg: name, version: version}, nil
}

// registries are registry, or both when it is empty.
func registries(registry string) []string {
	if registry == "" {
		return []string{agentproto.RegistryNPM, agentproto.RegistryPyPI}
	}
	return []string{registry}
}

// Lookup reads what a link or a package name points at, and drafts Custom JSON of what it says
// about running the server. It fails when it finds nothing at all; a source whose
// configurations Studio can't set up comes back with them as Skipped.
func (x *Index) Lookup(ctx context.Context, text string) (LinkLookup, error) {
	ref, err := parseLinkRef(text)
	if err != nil {
		return LinkLookup{}, err
	}
	if ref.endpoint != "" {
		return lookupEndpoint(ref.endpoint)
	}
	ctx, cancel := context.WithTimeout(ctx, linkTimeout)
	defer cancel()
	if ref.gitHub {
		return x.lookupGitHub(ctx, ref)
	}
	return x.lookupPackage(ctx, ref)
}

// lookupEndpoint drafts the server that answers at a link: an entry of type http with that
// address, which setting it up connects to, finding the sign-in it asks for. Nothing is
// fetched here.
func lookupEndpoint(address string) (LinkLookup, error) {
	p, err := ParseCustom([]byte(address))
	if err != nil {
		return LinkLookup{}, err
	}
	b, err := json.MarshalIndent(map[string]any{"mcpServers": map[string]any{p.Slug: map[string]any{"type": "http", "url": address}}}, "", "  ")
	if err != nil {
		return LinkLookup{}, err
	}
	u, _ := url.Parse(address)
	return LinkLookup{Name: u.Host + strings.TrimSuffix(u.Path, "/"), Skipped: []LinkSkipped{},
		Drafts: []LinkDraft{{JSON: string(b), Title: address, From: "the link", Fields: []string{},
			Notes: []string{"Taken as the address the server answers at. A key it needs goes in a header: Edit adds one."}}}}, nil
}

// lookupPackage drafts an npm package or a PyPI project: from the mcpServers entries of its
// repository's README that run it, else the package alone.
func (x *Index) lookupPackage(ctx context.Context, ref linkRef) (LinkLookup, error) {
	var releases []Release
	for _, reg := range registries(ref.registry) {
		if !agentproto.ValidPackage(reg, ref.pkg) || (ref.version != "" && !agentproto.ExactVersion(reg, ref.version)) {
			continue
		}
		r, err := x.Release(ctx, reg, ref.pkg, ref.version)
		switch {
		case err == nil:
			releases = append(releases, r)
		case !errors.Is(err, ErrInvalid) || ref.registry != "":
			return LinkLookup{}, err
		}
	}
	if len(releases) == 0 {
		return LinkLookup{}, invalid("neither npm nor PyPI has a package %s", ref.pkg)
	}
	out := LinkLookup{Drafts: []LinkDraft{}, Skipped: []LinkSkipped{}}
	var names []string
	for _, r := range releases {
		names = append(names, registryLabel(r.Registry)+" "+r.Package+" "+r.Version)
		out.Description = cmp.Or(out.Description, r.Description)
		out.Source = cmp.Or(out.Source, r.Repository)
		d := newDrafter(x)
		d.only = &r
		d.pinned[pinKey(r.Registry, r.Package)] = r.Version
		if gh, ok := repositoryRef(r.Repository); ok {
			// The repository failing leaves the package alone to draft.
			d.scanReadme(ctx, gh)
		}
		if !d.has(r) {
			d.bare(r, nil)
		}
		out.Drafts = append(out.Drafts, d.drafts...)
		out.Skipped = append(out.Skipped, d.skipped...)
	}
	out.Name = strings.Join(names, " and ")
	return out, nil
}

// lookupGitHub drafts a repository, or a directory of one: its server.json, the mcpServers
// entries of its README (or of the documents the README links to, when it has none), and the
// npm or PyPI package it publishes. A link to a document drafts that document's entries.
func (x *Index) lookupGitHub(ctx context.Context, ref linkRef) (LinkLookup, error) {
	name := "github.com/" + ref.owner + "/" + ref.repo
	out := LinkLookup{Name: name, Source: "https://" + name, Search: ref.repo}
	switch {
	case ref.file != "":
		out.Name += "/" + ref.file
		out.Source += "/blob/" + ref.ref + "/" + ref.file
	case ref.dir != "":
		out.Name += "/" + ref.dir
		out.Source += "/tree/" + ref.ref + "/" + ref.dir
	}
	d := newDrafter(x)
	if ref.file != "" {
		raw, err := x.repoFile(ctx, ref, ref.file)
		if err != nil {
			return out, err
		}
		if raw == nil {
			return out, invalid("%s has no %s, or isn't a public repository", name, ref.file)
		}
		d.scanDoc(ctx, ref.file, raw)
		return d.finish(out, true)
	}
	found := false
	raw, err := x.repoFile(ctx, ref, path.Join(ref.dir, "server.json"))
	if err != nil {
		return out, err
	}
	if raw != nil {
		found = true
		out.Description = d.serverJSON(raw)
	}
	var published []Release
	var scripts []string
	for _, file := range []string{"package.json", "pyproject.toml"} {
		raw, err := x.repoFile(ctx, ref, path.Join(ref.dir, file))
		if err != nil {
			return out, err
		}
		if raw == nil {
			continue
		}
		found = true
		registry, pkg, desc := agentproto.RegistryNPM, "", ""
		if file == "package.json" {
			pkg, desc = readPackageJSON(raw)
		} else {
			registry = agentproto.RegistryPyPI
			pkg, desc, scripts = readPyproject(string(raw))
		}
		out.Description = cmp.Or(out.Description, desc)
		if pkg == "" {
			continue
		}
		r, err := x.Release(ctx, registry, pkg, "")
		switch {
		case errors.Is(err, ErrInvalid):
			d.skip(LinkSkipped{Title: registryLabel(registry) + " " + pkg, From: file, FromSource: true,
				Why: registryLabel(registry) + " has no package " + pkg + ": Studio installs published packages"})
		case err != nil:
			return out, err
		case !sameRepository(ref, r.Repository):
			d.skip(LinkSkipped{Title: registryLabel(registry) + " " + pkg + " " + r.Version, From: file,
				Why: registryLabel(registry) + "'s " + pkg + " comes from " + cmp.Or(r.Repository, "a repository it doesn't name") + ", not this one"})
		default:
			published = append(published, r)
			d.pinned[pinKey(r.Registry, r.Package)] = r.Version
			out.Description = cmp.Or(out.Description, r.Description)
		}
	}
	if d.scanReadme(ctx, ref) {
		found = true
	}
	for _, r := range published {
		if !d.has(r) {
			d.bare(r, scripts)
		}
	}
	return d.finish(out, found)
}

// repoFile reads a file of the repository, or nil when it has none.
func (x *Index) repoFile(ctx context.Context, ref linkRef, p string) ([]byte, error) {
	parts := strings.Split(p, "/")
	for i, s := range parts {
		parts[i] = url.PathEscape(s)
	}
	u := or(x.GitHubRaw, "https://raw.githubusercontent.com") + "/" + ref.owner + "/" + ref.repo + "/" + ref.ref + "/" + strings.Join(parts, "/")
	body, err := x.get(ctx, "GitHub", u, "text/plain", linkMaxFile)
	if errors.Is(err, errIndexNotFound) {
		return nil, nil
	}
	return body, err
}

// SearchPackages searches npm for packages with the keyword mcp, for servers the registry
// doesn't list. PyPI has no search: a PyPI project is looked up by its name.
func (x *Index) SearchPackages(ctx context.Context, text string) ([]PackageHit, error) {
	q := strings.TrimSpace(text) + " keywords:mcp"
	u := or(x.NPMURL, "https://registry.npmjs.org") + "/-/v1/search?size=10&text=" + url.QueryEscape(q)
	body, err := x.get(ctx, "npm", u, "application/json", linkMaxFile)
	if errors.Is(err, errIndexNotFound) {
		return nil, fmt.Errorf("%w: npm's search answered 404", ErrIndex)
	}
	if err != nil {
		return nil, err
	}
	var res struct {
		Objects []struct {
			Package struct {
				Name        string `json:"name"`
				Version     string `json:"version"`
				Description string `json:"description"`
				Links       struct {
					Repository string `json:"repository"`
				} `json:"links"`
			} `json:"package"`
			Downloads struct {
				Weekly int `json:"weekly"`
			} `json:"downloads"`
		} `json:"objects"`
	}
	if err := json.Unmarshal(body, &res); err != nil {
		return nil, fmt.Errorf("%w: npm's search answered what Studio can't read", ErrIndex)
	}
	out := []PackageHit{}
	for _, o := range res.Objects {
		p := o.Package
		if !agentproto.ValidPackage(agentproto.RegistryNPM, p.Name) || !agentproto.ExactVersion(agentproto.RegistryNPM, p.Version) {
			continue
		}
		out = append(out, PackageHit{Package: p.Name, Version: p.Version, Description: clip(p.Description, 300),
			Repository: repositoryURL(rawString(p.Links.Repository)), WeeklyDownloads: max(o.Downloads.Weekly, 0)})
	}
	return out, nil
}

// repositoryRef is a package's GitHub repository, from its repository's address.
func repositoryRef(repo string) (linkRef, bool) {
	rest, ok := strings.CutPrefix(repo, "https://github.com/")
	if !ok {
		return linkRef{}, false
	}
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) < 2 {
		return linkRef{}, false
	}
	ref, err := gitHubRef(parts[0], parts[1], parts[2:])
	return ref, err == nil
}

// sameRepository reports whether a package's repository is ref's, so that a package.json's
// name, which anyone may have published, is taken only for the package this repository
// publishes.
func sameRepository(ref linkRef, repo string) bool {
	r, ok := repositoryRef(repo)
	return ok && strings.EqualFold(r.owner, ref.owner) && strings.EqualFold(r.repo, ref.repo)
}

// drafter collects the drafts of one lookup.
type drafter struct {
	x *Index
	// pinned are the versions of packages looked up, by pinKey, so that an entry that runs one
	// gets that version.
	pinned map[string]string
	// only, when set, keeps the entries that run this release.
	only    *Release
	drafts  []LinkDraft
	skipped []LinkSkipped
	seen    map[string]bool
	err     error // npm, PyPI or GitHub failing
}

func newDrafter(x *Index) *drafter {
	return &drafter{x: x, pinned: map[string]string{}, drafts: []LinkDraft{}, skipped: []LinkSkipped{}, seen: map[string]bool{}}
}

func pinKey(registry, name string) string { return registry + ":" + normalName(registry, name) }

func (d *drafter) fail(err error) {
	if d.err == nil {
		d.err = err
	}
}

// finish is the lookup's answer: its drafts and what it skipped, or why it found nothing.
func (d *drafter) finish(out LinkLookup, found bool) (LinkLookup, error) {
	// A package before a container image of the same server, which takes a bigger VM.
	image := func(dr LinkDraft) int {
		if strings.HasPrefix(dr.Title, "docker ") || strings.HasPrefix(dr.Title, "podman ") {
			return 1
		}
		return 0
	}
	slices.SortStableFunc(d.drafts, func(a, b LinkDraft) int { return image(a) - image(b) })
	out.Drafts, out.Skipped = d.drafts, d.skipped
	switch {
	case len(out.Drafts) > 0 || len(out.Skipped) > 0:
		return out, nil
	case d.err != nil:
		return out, d.err
	case !found:
		return out, invalid("Studio found no README, server.json, package.json or pyproject.toml in %s: is it a public repository?", out.Name)
	}
	return out, invalid("Studio found nothing to set up in %s: no server.json, no npm or PyPI package it publishes, and no mcpServers entry in its README", out.Name)
}

func (d *drafter) add(dr LinkDraft) {
	if d.seen[dr.JSON] || len(d.drafts) >= linkMaxDrafts {
		return
	}
	d.seen[dr.JSON] = true
	if dr.Notes == nil {
		dr.Notes = []string{}
	}
	dr.Fields = fieldsOf(dr.JSON)
	d.drafts = append(d.drafts, dr)
}

func (d *drafter) skip(s LinkSkipped) {
	key := s.Title + "\x00" + s.Why
	if d.seen[key] || len(d.skipped) >= linkMaxSkipped {
		return
	}
	d.seen[key] = true
	s.Title = clip(s.Title, 200)
	d.skipped = append(d.skipped, s)
}

// fieldsOf are the values a draft takes: its ${NAME}s, and a server.json's variables and
// headers, in order.
func fieldsOf(raw string) []string {
	out := []string{}
	add := func(name string) {
		if !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	for _, m := range claudeVariable.FindAllStringSubmatch(raw, -1) {
		add(m[1])
	}
	var sj ServerJSON
	if json.Unmarshal([]byte(raw), &sj) == nil {
		for _, p := range sj.Packages {
			for _, e := range p.EnvironmentVariables {
				add(e.Name)
			}
		}
		for _, r := range sj.Remotes {
			for _, h := range r.Headers {
				add(h.Name)
			}
		}
	}
	return out
}

// has reports whether a draft runs r's package already.
func (d *drafter) has(r Release) bool {
	for _, dr := range d.drafts {
		p, err := ParseCustom([]byte(dr.JSON))
		if err != nil {
			continue
		}
		for _, pkg := range p.Server.Packages {
			if pkg.RegistryType == r.Registry && normalName(r.Registry, pkg.Identifier) == normalName(r.Registry, r.Package) {
				return true
			}
		}
	}
	return false
}

// serverJSON drafts a repository's server.json as it is, and answers its description.
func (d *drafter) serverJSON(raw []byte) string {
	var sj ServerJSON
	_ = json.Unmarshal(raw, &sj)
	title := cmp.Or(sj.Title, sj.Name, "server.json")
	if _, err := ParseCustom(raw); err != nil {
		d.skip(LinkSkipped{Title: title, From: "server.json", Why: reason(err)})
		return ""
	}
	d.add(LinkDraft{JSON: string(raw), Title: title, From: "server.json"})
	return clip(sj.Description, 500)
}

func reason(err error) string {
	return strings.TrimPrefix(err.Error(), ErrInvalid.Error()+": ")
}

// bare drafts a package run without arguments or values: the user adds them in Custom JSON
// when its docs name some.
func (d *drafter) bare(r Release, scripts []string) {
	from := registryLabel(r.Registry)
	notes := []string{"Studio found no example of running it, so it runs with no arguments and no values: edit it to add the ones its docs name"}
	var args []string
	switch r.Registry {
	case agentproto.RegistryNPM:
		unscoped := r.Package[strings.LastIndexByte(r.Package, '/')+1:]
		switch {
		case len(r.Bins) == 0:
			d.skip(LinkSkipped{Title: "npm " + r.Package + " " + r.Version, From: from, Why: "it has no program: its package.json lists no bin"})
			return
		case len(r.Bins) == 1 || slices.Contains(r.Bins, unscoped):
			args = []string{"-y", r.Package + "@" + r.Version}
		default:
			args = []string{"-y", "-p", r.Package + "@" + r.Version, r.Bins[0]}
			notes = append(notes, "It has several programs, "+strings.Join(r.Bins, ", ")+": this runs "+r.Bins[0])
		}
		d.entry(unscoped, "", from, map[string]any{"command": "npx", "args": args}, notes)
	case agentproto.RegistryPyPI:
		args = []string{r.Package + "==" + r.Version}
		if len(scripts) == 1 && normalName(agentproto.RegistryPyPI, scripts[0]) != normalName(agentproto.RegistryPyPI, r.Package) {
			args = []string{"--from", r.Package + "==" + r.Version, scripts[0]}
		}
		d.entry(r.Package, "", from, map[string]any{"command": "uvx", "args": args}, notes)
	}
}

// entry drafts an mcpServers entry, if Studio reads it as Custom JSON.
func (d *drafter) entry(name, label, from string, e map[string]any, notes []string) {
	title, _ := e["url"].(string)
	if title == "" {
		args, _ := e["args"].([]string)
		title = strings.TrimSpace(fmt.Sprint(e["command"]) + " " + strings.Join(args, " "))
	}
	b, err := json.MarshalIndent(map[string]any{"mcpServers": map[string]any{slugFrom(name): e}}, "", "  ")
	if err != nil {
		return
	}
	if _, err := ParseCustom(b); err != nil {
		d.skip(LinkSkipped{Title: title, Label: label, From: from, Why: reason(err)})
		return
	}
	d.add(LinkDraft{JSON: string(b), Title: title, Label: label, From: from, Notes: notes})
}

func rawString(s string) json.RawMessage {
	b, err := json.Marshal(s)
	if err != nil {
		panic(err)
	}
	return b
}

func registryLabel(registry string) string {
	if registry == agentproto.RegistryPyPI {
		return "PyPI"
	}
	return registry
}

// scanReadme drafts the mcpServers entries of the README, or, when it has none, of the
// repository's documents it links to. It reports whether there is a README.
func (d *drafter) scanReadme(ctx context.Context, ref linkRef) bool {
	for _, name := range []string{"README.md", "readme.md", "Readme.md"} {
		p := path.Join(ref.dir, name)
		raw, err := d.x.repoFile(ctx, ref, p)
		if err != nil {
			d.fail(err)
			return false
		}
		if raw == nil {
			continue
		}
		if d.scanDoc(ctx, p, raw) > 0 {
			return true
		}
		for _, link := range docLinks(ref, p, string(raw)) {
			raw, err := d.x.repoFile(ctx, ref, link)
			if err != nil {
				d.fail(err)
				return true
			}
			if raw != nil {
				d.scanDoc(ctx, link, raw)
			}
		}
		return true
	}
	return false
}

// scanDoc drafts the mcpServers entries of a document, and says how many it has.
func (d *drafter) scanDoc(ctx context.Context, doc string, raw []byte) int {
	entries := docEntries(string(raw))
	for _, e := range entries {
		d.draftEntry(ctx, e, doc)
	}
	return len(entries)
}

var mdLink = regexp.MustCompile(`\]\(\s*<?([^)\s>]+)>?(?:\s+"[^"]*")?\s*\)`)

// docLinks are the repository's Markdown documents doc links to, relatively or by their
// GitHub link, up to linkMaxLinked.
func docLinks(ref linkRef, doc, md string) []string {
	var out []string
	for _, m := range mdLink.FindAllStringSubmatch(md, -1) {
		target := m[1]
		if i := strings.IndexAny(target, "#?"); i >= 0 {
			target = target[:i]
		}
		if t, err := url.PathUnescape(target); err == nil {
			target = t
		}
		var p string
		switch {
		case strings.Contains(target, "://"):
			r, err := parseLinkURL(target)
			if err != nil || !r.gitHub || r.file == "" || !strings.EqualFold(r.owner, ref.owner) || !strings.EqualFold(r.repo, ref.repo) {
				continue
			}
			p = r.file
		case strings.HasPrefix(target, "/"):
			p = path.Clean(strings.TrimPrefix(target, "/"))
		default:
			p = path.Join(path.Dir(doc), target)
		}
		if !isMarkdown(p) || p == doc || strings.HasPrefix(p, "..") || !repoPath.MatchString(p) || slices.Contains(out, p) {
			continue
		}
		if out = append(out, p); len(out) == linkMaxLinked {
			break
		}
	}
	return out
}

// docEntry is an mcpServers entry of a document, under its heading.
type docEntry struct {
	name, label string
	entry       map[string]json.RawMessage
}

// docEntries reads the entries of a Markdown document's code blocks: {"mcpServers": {…}},
// VS Code's {"servers": {…}} or {"mcp": {"servers": {…}}}, named entries alone, or one entry.
// Blocks may have // comments and trailing commas, or leave the outer braces out.
func docEntries(md string) []docEntry {
	var out []docEntry
	for _, b := range codeBlocks(md) {
		doc, ok := looseJSON(b.text)
		if !ok {
			continue
		}
		if isEntry(doc) {
			out = append(out, docEntry{label: b.label, entry: doc})
			continue
		}
		servers := doc
		for _, key := range []string{"mcpServers", "servers", "mcp"} {
			var inner map[string]json.RawMessage
			if doc[key] == nil || json.Unmarshal(doc[key], &inner) != nil {
				continue
			}
			servers = inner
			if key == "mcp" {
				_ = json.Unmarshal(inner["servers"], &servers)
			}
			break
		}
		for _, name := range slices.Sorted(maps.Keys(servers)) {
			var e map[string]json.RawMessage
			if json.Unmarshal(servers[name], &e) != nil || !isEntry(e) || len(out) >= linkMaxBlocks {
				continue
			}
			out = append(out, docEntry{name: name, label: b.label, entry: e})
		}
	}
	return out
}

func isEntry(e map[string]json.RawMessage) bool {
	return e["command"] != nil || e["url"] != nil || e["serverUrl"] != nil
}

// codeBlock is a fenced code block that may hold JSON, with the heading or bold line above it.
type codeBlock struct{ label, text string }

var summaryTag = regexp.MustCompile(`</?summary>`)

// codeBlocks are a Markdown document's fenced code blocks of JSON or of no language.
func codeBlocks(md string) []codeBlock {
	var out []codeBlock
	var cur []string
	fence, label := "", ""
	keep := false
	for line := range strings.SplitSeq(md, "\n") {
		t := strings.TrimSpace(line)
		if fence == "" {
			switch {
			case strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~"):
				fence = t[:3]
				lang := strings.ToLower(strings.TrimSpace(strings.TrimLeft(t, t[:1])))
				lang, _, _ = strings.Cut(lang, " ")
				keep = lang == "" || strings.HasPrefix(lang, "json") || lang == "js" || lang == "javascript"
				cur = nil
			case strings.HasPrefix(t, "#"):
				label = strings.TrimSpace(strings.TrimLeft(t, "#"))
			case strings.HasPrefix(t, "<summary>"):
				label = summaryTag.ReplaceAllString(t, "")
			case len(t) > 4 && (strings.HasPrefix(t, "**") && strings.HasSuffix(t, "**") || strings.HasPrefix(t, "__") && strings.HasSuffix(t, "__")):
				label = t
			}
			continue
		}
		if strings.HasPrefix(t, fence) && strings.Trim(t, fence[:1]) == "" {
			if keep && len(out) < linkMaxBlocks {
				out = append(out, codeBlock{label: clip(strings.TrimRight(strings.Trim(label, "*_` "), ":"), 100), text: strings.Join(cur, "\n")})
			}
			fence = ""
			continue
		}
		cur = append(cur, line)
	}
	return out
}

var (
	jsonLineComment = regexp.MustCompile(`(?m)^\s*//.*$`)
	trailingComma   = regexp.MustCompile(`,(\s*[}\]])`)
)

// looseJSON reads a code block as a JSON object, forgiving what docs often show: // comment
// lines, trailing commas, and a fragment without its outer braces.
func looseJSON(s string) (map[string]json.RawMessage, bool) {
	s = strings.TrimSpace(s)
	if !strings.Contains(s, "{") || len(s) > 64<<10 {
		return nil, false
	}
	s = jsonLineComment.ReplaceAllString(s, "")
	s = strings.TrimSpace(trailingComma.ReplaceAllString(s, "$1"))
	if strings.HasPrefix(s, `"`) {
		s = "{" + strings.TrimSuffix(s, ",") + "}"
	}
	var out map[string]json.RawMessage
	if json.Unmarshal([]byte(s), &out) != nil {
		return nil, false
	}
	return out, true
}

var (
	inputVariable = regexp.MustCompile(`\$\{input:([A-Za-z_][A-Za-z0-9_.-]*)\}`)
	notVarChar    = regexp.MustCompile(`[^A-Za-z0-9_]+`)
)

// varName is a field name made of s: upper case, other characters as _.
func varName(s string) string {
	v := strings.Trim(notVarChar.ReplaceAllString(strings.ToUpper(s), "_"), "_")
	if v == "" || (v[0] >= '0' && v[0] <= '9') {
		v = "VALUE_" + v
	}
	return v
}

// inputsAsFields turns VS Code's ${input:name} into ${NAME}.
func inputsAsFields(s string) string {
	return inputVariable.ReplaceAllStringFunc(s, func(m string) string {
		return "${" + varName(inputVariable.FindStringSubmatch(m)[1]) + "}"
	})
}

// asField makes a value of a docs' example a field the user fills in: a value with ${VAR}
// keeps them, and a literal one, such as "tok-...", which is an example, becomes ${NAME}.
func asField(name, value string) (string, bool) {
	value = inputsAsFields(value)
	if claudeVariable.MatchString(value) {
		return value, false
	}
	return "${" + varName(name) + "}", true
}

// draftEntry drafts one mcpServers entry of a document: a remote it reaches, or npx or uvx
// with its package pinned, or a container image. Other commands are skipped, saying why; a package lookup keeps only
// the entries that run its package.
func (d *drafter) draftEntry(ctx context.Context, de docEntry, from string) {
	var command, rawURL, serverURL, typ string
	var args []string
	var env, headers map[string]string
	e := de.entry
	_ = json.Unmarshal(e["command"], &command)
	_ = json.Unmarshal(e["url"], &rawURL)
	_ = json.Unmarshal(e["serverUrl"], &serverURL)
	_ = json.Unmarshal(e["type"], &typ)
	_ = json.Unmarshal(e["args"], &args)
	_ = json.Unmarshal(e["env"], &env)
	_ = json.Unmarshal(e["headers"], &headers)
	rawURL = cmp.Or(rawURL, serverURL)
	title := strings.TrimSpace(command + " " + strings.Join(args, " "))
	skip := func(why string) {
		d.skip(LinkSkipped{Title: cmp.Or(rawURL, title), Label: de.label, From: from, Why: why})
	}
	out := map[string]any{}
	var notes []string
	switch {
	case rawURL != "" && command == "":
		if d.only != nil {
			return
		}
		if httpsURL(rawURL) == "" {
			skip("its URL isn't https: Studio reaches remote servers over https")
			return
		}
		out["type"] = "http"
		if typ == "sse" {
			out["type"] = "sse"
		}
		out["url"] = rawURL
		if len(headers) > 0 {
			fields, literal := asFields(headers)
			out["headers"] = fields
			if len(literal) > 0 {
				notes = append(notes, "The example's "+strings.Join(literal, ", ")+" become fields you fill in")
			}
		}
	case command != "":
		base := strings.ToLower(path.Base(strings.ReplaceAll(command, `\`, "/")))
		base = strings.TrimSuffix(strings.TrimSuffix(base, ".cmd"), ".exe")
		var err error
		switch base {
		case "npx":
			args, notes, err = d.pinNpx(ctx, args)
		case "uvx":
			args, notes, err = d.pinUvx(ctx, args)
		case "docker", "podman":
			if d.only != nil {
				return
			}
			// The digest is pinned as the setup form reads the draft.
			args, env, err = splitDockerEnv(args, env)
		default:
			if d.only != nil {
				return
			}
			// node, python, uv run…: a program of the repository's checkout.
			d.skip(LinkSkipped{Title: cmp.Or(rawURL, title), Label: de.label, From: from, FromSource: true,
				Why: "it runs " + base + ": Studio installs npm and PyPI packages, run with npx or uvx, and container images", JSON: sourceEntry(de)})
			return
		}
		switch {
		case errors.Is(err, errOtherPackage):
			return
		case err != nil:
			if errors.Is(err, ErrIndex) {
				d.fail(err)
			}
			skip(reason(err))
			return
		}
		for i, a := range args {
			args[i] = inputsAsFields(a)
		}
		out["command"] = base
		out["args"] = args
		if len(env) > 0 {
			fields, literal := asFields(env)
			out["env"] = fields
			if len(literal) > 0 {
				notes = append(notes, "The example's values of "+strings.Join(literal, ", ")+" become fields you fill in")
			}
		}
	default:
		return
	}
	d.entry(cmp.Or(de.name, "server"), de.label, from, out, notes)
}

// sourceEntry is a document's entry as Custom JSON, named as the document names it, with its
// example values of env and headers as fields, for the user to change into one Studio runs.
func sourceEntry(de docEntry) string {
	entry := map[string]any{}
	for k, v := range de.entry {
		entry[k] = v
	}
	for _, k := range []string{"env", "headers"} {
		var values map[string]string
		if json.Unmarshal(de.entry[k], &values) == nil && len(values) > 0 {
			entry[k], _ = asFields(values)
		}
	}
	b, err := json.MarshalIndent(map[string]any{"mcpServers": map[string]any{cmp.Or(de.name, "server"): entry}}, "", "  ")
	if err != nil {
		return ""
	}
	return string(b)
}

// asFields makes each of an example's values a field (asField), and names the literal ones.
func asFields(values map[string]string) (map[string]string, []string) {
	fields := map[string]string{}
	var literal []string
	for _, k := range slices.Sorted(maps.Keys(values)) {
		f, lit := asField(k, values[k])
		fields[k] = f
		if lit {
			literal = append(literal, k)
		}
	}
	return fields, literal
}

// errOtherPackage is an entry a package lookup leaves out: one that runs another package.
var errOtherPackage = errors.New("another package")

// pinNpx pins the package of `npx [-y] [-p] pkg args…` to an exact version.
func (d *drafter) pinNpx(ctx context.Context, args []string) ([]string, []string, error) {
	out := slices.Clone(args)
	i := 0
	for i < len(out) && (out[i] == "-y" || out[i] == "--yes") {
		i++
	}
	prefix := ""
	if i < len(out) && (out[i] == "-p" || out[i] == "--package") {
		i++
	} else if i < len(out) && strings.HasPrefix(out[i], "--package=") {
		prefix = "--package="
	}
	if i >= len(out) || (prefix == "" && strings.HasPrefix(out[i], "-")) {
		return nil, nil, errors.New("Studio can't tell which package its npx runs")
	}
	spec := strings.TrimPrefix(out[i], prefix)
	pkg, version := spec, ""
	if at := strings.LastIndex(spec, "@"); at > 0 {
		pkg, version = spec[:at], spec[at+1:]
	}
	switch {
	case d.only != nil && (d.only.Registry != agentproto.RegistryNPM || d.only.Package != pkg):
		return nil, nil, errOtherPackage
	case pkg == "mcp-remote":
		return nil, nil, errors.New("it runs mcp-remote, a proxy to a remote server: add that server's URL as a remote instead")
	case !agentproto.ValidPackage(agentproto.RegistryNPM, pkg):
		return nil, nil, fmt.Errorf("%q isn't an npm package's name", pkg)
	}
	pinned, notes, err := d.pin(ctx, agentproto.RegistryNPM, pkg, version)
	if err != nil {
		return nil, nil, err
	}
	out[i] = prefix + pkg + "@" + pinned
	return out, notes, nil
}

// pinUvx pins the package of `uvx [--from pkg] pkg args…` to an exact version.
func (d *drafter) pinUvx(ctx context.Context, args []string) ([]string, []string, error) {
	out := slices.Clone(args)
	i, prefix := 0, ""
	switch {
	case len(out) > 1 && out[0] == "--from":
		i = 1
	case len(out) > 0 && strings.HasPrefix(out[0], "--from="):
		prefix = "--from="
	}
	if i >= len(out) || (prefix == "" && strings.HasPrefix(out[i], "-")) {
		return nil, nil, errors.New("Studio can't tell which package its uvx runs: it takes uvx pkg or uvx --from pkg program")
	}
	spec := strings.TrimPrefix(out[i], prefix)
	pkg, version := spec, ""
	if n, v, ok := strings.Cut(spec, "=="); ok {
		pkg, version = n, v
	} else if at := strings.LastIndex(spec, "@"); at > 0 {
		pkg, version = spec[:at], spec[at+1:]
	}
	if !agentproto.ValidPackage(agentproto.RegistryPyPI, pkg) {
		return nil, nil, fmt.Errorf("%q isn't a PyPI project's name: Studio installs published projects, without extras", pkg)
	}
	if d.only != nil && (d.only.Registry != agentproto.RegistryPyPI || normalName(agentproto.RegistryPyPI, d.only.Package) != normalName(agentproto.RegistryPyPI, pkg)) {
		return nil, nil, errOtherPackage
	}
	pinned, notes, err := d.pin(ctx, agentproto.RegistryPyPI, pkg, version)
	if err != nil {
		return nil, nil, err
	}
	out[i] = prefix + pkg + "==" + pinned
	return out, notes, nil
}

// pin is version when it is exact, else the release the lookup found, else the registry's
// latest: Studio installs one exact release.
func (d *drafter) pin(ctx context.Context, registry, pkg, version string) (string, []string, error) {
	if agentproto.ExactVersion(registry, version) {
		return version, nil, nil
	}
	key := pinKey(registry, pkg)
	if d.pinned[key] == "" {
		r, err := d.x.Release(ctx, registry, pkg, "")
		if err != nil {
			return "", nil, err
		}
		d.pinned[key] = r.Version
	}
	was := "names no version"
	if version != "" {
		was = "runs " + version
	}
	return d.pinned[key], []string{fmt.Sprintf("Pinned %s to %s: the example %s", pkg, d.pinned[key], was)}, nil
}

// normalName is a package's name as its registry compares them.
func normalName(registry, name string) string {
	if registry == agentproto.RegistryPyPI {
		return pypiSeparator.ReplaceAllString(strings.ToLower(name), "-")
	}
	return name
}

var pypiSeparator = regexp.MustCompile(`[-_.]+`)

func isMarkdown(p string) bool {
	low := strings.ToLower(p)
	return strings.HasSuffix(low, ".md") || strings.HasSuffix(low, ".markdown")
}

// readPackageJSON reads a package.json's name and description, unless it is private.
func readPackageJSON(raw []byte) (name, description string) {
	var p struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Private     bool   `json:"private"`
	}
	if json.Unmarshal(raw, &p) != nil || p.Private || !agentproto.ValidPackage(agentproto.RegistryNPM, p.Name) {
		return "", ""
	}
	return p.Name, clip(p.Description, 500)
}

// readPyproject reads a pyproject.toml's project name, description and console scripts, of
// [project] or Poetry's [tool.poetry]. It reads only the key = "string" lines of those tables,
// all Studio needs of TOML.
func readPyproject(s string) (name, description string, scripts []string) {
	table := ""
	for line := range strings.SplitSeq(s, "\n") {
		l := strings.TrimSpace(line)
		if strings.HasPrefix(l, "[") {
			table = strings.TrimSpace(strings.Trim(l, "[]"))
			continue
		}
		k, v, ok := strings.Cut(l, "=")
		if !ok || strings.HasPrefix(l, "#") {
			continue
		}
		k = strings.Trim(strings.TrimSpace(k), `"'`)
		switch table {
		case "project", "tool.poetry":
			switch k {
			case "name":
				name = cmp.Or(name, tomlString(v))
			case "description":
				description = cmp.Or(description, tomlString(v))
			}
		case "project.scripts", "tool.poetry.scripts":
			if programName.MatchString(k) && len(scripts) < 16 {
				scripts = append(scripts, k)
			}
		}
	}
	if !agentproto.ValidPackage(agentproto.RegistryPyPI, name) {
		return "", "", nil
	}
	return name, clip(description, 500), scripts
}

// tomlString reads a basic or literal TOML string at the start of v.
func tomlString(v string) string {
	v = strings.TrimSpace(v)
	if len(v) < 2 || (v[0] != '"' && v[0] != '\'') {
		return ""
	}
	end := strings.IndexByte(v[1:], v[0])
	if end < 0 {
		return ""
	}
	return v[1 : end+1]
}
