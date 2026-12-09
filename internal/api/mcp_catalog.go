package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/mcp"
)

// MCPSourceIn is what a setup starts from: custom JSON, one of Studio's templates, or an entry
// of the MCP Registry. Exactly one of them.
type MCPSourceIn struct {
	JSON     string          `json:"json,omitempty" maxLength:"65536" doc:"Custom JSON: a server.json with remotes or packages, or a Claude-style mcpServers entry: of type http or sse with url and headers, or a command, npx or uvx with an exact version, with args and env"`
	Template string          `json:"template,omitempty" maxLength:"64" doc:"The ID of one of Studio's templates, of listMCPTemplates"`
	Registry *MCPRegistryRef `json:"registry,omitempty" doc:"An entry of the MCP Registry, of searchMCPRegistry. Studio keeps its server.json"`
}

// MCPRegistryRef names a version of a server in the MCP Registry.
type MCPRegistryRef struct {
	Name    string `json:"name" maxLength:"200" doc:"Its name in the registry, such as io.github.owner/server"`
	Version string `json:"version,omitempty" maxLength:"100" doc:"Empty is the latest"`
}

// MCPTemplate is one of Studio's templates, as the Add server dialog shows it.
type MCPTemplate struct {
	mcp.Template
}

// MCPRegistryServer is a server of the MCP Registry, as the Add server dialog shows it.
type MCPRegistryServer struct {
	mcp.RegistryServer
	Template string `json:"template,omitempty" doc:"One of Studio's templates for the same server, which says what key it takes"`
}

// MCPRegistryPage is what a search of the MCP Registry finds, best first.
type MCPRegistryPage struct {
	Servers    []MCPRegistryServer `json:"servers"`
	More       bool                `json:"more,omitempty" doc:"The registry has more servers whose name holds the search than Studio ranked: search more precisely"`
	Domain     string              `json:"domain,omitempty" doc:"The search was a link to a website: the servers found are named after its domain or one above it, reversed (com.example/…)"`
	Publishers []string            `json:"publishers,omitempty" doc:"The domains the servers a link found are named after, which the registry checked their publishers own"`
}

// mcpSource reads what a setup starts from, and says which it was: custom, template or
// registry. Its PyPI packages' releases are looked up, for the Python each runs on.
func (s *Server) mcpSource(ctx context.Context, svc *mcp.Service, in MCPSourceIn) (mcp.Parsed, string, error) {
	p, source, err := s.readMCPSource(ctx, svc, in)
	if err != nil {
		return p, source, err
	}
	svc.CheckReleases(ctx, &p)
	return p, source, nil
}

func (s *Server) readMCPSource(ctx context.Context, svc *mcp.Service, in MCPSourceIn) (mcp.Parsed, string, error) {
	n := 0
	for _, given := range []bool{in.JSON != "", in.Template != "", in.Registry != nil} {
		if given {
			n++
		}
	}
	if n != 1 {
		return mcp.Parsed{}, "", huma.Error422UnprocessableEntity("give one of json, template and registry")
	}
	switch {
	case in.Template != "":
		t, ok := svc.Template(in.Template)
		if !ok {
			return mcp.Parsed{}, "", huma.Error422UnprocessableEntity("Studio has no template " + in.Template)
		}
		p, err := mcp.ParseTemplate(t)
		return p, "template", mcpError(err)
	case in.Registry != nil:
		if svc.Registry == nil {
			return mcp.Parsed{}, "", huma.Error501NotImplemented("this Studio doesn't search the MCP Registry")
		}
		_, raw, err := svc.Registry.Get(ctx, in.Registry.Name, in.Registry.Version)
		if err != nil {
			return mcp.Parsed{}, "", registryError(err)
		}
		p, err := mcp.ParseRegistry(raw)
		if err != nil {
			return mcp.Parsed{}, "", registryError(err)
		}
		return p, "registry", nil
	}
	p, err := mcp.ParseCustom([]byte(in.JSON))
	return p, "custom", mcpError(err)
}

// registryError maps the registry failing to 502, on top of mcpError.
func registryError(err error) error {
	if errors.Is(err, mcp.ErrRegistry) {
		return huma.Error502BadGateway(err.Error())
	}
	return mcpError(err)
}

// registerMCPCatalog adds what a setup can start from besides custom JSON: Studio's templates
// and a search of the MCP Registry (docs/mcp.md#templates-and-the-registry).
func (s *Server) registerMCPCatalog(api huma.API) {
	tags := []string{"mcp"}
	huma.Register(api, huma.Operation{
		OperationID: "listMCPTemplates", Method: http.MethodGet, Path: "/api/mcp/templates", Tags: tags,
		Description: "Remote MCP servers Studio knows how to set up: each takes a plain API key or token in a header, as its provider's docs say. " +
			"Give a template's ID to parseMCPServer and createMCPServer.",
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body []MCPTemplate }, error) {
		svc, err := s.mcpService()
		if err != nil {
			return nil, err
		}
		out := []MCPTemplate{}
		for _, t := range svc.Templates() {
			out = append(out, MCPTemplate{t})
		}
		return &struct{ Body []MCPTemplate }{out}, nil
	})

	type searchIn struct {
		Search string `query:"search" minLength:"3" maxLength:"500" required:"true" doc:"Part of a server's name in the registry, or a link to the website of the company that publishes it"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "searchMCPRegistry", Method: http.MethodGet, Path: "/api/mcp/registry", Tags: tags,
		Description: "Searches the official MCP Registry by name, from Studio's side; answers are kept for a few minutes. " +
			"The best matches come first: the publisher's own servers (com.word/… or io.github.word/…), then those whose own name holds the search, then the rest; at most 100. " +
			"A link to a website finds the servers its owner published, which the registry names after the domain reversed. " +
			"Studio sets up entries with a remote it reaches; one with packages only runs in a VM of its own, which comes with local servers. " +
			"502 when the registry fails.",
	}, func(ctx context.Context, in *searchIn) (*struct{ Body MCPRegistryPage }, error) {
		svc, err := s.mcpService()
		if err != nil {
			return nil, err
		}
		if svc.Registry == nil {
			return nil, huma.Error501NotImplemented("this Studio doesn't search the MCP Registry")
		}
		page, err := svc.Registry.Search(ctx, in.Search)
		if err != nil {
			return nil, registryError(err)
		}
		byName := map[string]string{}
		for _, t := range svc.Templates() {
			var sj mcp.ServerJSON
			if json.Unmarshal(t.Server, &sj) == nil && sj.Name != "" {
				byName[sj.Name] = t.ID
			}
		}
		out := MCPRegistryPage{Servers: []MCPRegistryServer{}, More: page.More, Domain: page.Domain, Publishers: page.Publishers}
		for _, e := range page.Servers {
			out.Servers = append(out.Servers, MCPRegistryServer{RegistryServer: e, Template: byName[e.Name]})
		}
		return &struct{ Body MCPRegistryPage }{out}, nil
	})

	type lookupIn struct {
		Link string `query:"link" minLength:"1" maxLength:"500" required:"true" doc:"A GitHub repository's link (or owner/repo), an npm package's link or name (npm:name, name@1.2.3), or a PyPI project's (pypi:name, name==1.2.3)"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "lookupMCPLink", Method: http.MethodGet, Path: "/api/mcp/lookup", Tags: tags,
		Description: "Reads what a link or a package name points at, from Studio's side, for a server no registry lists: a repository's server.json, " +
			"the npm or PyPI package it publishes, and the mcpServers entries of its README (or of the documents it links to). " +
			"Each becomes a draft of Custom JSON, every package pinned to an exact version, for parseMCPServer; what Studio can't set up comes back as skipped, with why. " +
			"Studio runs nothing it reads. 422 when the link isn't one Studio reads or points at nothing; 502 when GitHub, npm or PyPI fails.",
	}, func(ctx context.Context, in *lookupIn) (*struct{ Body mcp.LinkLookup }, error) {
		svc, err := s.mcpService()
		if err != nil {
			return nil, err
		}
		if svc.Index == nil {
			return nil, huma.Error501NotImplemented("this Studio doesn't look packages up")
		}
		l, err := svc.Index.Lookup(ctx, in.Link)
		if err != nil {
			return nil, indexError(err)
		}
		return &struct{ Body mcp.LinkLookup }{l}, nil
	})

	type packagesIn struct {
		Search string `query:"search" minLength:"3" maxLength:"100" required:"true" doc:"Words of a package's name or description"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "searchMCPPackages", Method: http.MethodGet, Path: "/api/mcp/packages", Tags: tags,
		Description: "Searches npm for packages with the keyword mcp, from Studio's side, for servers the MCP Registry doesn't list; answers are kept for a few minutes. " +
			"Give one to lookupMCPLink as npm:name. 502 when npm fails.",
	}, func(ctx context.Context, in *packagesIn) (*struct{ Body []mcp.PackageHit }, error) {
		svc, err := s.mcpService()
		if err != nil {
			return nil, err
		}
		if svc.Index == nil {
			return nil, huma.Error501NotImplemented("this Studio doesn't search npm")
		}
		hits, err := svc.Index.SearchPackages(ctx, in.Search)
		if err != nil {
			return nil, indexError(err)
		}
		return &struct{ Body []mcp.PackageHit }{hits}, nil
	})
}

// indexError maps GitHub, npm or PyPI failing to 502, on top of mcpError.
func indexError(err error) error {
	if errors.Is(err, mcp.ErrIndex) {
		return huma.Error502BadGateway(err.Error())
	}
	return mcpError(err)
}
