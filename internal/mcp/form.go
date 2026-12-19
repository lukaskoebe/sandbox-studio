package mcp

import (
	"context"
	"errors"
)

// What the Add server form shows of a source, the same for the user (parseMCPServer) and for
// an agent (`studio mcp inspect`, docs/mcp.md#letting-an-agent-set-it-up).

// ErrNoRegistry is a Studio that doesn't search the MCP Registry, or look packages up.
var ErrNoRegistry = errors.New("this Studio doesn't search the MCP Registry")

// ErrNoIndex is a Studio that doesn't look links and packages up.
var ErrNoIndex = errors.New("this Studio doesn't look packages up")

// SetupSource is what a setup starts from: custom JSON, one of Studio's templates, or an entry of
// the MCP Registry. Exactly one of them.
type SetupSource struct {
	JSON     string           `json:"json,omitempty" doc:"Custom JSON: a server.json, a Claude-style mcpServers entry, or a link"`
	Template string           `json:"template,omitempty" doc:"One of Studio's templates, by its ID"`
	Registry *RegistryVersion `json:"registry,omitempty" doc:"An entry of the MCP Registry"`
}

// RegistryVersion names a version of a server in the MCP Registry.
type RegistryVersion struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty" doc:"Empty is the latest"`
}

// ReadSource reads what a setup starts from, and says which it was: custom, template or
// registry. Its PyPI packages' releases are looked up, for the Python each runs on. A source
// Studio can't read is ErrInvalid; the registry failing ErrRegistry, and a Studio without one
// ErrNoRegistry.
func (s *Service) ReadSource(ctx context.Context, in SetupSource) (Parsed, string, error) {
	p, source, err := s.readSource(ctx, in)
	if err != nil {
		return p, source, err
	}
	s.CheckReleases(ctx, &p)
	return p, source, nil
}

func (s *Service) readSource(ctx context.Context, in SetupSource) (Parsed, string, error) {
	n := 0
	for _, given := range []bool{in.JSON != "", in.Template != "", in.Registry != nil} {
		if given {
			n++
		}
	}
	if n != 1 {
		return Parsed{}, "", invalid("give one of json, template and registry")
	}
	switch {
	case in.Template != "":
		t, ok := s.Template(in.Template)
		if !ok {
			return Parsed{}, "", invalid("Studio has no template %s", in.Template)
		}
		p, err := ParseTemplate(t)
		return p, "template", err
	case in.Registry != nil:
		if s.Registry == nil {
			return Parsed{}, "", ErrNoRegistry
		}
		_, raw, err := s.Registry.Get(ctx, in.Registry.Name, in.Registry.Version)
		if err != nil {
			return Parsed{}, "", err
		}
		p, err := ParseRegistry(raw)
		return p, "registry", err
	}
	p, err := ParseCustom([]byte(in.JSON))
	return p, "custom", err
}

// MCPParsed is custom JSON as Studio reads it, for the setup form.
type MCPParsed struct {
	Slug        string       `json:"slug" doc:"The name Studio suggests"`
	Title       string       `json:"title"`
	Description string       `json:"description,omitempty"`
	Remotes     []MCPRemote  `json:"remotes"`
	Packages    []MCPPackage `json:"packages" doc:"Packages Studio can install and run in a broker VM of the server's own"`
}

// MCPPackage is a package of a server.json, or the one a Claude-style stdio entry names.
type MCPPackage struct {
	Registry string       `json:"registry" doc:"npm, pypi, oci for a container image, or another registry Studio doesn't install from"`
	Package  string       `json:"package" doc:"The package's name; a container image's full one, such as ghcr.io/acme/mcp"`
	Version  string       `json:"version" doc:"The exact version Studio installs; a container image's tag, empty for one named by its digest"`
	Fields   []SetupField `json:"fields" doc:"Secret fields can be in placeholder mode: see createMCPServer's placeholders"`
	Given    []string     `json:"given" doc:"Fields whose value the JSON held, such as a Claude-style entry's literal env value of a secret's name (MAIL_PASSWORD) or shape: they need no value in createMCPServer"`
	Command  *Command     `json:"command,omitempty" doc:"What Studio will install and run, fields as {name}; absent for a package it can't use"`
	// Image is absent for another package, and for an image whose registry didn't answer.
	Image    *MCPImageInfo `json:"image,omitempty" doc:"The container image the tag means now, which Studio pins"`
	Unusable string        `json:"unusable,omitempty" doc:"Why Studio can't use the package, such as one that serves HTTP itself"`
}

// MCPRemote is one way to reach a server, of a server.json's remotes.
type MCPRemote struct {
	Transport string       `json:"transport" enum:"streamable-http,sse"`
	URL       string       `json:"url" doc:"The URL, {field} parts filled in from fields"`
	Fields    []SetupField `json:"fields"`
	Given     []string     `json:"given" doc:"Fields whose value the JSON held, such as a Claude-style entry's literal Authorization header: they need no value in createMCPServer"`
}

// FormView is what the setup form shows of a parsed source: its remotes and packages, each
// with its fields, and a package's exact commands.
func FormView(p Parsed) MCPParsed {
	out := MCPParsed{Slug: p.Slug, Title: p.Title, Description: p.Server.Description, Remotes: []MCPRemote{}, Packages: []MCPPackage{}}
	given := func(fields []SetupField) []string {
		list := []string{}
		for _, f := range fields {
			if _, ok := p.Values[f.Name]; ok {
				list = append(list, f.Name)
			}
		}
		return list
	}
	for _, r := range p.Server.Remotes {
		mr := MCPRemote{Transport: r.Type, URL: r.URL, Fields: r.Fields()}
		if mr.Fields == nil {
			mr.Fields = []SetupField{}
		}
		mr.Given = given(mr.Fields)
		out.Remotes = append(out.Remotes, mr)
	}
	for i, pkg := range p.Server.Packages {
		mp := MCPPackage{Registry: pkg.RegistryType, Fields: pkg.Fields()}
		mp.Package, mp.Version = pkg.named()
		if i < len(p.Unusable) && p.Unusable[i] != "" {
			mp.Unusable = p.Unusable[i]
		} else {
			c := ParsedCommand(p, i)
			mp.Command = &c
			if i < len(p.Images) && p.Images[i] != nil {
				img := p.Images[i]
				mp.Image = &MCPImageInfo{Digest: img.Digest, Size: img.Size, Created: img.Created}
				if run, err := startImage(pkg, p.install(i)); err == nil && run != nil {
					mp.Image.Keeps = run.Volumes
				}
			}
		}
		if mp.Fields == nil {
			mp.Fields = []SetupField{}
		}
		mp.Given = given(mp.Fields)
		out.Packages = append(out.Packages, mp)
	}
	return out
}
