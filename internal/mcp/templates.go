package mcp

import (
	_ "embed"
	"encoding/json"
	"slices"
)

// Template is a remote MCP server Studio knows how to set up: one that takes a plain API key or
// token in a header, as its provider's docs say (each was checked on 2026-12-05), or one the
// user signs in to with OAuth (SignIn), whose authorization server lets Studio register itself
// (dynamic client registration) and takes a loopback redirect. Vercel's takes only reviewed
// clients or a hosted client ID metadata document, which Studio doesn't have (decision D11).
type Template struct {
	ID          string   `json:"id"`
	Title       string   `json:"title"`
	Aliases     []string `json:"aliases,omitempty" doc:"Other names an agent may ask for it by"`
	Description string   `json:"description"`
	Docs        string   `json:"docs" doc:"The provider's page on its MCP server"`
	Key         string   `json:"key" doc:"What the provider calls the key"`
	KeyHelp     string   `json:"keyHelp" doc:"Where the user makes the key"`
	KeyURL      string   `json:"keyUrl,omitempty" doc:"The provider's page for making the key"`
	Note        string   `json:"note,omitempty" doc:"What else to know, such as a plan it needs"`
	SignIn      bool     `json:"signIn,omitempty" doc:"The server takes no key: the user signs in to its provider with OAuth on its page in Studio"`
	// Server is the server.json the setup starts from.
	Server json.RawMessage `json:"-"`
	// Views are the views of its tools' calls Studio ships, by tool (views.go).
	Views map[string]json.RawMessage `json:"-"`
	URL   string                     `json:"url" doc:"Where Studio reaches it"`
}

//go:embed templates.json
var templatesJSON []byte

// builtinTemplates are the templates Studio ships.
var builtinTemplates = func() []Template {
	var raw []struct {
		Template
		Server json.RawMessage            `json:"server"`
		Views  map[string]json.RawMessage `json:"views"`
	}
	if err := json.Unmarshal(templatesJSON, &raw); err != nil {
		panic("mcp: templates.json: " + err.Error())
	}
	out := make([]Template, len(raw))
	for i, r := range raw {
		r.Template.Server, r.Template.Views = r.Server, r.Views
		out[i] = NewTemplate(r.Template)
	}
	return out
}()

// Templates are the templates Studio offers: its own, and the Service's extra ones.
func (s *Service) Templates() []Template {
	return slices.Concat(builtinTemplates, s.ExtraTemplates)
}

// Template returns the template with an ID.
func (s *Service) Template(id string) (Template, bool) {
	for _, t := range s.Templates() {
		if t.ID == id {
			return t, true
		}
	}
	return Template{}, false
}

// ParseTemplate reads a template as custom JSON is read, with its ID as the name Studio
// suggests.
func ParseTemplate(t Template) (Parsed, error) {
	p, err := ParseCustom(t.Server)
	if err != nil {
		return Parsed{}, err
	}
	p.Slug, p.Title = t.ID, t.Title
	return p, nil
}

// NewTemplate fills in a template's URL from its server.json, for the built-in templates and
// the e2e build's own.
func NewTemplate(t Template) Template {
	var sj ServerJSON
	if err := json.Unmarshal(t.Server, &sj); err == nil && len(sj.Remotes) > 0 {
		t.URL = sj.Remotes[0].URL
	}
	return t
}
