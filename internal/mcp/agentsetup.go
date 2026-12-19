package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/untrusted"
)

// An agent helps set up an MCP server (docs/mcp.md#letting-an-agent-set-it-up): it searches
// what the user's Add server dialog searches (`studio mcp search`), reads a result as the form
// would show it (`studio mcp inspect`), and proposes a setup (`studio mcp propose`), which is an
// mcp.connect card with the Add form prefilled. The agent never handles a secret and never
// creates a server: secret fields stay empty for the user, and Add on the card is the user's
// own create.

// Rate limits of an agent's search and inspect, per computer: each reaches the MCP Registry,
// npm, PyPI or GitHub through Studio.
const (
	lookupsPerMinute = 10
	lookupsPerHour   = 60
)

// Bounds of a proposal.
const (
	maxProposalNote     = 500
	maxProposalValue    = 1000
	maxProposalPolicies = 50
	maxSearchResults    = 15
	maxPackageResults   = 5
)

// lookupState is each computer's searches, inspects and proposals of the last hour.
type lookupState struct {
	mu sync.Mutex
	at map[string][]time.Time
}

// lookupAllowed counts one search, inspect or proposal of sb's, or says when it may try again.
func (s *Service) lookupAllowed(sb store.Sandbox) error {
	now := s.now()
	s.lookups.mu.Lock()
	defer s.lookups.mu.Unlock()
	if s.lookups.at == nil {
		s.lookups.at = map[string][]time.Time{}
	}
	list := slices.DeleteFunc(s.lookups.at[sb.ID], func(t time.Time) bool { return now.Sub(t) >= time.Hour })
	inMinute := 0
	for _, t := range list {
		if now.Sub(t) < time.Minute {
			inMinute++
		}
	}
	wait := time.Duration(0)
	switch {
	case len(list) >= lookupsPerHour:
		wait = time.Hour - now.Sub(list[len(list)-lookupsPerHour])
	case inMinute >= lookupsPerMinute:
		wait = time.Minute - now.Sub(list[len(list)-lookupsPerMinute])
	}
	if wait > 0 {
		s.lookups.at[sb.ID] = list
		return integrations.ToolError("limited: at most %d searches, inspects and proposals a minute and %d an hour; try again in %d seconds",
			lookupsPerMinute, lookupsPerHour, int(math.Ceil(wait.Seconds())))
	}
	s.lookups.at[sb.ID] = append(list, now)
	return nil
}

// lookupLike tells whether a search is a link or a package Studio looks up rather than a name
// it searches the registry for, as the Add dialog's search does (web: catalog.tsx isLink): a
// link to GitHub, npm or PyPI, owner/repo, @scope/name, npm:name, pypi:name or name==1.2.3.
func lookupLike(s string) bool {
	return lookupLink.MatchString(s) || repoName.MatchString(s) || scopedName.MatchString(s) || strings.Contains(s, "==")
}

var (
	lookupLink = regexp.MustCompile(`(?i)^((https?://)?(www\.)?(github\.com|npmjs\.com|registry\.npmjs\.org|pypi\.org)/|git\+|git@|npm:|pypi:)`)
	repoName   = regexp.MustCompile(`^[A-Za-z0-9-]+/[\w.-]+$`)
	scopedName = regexp.MustCompile(`^@[\w.-]+/[\w.-]+`)
	draftIndex = regexp.MustCompile(`#([1-9][0-9]?)$`)
)

// FoundServer is one thing `studio mcp search` found.
type FoundServer struct {
	Ref         string   `json:"ref" doc:"For studio mcp inspect and propose"`
	Kind        string   `json:"kind" doc:"server (the environment has it), template, registry, package (npm) or draft (Custom JSON Studio made of a link)"`
	Title       string   `json:"title"`
	Description string   `json:"description,omitempty"`
	Version     string   `json:"version,omitempty"`
	Runs        string   `json:"runs,omitempty" doc:"How Studio would reach or run it, or why it can't"`
	Fields      []string `json:"fields,omitempty" doc:"A draft's fields"`
	Notes       []string `json:"notes,omitempty"`
}

// foundSkipped is a configuration a link shows that Studio can't set up.
type foundSkipped struct {
	Title string `json:"title"`
	From  string `json:"from"`
	Why   string `json:"why"`
}

// searchAnswer is what `studio mcp search` prints.
type searchAnswer struct {
	Found   []FoundServer  `json:"found"`
	Skipped []foundSkipped `json:"skipped,omitempty"`
	Notes   []string       `json:"notes,omitempty"`
	Next    string         `json:"next"`
}

// inspectAnswer is what `studio mcp inspect` prints: what the Add form would show.
type inspectAnswer struct {
	Ref         string       `json:"ref,omitempty"`
	From        string       `json:"from" doc:"template, registry or custom"`
	Title       string       `json:"title"`
	Name        string       `json:"name" doc:"The name Studio suggests"`
	Description string       `json:"description,omitempty"`
	Template    *templateKey `json:"template,omitempty"`
	Remotes     []MCPRemote  `json:"remotes"`
	Packages    []MCPPackage `json:"packages"`
	Notes       []string     `json:"notes"`
	Propose     string       `json:"propose"`
}

// templateKey is what a template says of the key it takes.
type templateKey struct {
	Key     string `json:"key,omitempty"`
	KeyHelp string `json:"keyHelp,omitempty"`
	Note    string `json:"note,omitempty"`
	SignIn  bool   `json:"signIn,omitempty"`
	Docs    string `json:"docs,omitempty"`
}

// fenced is v, an object, with every string cleaned of what a person can't see (untrusted)
// and, first, the line that says it is data from the registries and the web.
func fenced(v any) (json.RawMessage, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	clean, removed, err := untrusted.JSON(raw)
	if err != nil {
		return nil, err
	}
	head, _ := json.Marshal(untrusted.Source("the MCP Registry, npm, PyPI and GitHub, which anyone can publish to"))
	out := `{"source":` + string(head)
	if removed.Any() {
		note, _ := json.Marshal(removed.Note())
		out += `,"removed":` + string(note)
	}
	if rest := strings.TrimPrefix(string(clean), "{"); rest != "}" {
		out += "," + rest
	} else {
		out += "}"
	}
	return json.RawMessage(out), nil
}

// noMCP refuses a computer that gets no MCP servers from Studio.
func noMCP(sb store.Sandbox) error {
	if sb.BuildJobID != "" || sb.Kind != "" {
		return integrations.ToolError("this computer gets no MCP servers from Studio")
	}
	return nil
}

// lookupError words a failed lookup or search for the agent, cleaned as results are: its text
// can quote what the registries and the web answered.
func lookupError(err error) error {
	switch {
	case errors.Is(err, ErrNoRegistry), errors.Is(err, ErrNoIndex):
		return integrations.ToolError("%v", err)
	case errors.Is(err, ErrInvalid), errors.Is(err, ErrRegistry), errors.Is(err, ErrIndex):
		return integrations.ToolError("%s", plain(strings.TrimPrefix(err.Error(), ErrInvalid.Error()+": ")))
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	}
	return integrations.ToolError("%s", plain(err.Error()))
}

// plain is s, text from the registries or the web, without what a person can't see.
func plain(s string) string {
	c, _ := untrusted.Text(s)
	return c
}

// agentSearch is `studio mcp search <query>`: the user's search of the Add dialog. A name finds
// the environment's own servers, Studio's templates, the MCP Registry's entries and npm
// packages; a link or package name is looked up, as drafts of Custom JSON.
func (s *Service) agentSearch(ctx context.Context, sb store.Sandbox, params json.RawMessage) (any, error) {
	var in struct {
		Query string `json:"query"`
	}
	if err := json.Unmarshal(params, &in); err != nil {
		return nil, integrations.ToolError("invalid arguments: %v", err)
	}
	q := strings.TrimSpace(in.Query)
	switch {
	case len(q) < 3 || len(q) > 500:
		return nil, integrations.ToolError("search with 3 to 500 characters: a name, a link, npm:<package> or pypi:<package>")
	case noMCP(sb) != nil:
		return nil, noMCP(sb)
	}
	if err := s.lookupAllowed(sb); err != nil {
		return nil, err
	}
	out := searchAnswer{Found: []FoundServer{}, Next: "`studio mcp inspect <ref>` shows what setting one up takes, as the user's Add form would; " +
		"`studio mcp propose <ref> ...` proposes it to the user."}
	if mine, err := s.Store.MCPServersFor(ctx, sb); err == nil && slices.ContainsFunc(mine, func(m store.MCPServer) bool { return m.Slug == "search" }) {
		out.Notes = append(out.Notes, "This computer has a server named search: `studio mcp search` is Studio's search, `studio mcp --server search ...` reaches the server.")
	}
	if lookupLike(q) {
		if s.Index == nil {
			return nil, lookupError(ErrNoIndex)
		}
		l, err := s.Index.Lookup(ctx, q)
		if err != nil {
			return nil, lookupError(err)
		}
		for i, d := range l.Drafts {
			title := d.Title
			if d.Label != "" {
				title = d.Label + ": " + d.Title
			}
			out.Found = append(out.Found, FoundServer{Ref: fmt.Sprintf("%s#%d", q, i+1), Kind: "draft", Title: title, Description: l.Description,
				Runs: "Custom JSON from " + d.From, Fields: d.Fields, Notes: d.Notes})
		}
		for _, sk := range l.Skipped {
			out.Skipped = append(out.Skipped, foundSkipped{Title: sk.Title, From: sk.From, Why: sk.Why})
		}
		if len(l.Drafts) == 0 && l.Search != "" {
			out.Notes = append(out.Notes, fmt.Sprintf("Studio can't set this up as it is: `studio mcp search %s` searches the MCP Registry for it.", l.Search))
		}
		return fenced(out)
	}
	if err := s.searchOwn(ctx, sb, q, &out); err != nil {
		return nil, err
	}
	domain := false
	if s.Registry == nil {
		out.Notes = append(out.Notes, ErrNoRegistry.Error()+".")
	} else if page, err := s.Registry.Search(ctx, q); err != nil {
		if errors.Is(err, context.Canceled) {
			return nil, err
		}
		out.Notes = append(out.Notes, "Studio couldn't search the MCP Registry: "+err.Error())
	} else {
		domain = page.Domain != ""
		for i, e := range page.Servers {
			if i == maxSearchResults {
				out.Notes = append(out.Notes, fmt.Sprintf("The registry found %d servers; these are the closest %d. Search more precisely for others.", len(page.Servers), maxSearchResults))
				break
			}
			out.Found = append(out.Found, registryFound(e))
		}
		if page.More {
			out.Notes = append(out.Notes, "The registry has more servers whose name holds the search: search more precisely.")
		}
		if domain {
			out.Notes = append(out.Notes, fmt.Sprintf("A link to a website finds what its owner published: the servers named after %s, reversed.", page.Domain))
		}
	}
	if s.Index != nil && !domain && len(q) <= 100 {
		hits, err := s.Index.SearchPackages(ctx, q)
		if err != nil && errors.Is(err, context.Canceled) {
			return nil, err
		}
		if err != nil {
			out.Notes = append(out.Notes, "Studio couldn't search npm: "+err.Error())
		}
		for i, h := range hits {
			if i == maxPackageResults {
				break
			}
			f := FoundServer{Ref: "npm:" + h.Package, Kind: "package", Title: h.Package, Description: h.Description, Version: h.Version,
				Runs: "an npm package, which Studio runs in a VM of its own; inspect looks it up"}
			if h.WeeklyDownloads > 0 {
				f.Notes = []string{fmt.Sprintf("%d downloads a week", h.WeeklyDownloads)}
			}
			out.Found = append(out.Found, f)
		}
	}
	return fenced(out)
}

// searchOwn adds the environment's servers and Studio's templates that fit q.
func (s *Service) searchOwn(ctx context.Context, sb store.Sandbox, q string, out *searchAnswer) error {
	servers, err := s.Store.MCPServers(ctx, sb.EnvironmentID)
	if err != nil {
		return err
	}
	mine, err := s.Store.MCPServersFor(ctx, sb)
	if err != nil {
		return err
	}
	words := strings.ToLower(q)
	for _, m := range servers {
		if !strings.Contains(strings.ToLower(m.Slug+" "+m.Title), words) {
			continue
		}
		runs := fmt.Sprintf("The user has it: `studio mcp request %s --reason <why>` asks them to give it to this computer.", m.Slug)
		if slices.ContainsFunc(mine, func(x store.MCPServer) bool { return x.ID == m.ID }) {
			runs = "This computer has it already; `studio mcp " + m.Slug + "` lists its tools."
		}
		out.Found = append(out.Found, FoundServer{Ref: "server:" + m.Slug, Kind: "server", Title: m.Title, Runs: runs})
	}
	for _, t := range s.Templates() {
		hay := strings.ToLower(strings.Join(append([]string{t.Title, t.ID, t.Description}, t.Aliases...), "\n"))
		if !strings.Contains(hay, words) {
			continue
		}
		runs := "a remote server; it takes " + t.Key
		if t.SignIn {
			runs = "a remote server; the user signs in to it in Studio"
		}
		out.Found = append(out.Found, FoundServer{Ref: "template:" + t.ID, Kind: "template", Title: t.Title, Description: t.Description, Runs: runs})
	}
	return nil
}

// registryFound is a registry entry as search lists it.
func registryFound(e RegistryServer) FoundServer {
	f := FoundServer{Ref: "registry:" + e.Name + "@" + e.Version, Kind: "registry", Title: cmpOr(e.Title, e.Name), Description: e.Description, Version: e.Version}
	switch {
	case e.Remote && e.Local:
		f.Runs = "a remote server, or a package or image Studio runs in a VM of its own"
	case e.Remote:
		f.Runs = "a remote server"
	case e.Local:
		f.Runs = "a package or image Studio runs in a VM of its own"
	default:
		f.Runs = "Studio can't run it: it has no remote Studio reaches and no package or image Studio can run"
	}
	if e.Status != "" && e.Status != "active" {
		f.Notes = append(f.Notes, "The registry marks it "+e.Status+".")
	}
	if e.Repository != "" {
		f.Notes = append(f.Notes, "Source: "+e.Repository)
	}
	return f
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// agentSource is what a ref of search names, or Custom JSON, as a setup's source. ref is
// template:<id>, registry:<name>[@<version>], or a link or package name to look up, with #<n>
// for its n-th draft (the first without).
func (s *Service) agentSource(ctx context.Context, ref, custom string) (SetupSource, error) {
	ref, custom = strings.TrimSpace(ref), strings.TrimSpace(custom)
	switch {
	case ref != "" && custom != "":
		return SetupSource{}, integrations.ToolError("give a ref of studio mcp search, or Custom JSON, not both")
	case custom != "":
		return SetupSource{JSON: custom}, nil
	case ref == "":
		return SetupSource{}, integrations.ToolError("give a ref of studio mcp search, such as template:<id> or registry:<name>, or Custom JSON with --json-file")
	}
	if id, ok := strings.CutPrefix(ref, "template:"); ok {
		return SetupSource{Template: id}, nil
	}
	if name, ok := strings.CutPrefix(ref, "registry:"); ok {
		r := RegistryVersion{Name: name}
		if i := strings.LastIndex(name, "@"); i > 0 {
			r.Name, r.Version = name[:i], name[i+1:]
		}
		return SetupSource{Registry: &r}, nil
	}
	if slug, ok := strings.CutPrefix(ref, "server:"); ok {
		return SetupSource{}, integrations.ToolError("the user has %s already: `studio mcp request %s --reason <why>` asks them to give it to this computer", slug, slug)
	}
	if s.Index == nil {
		return SetupSource{}, lookupError(ErrNoIndex)
	}
	link, n := ref, 1
	if m := draftIndex.FindStringSubmatch(ref); m != nil {
		n, _ = strconv.Atoi(m[1])
		link = strings.TrimSuffix(ref, m[0])
	}
	l, err := s.Index.Lookup(ctx, link)
	if err != nil {
		return SetupSource{}, lookupError(err)
	}
	if len(l.Drafts) == 0 {
		var why []string
		for _, sk := range l.Skipped {
			why = append(why, sk.Title+": "+sk.Why)
		}
		msg := "Studio found nothing it can set up at " + link
		if len(why) > 0 {
			msg += " (" + strings.Join(why, "; ") + ")"
		}
		return SetupSource{}, integrations.ToolError("%s", plain(msg))
	}
	if n > len(l.Drafts) {
		return SetupSource{}, integrations.ToolError("%s has %d drafts: #1 to #%d", plain(link), len(l.Drafts), len(l.Drafts))
	}
	return SetupSource{JSON: l.Drafts[n-1].JSON}, nil
}

// agentRead reads a ref or Custom JSON as the Add form does, with the environment's next free
// name.
func (s *Service) agentRead(ctx context.Context, sb store.Sandbox, ref, custom string) (SetupSource, Parsed, string, error) {
	src, err := s.agentSource(ctx, ref, custom)
	if err != nil {
		return src, Parsed{}, "", err
	}
	p, from, err := s.ReadSource(ctx, src)
	if err != nil {
		return src, p, from, lookupError(err)
	}
	if err := s.Suggest(ctx, sb.EnvironmentID, &p); err != nil {
		return src, p, from, err
	}
	return src, p, from, nil
}

// agentInspect is `studio mcp inspect <ref>`: what the Add form would show of a result of
// search, or of Custom JSON.
func (s *Service) agentInspect(ctx context.Context, sb store.Sandbox, params json.RawMessage) (any, error) {
	var in struct {
		Ref  string `json:"ref"`
		JSON string `json:"json"`
	}
	if err := json.Unmarshal(params, &in); err != nil {
		return nil, integrations.ToolError("invalid arguments: %v", err)
	}
	if len(in.Ref) > 600 || len(in.JSON) > 65536 {
		return nil, integrations.ToolError("the ref takes at most 600 characters, the JSON 64 KiB")
	}
	if err := noMCP(sb); err != nil {
		return nil, err
	}
	if err := s.lookupAllowed(sb); err != nil {
		return nil, err
	}
	src, p, from, err := s.agentRead(ctx, sb, in.Ref, in.JSON)
	if err != nil {
		return nil, err
	}
	view := FormView(p)
	out := inspectAnswer{Ref: strings.TrimSpace(in.Ref), From: from, Title: p.Title, Name: p.Slug, Description: view.Description,
		Remotes: view.Remotes, Packages: view.Packages}
	if src.Template != "" {
		if t, ok := s.Template(src.Template); ok {
			out.Template = &templateKey{Key: t.Key, KeyHelp: t.KeyHelp, Note: t.Note, SignIn: t.SignIn, Docs: t.Docs}
		}
	}
	out.Notes = inspectNotes(p, view, out.Template)
	ref := out.Ref
	if ref == "" {
		ref = "--json-file <file>"
	}
	out.Propose = fmt.Sprintf("studio mcp propose %s --name %s --note \"<why, for the user>\" [--value FIELD=value] [--secret FIELD] "+
		"[--computers this|teammate|all] [--tool-policy TOOL=allow|review|off]", ref, p.Slug)
	return fenced(out)
}

// inspectNotes says what the form would say around its fields.
func inspectNotes(p Parsed, view MCPParsed, t *templateKey) []string {
	notes := []string{}
	secret, given := false, false
	for _, r := range view.Remotes {
		secret = secret || slices.ContainsFunc(r.Fields, func(f SetupField) bool { return f.Secret })
		given = given || len(r.Given) > 0
	}
	pkgSecret := false
	for _, pk := range view.Packages {
		if pk.Unusable != "" {
			notes = append(notes, fmt.Sprintf("Studio can't run %s %s: %s.", pk.Registry, pk.Package, pk.Unusable))
			continue
		}
		has := slices.ContainsFunc(pk.Fields, func(f SetupField) bool { return f.Secret })
		secret, pkgSecret = secret || has, pkgSecret || has
		given = given || len(pk.Given) > 0
	}
	if len(view.Remotes) == 0 && !slices.ContainsFunc(view.Packages, func(pk MCPPackage) bool { return pk.Unusable == "" }) {
		notes = append(notes, "Studio can't set this up: it has no remote and no package Studio runs.")
	}
	if len(view.Remotes) > 0 && len(view.Packages) > 0 {
		notes = append(notes, "It is reached at a remote by default; --package <n> proposes running a package instead (0 is the first).")
	}
	if secret {
		notes = append(notes, "Fields with secret: true are the user's: they fill them in or pick a secret of Studio's vault on the card. "+
			"Leave them to the user with --secret FIELD, and never ask for their values in the chat.")
	}
	if pkgSecret {
		notes = append(notes, "A package's secret field can be in placeholder mode, which the user chooses on the form: its VM gets a placeholder, "+
			"which Studio's gateway swaps for the value in requests to the hosts the user names. It fails where the server signs with the value or checks its format.")
	}
	if given {
		notes = append(notes, "The JSON holds values for the fields under given. A proposal of JSON with a secret's value in it is refused: write it as ${NAME}.")
	}
	if t != nil && t.SignIn {
		notes = append(notes, "It takes no key: the user signs in to its provider on the server's page in Studio (OAuth).")
	} else if len(view.Remotes) > 0 && !secret && len(view.Remotes[0].Fields) == 0 {
		notes = append(notes, "Its remote takes no key. If it wants a sign-in (OAuth), Studio sets it up waiting for one, and the user signs in on its page.")
	}
	for _, pk := range view.Packages {
		if pk.Command != nil && len(pk.Command.Hosts) > 0 {
			notes = append(notes, fmt.Sprintf("Installing %s reaches %s; afterwards its VM asks for each host, as a computer does.", pk.Package, strings.Join(pk.Command.Hosts, ", ")))
		}
	}
	notes = append(notes, "Tool policies: Studio starts a tool the server marks read-only at allow and every other at review. "+
		"--tool-policy proposes others, once you know the tools' names.")
	return notes
}

// SetupProposal is an MCP server an agent proposes to set up (`studio mcp propose`), on an
// mcp.connect card: what the user's Add form opens with. Secret fields are empty, for the user.
type SetupProposal struct {
	Ref          string            `json:"ref,omitempty" doc:"What the agent proposed it from, as studio mcp search named it"`
	Source       SetupSource       `json:"source" doc:"What the Add form reads: custom JSON, a template or a registry entry"`
	Remote       int               `json:"remote,omitempty" doc:"Which of the remotes, without package"`
	Package      *int              `json:"package,omitempty" doc:"Which of the packages, instead of a remote"`
	Way          string            `json:"way" doc:"How Studio reaches or runs it: the remote's URL, or the package and its exact version"`
	Host         string            `json:"host,omitempty" doc:"The remote's host, which its secret fields are sent to; empty for a package"`
	Slug         string            `json:"slug" doc:"The server's name the agent proposes"`
	Title        string            `json:"title"`
	Values       map[string]string `json:"values,omitempty" doc:"Plain values the agent filled in, by field; never a secret's"`
	Secrets      []string          `json:"secrets,omitempty" doc:"Secret fields, left for the user"`
	SecretFields map[string]bool   `json:"secretFields,omitempty" doc:"Fields the agent switched to secret (createMCPServer's secretFields)"`
	Computers    string            `json:"computers" enum:"this,teammate,all" doc:"Whom it is for: the computer that proposed it, its teammate's computers, or every computer"`
	SandboxIDs   []string          `json:"sandboxIds,omitempty" doc:"The computers it is for, unless all"`
	ToolPolicies map[string]string `json:"toolPolicies,omitempty" doc:"Policies for tools by name: allow, review or off. Studio sets the ones the user keeps once the server lists the tool"`
	// Policies and Waiting are what became of the tool policies once the user added the server.
	Policies map[string]string `json:"policies,omitempty" doc:"The tool policies the user kept"`
	Waiting  []string          `json:"waiting,omitempty" doc:"Tools of policies the server hadn't listed when it was added: Studio sets them once it lists its tools"`
}

// proposeIn is `studio mcp propose`'s arguments.
type proposeIn struct {
	Ref          string            `json:"ref"`
	JSON         string            `json:"json"`
	Name         string            `json:"name"`
	Title        string            `json:"title"`
	Remote       *int              `json:"remote"`
	Package      *int              `json:"package"`
	Values       map[string]string `json:"values"`
	Secrets      []string          `json:"secrets"`
	Computers    string            `json:"computers"`
	ToolPolicies map[string]string `json:"tool_policies"`
	Note         string            `json:"note"`
}

// tokenShape is a value that looks like a key or token: one long word of letters and digits
// mixed, as random keys are.
var tokenShape = regexp.MustCompile(`^[A-Za-z0-9_\-+/=.:]{24,}$`)

// looksSecret tells whether a value an agent wrote looks like a credential: of a well-known
// shape (credentialShape), or a long word that mixes letters and digits.
func looksSecret(v string) bool {
	if credentialShape.MatchString(v) {
		return true
	}
	if !tokenShape.MatchString(v) || strings.Contains(v, "://") {
		return false
	}
	letters, digits := 0, 0
	for _, r := range v {
		switch {
		case r >= '0' && r <= '9':
			digits++
		case r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z':
			letters++
		}
	}
	return letters >= 8 && digits >= 4
}

// agentPropose is `studio mcp propose`: an mcp.connect card with the Add form prefilled. The
// agent fills in plain values only; a secret field, or a value that looks like one, is
// refused, and secret fields stay for the user. It answers at once: the user adds the server
// on the card, or declines, and `studio wait` has the answer.
func (s *Service) agentPropose(ctx context.Context, sb store.Sandbox, params json.RawMessage) (any, error) {
	var in proposeIn
	if err := json.Unmarshal(params, &in); err != nil {
		return nil, integrations.ToolError("invalid arguments: %v", err)
	}
	in.Note, in.Title, in.Name = strings.TrimSpace(in.Note), strings.TrimSpace(in.Title), strings.TrimSpace(in.Name)
	switch {
	case in.Note == "":
		return nil, integrations.ToolError("give --note: one or two sentences for the user, why you need the server and what it is")
	case len(in.Note) > maxProposalNote || len(in.Title) > 100:
		return nil, integrations.ToolError("the note takes at most %d characters, the title 100", maxProposalNote)
	case len(in.Ref) > 600 || len(in.JSON) > 65536:
		return nil, integrations.ToolError("the ref takes at most 600 characters, the JSON 64 KiB")
	}
	if err := noMCP(sb); err != nil {
		return nil, err
	}
	// A proposal reads its source as inspect does, so it counts as a lookup: refused ones too.
	if err := s.lookupAllowed(sb); err != nil {
		return nil, err
	}
	src, p, _, err := s.agentRead(ctx, sb, in.Ref, in.JSON)
	if err != nil {
		return nil, err
	}
	if src.Registry != nil && src.Registry.Version == "" {
		// The form reads the version the agent saw, not one published since.
		src.Registry = &RegistryVersion{Name: src.Registry.Name, Version: p.Server.Version}
	}
	prop := SetupProposal{Ref: strings.TrimSpace(in.Ref), Source: src, Slug: p.Slug, Title: cmpOr(in.Title, p.Title), Values: map[string]string{}}
	if err := s.proposalName(ctx, sb, in.Name, &prop); err != nil {
		return nil, err
	}
	fields, err := proposalWay(p, in, &prop)
	if err != nil {
		return nil, err
	}
	for name := range p.Values {
		if i := slices.IndexFunc(fields, func(f SetupField) bool { return f.Name == name }); i >= 0 && fields[i].Secret {
			return nil, integrations.ToolError("the JSON holds a value for %s, a secret: write it as ${%s} and leave it to the user with --secret %s", name, name, name)
		}
	}
	if err := proposalValues(fields, p.Values, in, &prop); err != nil {
		return nil, err
	}
	if err := s.proposalComputers(ctx, sb, in.Computers, &prop); err != nil {
		return nil, err
	}
	if err := proposalPolicies(in.ToolPolicies, &prop); err != nil {
		return nil, err
	}
	return s.raiseProposal(ctx, sb, in.Note, prop)
}

// proposalName checks the name the agent proposes, or takes the environment's next free one.
func (s *Service) proposalName(ctx context.Context, sb store.Sandbox, name string, prop *SetupProposal) error {
	if name == "" {
		return nil
	}
	switch {
	case !Slug.MatchString(name):
		return integrations.ToolError("--name %q: lower-case letters, digits and dashes, at most 32", name)
	case isReserved(name):
		return integrations.ToolError("%s is a name Studio keeps for itself: choose another", name)
	}
	list, err := s.Store.MCPServers(ctx, sb.EnvironmentID)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(list, func(m store.MCPServer) bool { return m.Slug == name }) {
		return integrations.ToolError("the user has a server named %s: `studio mcp request %s --reason <why>` asks for it, or choose another name", name, name)
	}
	prop.Slug = name
	return nil
}

// proposalWay picks the remote or package the proposal uses, as the form's first choice by
// default, and answers its fields, with the agent's switches to secret.
func proposalWay(p Parsed, in proposeIn, prop *SetupProposal) ([]SetupField, error) {
	remotes, pkgs := p.Server.Remotes, p.Server.Packages
	usable := func(i int) bool { return i < len(pkgs) && (i >= len(p.Unusable) || p.Unusable[i] == "") }
	switch {
	case in.Remote != nil && in.Package != nil:
		return nil, integrations.ToolError("give --remote or --package, not both")
	case in.Package != nil:
		prop.Package = in.Package
	case in.Remote != nil:
		prop.Remote = *in.Remote
	case len(remotes) == 0:
		for i := range pkgs {
			if usable(i) {
				prop.Package = &i
				break
			}
		}
	}
	target := Target(prop.Remote)
	switch {
	case prop.Package != nil:
		i := *prop.Package
		if i < 0 || i >= len(pkgs) {
			return nil, integrations.ToolError("it has %d packages: --package 0 to %d", len(pkgs), max(len(pkgs)-1, 0))
		}
		if !usable(i) {
			return nil, integrations.ToolError("Studio can't run %s: %s", plain(pkgs[i].Identifier), plain(p.Unusable[i]))
		}
		target = PackageTarget(i)
		prop.Way = pkgs[i].RegistryType + " " + pkgs[i].Identifier + " " + pkgs[i].Version
	case prop.Remote < 0 || prop.Remote >= len(remotes):
		if len(remotes) == 0 {
			return nil, integrations.ToolError("Studio can't set this up: it has no remote and no package Studio runs")
		}
		return nil, integrations.ToolError("it has %d remotes: --remote 0 to %d", len(remotes), len(remotes)-1)
	default:
		prop.Way = remotes[prop.Remote].URL
		prop.Host = urlHost(prop.Way)
	}
	all := func(pp Parsed) []SetupField {
		if prop.Package != nil {
			return pp.Server.Packages[*prop.Package].Fields()
		}
		return pp.Server.Remotes[prop.Remote].Fields()
	}
	declared := all(p)
	switched := map[string]bool{}
	for _, name := range in.Secrets {
		name = strings.TrimSpace(name)
		i := slices.IndexFunc(declared, func(f SetupField) bool { return f.Name == name })
		switch {
		case i < 0:
			return nil, integrations.ToolError("%s is no field of it: studio mcp inspect lists them", name)
		case slices.Contains(prop.Secrets, name):
			continue
		case !declared[i].Secret:
			if declared[i].In != "env" && declared[i].In != "header" || strings.Contains(name, ":") {
				return nil, integrations.ToolError("%s goes into the %s, which can't hold a secret", name, map[string]string{"url": "URL", "argument": "command line"}[declared[i].In])
			}
			switched[name] = true
		}
		prop.Secrets = append(prop.Secrets, name)
	}
	if len(switched) > 0 {
		prop.SecretFields = switched
		cp := p
		if err := switchParsed(&cp, target, switched); err != nil {
			return nil, lookupError(err)
		}
		return all(cp), nil
	}
	return declared, nil
}

// urlHost is the host of a remote's URL, which may hold {variables}.
func urlHost(u string) string {
	if p, err := url.Parse(u); err == nil && p.Host != "" {
		return p.Hostname()
	}
	_, rest, ok := strings.Cut(u, "://")
	if !ok {
		rest = u
	}
	host, _, _ := strings.Cut(rest, "/")
	if i := strings.LastIndex(host, "@"); i >= 0 {
		host = host[i+1:]
	}
	return host
}

// proposalValues checks the plain values the agent fills in: each a field's, never a secret's
// or one that looks like it, and lists the secret fields it leaves to the user.
func proposalValues(fields []SetupField, given map[string]string, in proposeIn, prop *SetupProposal) error {
	for name, v := range in.Values {
		name, v = strings.TrimSpace(name), strings.TrimSpace(v)
		i := slices.IndexFunc(fields, func(f SetupField) bool { return f.Name == name })
		switch {
		case i < 0:
			return integrations.ToolError("%s is no field of it: studio mcp inspect lists them", name)
		case fields[i].Secret:
			return integrations.ToolError("%s is a secret: leave it to the user with --secret %s; they fill it in on the card, and you never see it", name, name)
		case secretByName(name):
			return integrations.ToolError("%s looks like a secret's name: leave it to the user with --secret %s", name, name)
		case looksSecret(v):
			return integrations.ToolError("the value for %s looks like a key or token: leave it to the user with --secret %s, and never put a secret in a proposal", name, name)
		case len(v) > maxProposalValue || strings.ContainsAny(v, "\n\r"):
			return integrations.ToolError("the value for %s takes one line of at most %d characters", name, maxProposalValue)
		case len(fields[i].Choices) > 0 && !slices.Contains(fields[i].Choices, v):
			return integrations.ToolError("%s is one of %s", name, plain(strings.Join(fields[i].Choices, ", ")))
		}
		if _, ok := given[name]; ok {
			return integrations.ToolError("the JSON holds %s already", name)
		}
		prop.Values[name] = v
	}
	for _, f := range fields {
		if f.Secret && !slices.Contains(prop.Secrets, f.Name) {
			if _, ok := given[f.Name]; !ok {
				prop.Secrets = append(prop.Secrets, f.Name)
			}
		}
	}
	return nil
}

// proposalComputers says whom the server is for: this computer (the default), its teammate's
// computers, or every computer.
func (s *Service) proposalComputers(ctx context.Context, sb store.Sandbox, computers string, prop *SetupProposal) error {
	prop.Computers = cmpOr(strings.TrimSpace(computers), "this")
	switch prop.Computers {
	case "this":
		prop.SandboxIDs = []string{sb.ID}
	case "all":
	case "teammate":
		if sb.TeammateID == "" {
			return integrations.ToolError("this computer has no teammate: --computers this or all")
		}
		list, err := s.Store.Sandboxes(ctx, sb.EnvironmentID)
		if err != nil {
			return err
		}
		for _, x := range list {
			if x.TeammateID == sb.TeammateID && x.BuildJobID == "" && x.Kind == "" {
				prop.SandboxIDs = append(prop.SandboxIDs, x.ID)
			}
		}
		if !slices.Contains(prop.SandboxIDs, sb.ID) {
			prop.SandboxIDs = append(prop.SandboxIDs, sb.ID)
		}
	default:
		return integrations.ToolError("--computers is this, teammate or all")
	}
	return nil
}

// proposalPolicies checks the tool policies the agent proposes.
func proposalPolicies(in map[string]string, prop *SetupProposal) error {
	if len(in) > maxProposalPolicies {
		return integrations.ToolError("at most %d tool policies", maxProposalPolicies)
	}
	for tool, policy := range in {
		tool, policy = strings.TrimSpace(tool), strings.TrimSpace(policy)
		if tool == "" || len(tool) > 128 {
			return integrations.ToolError("a tool's name has 1 to 128 characters")
		}
		if !slices.Contains([]string{store.MCPAllow, store.MCPReview, store.MCPOff}, policy) {
			return integrations.ToolError("the policy for %s is allow, review or off", tool)
		}
		if prop.ToolPolicies == nil {
			prop.ToolPolicies = map[string]string{}
		}
		prop.ToolPolicies[tool] = policy
	}
	return nil
}

// raiseProposal raises the card. The same proposal again while one waits counts as an attempt
// of it; another under the same name takes the waiting one's place, so that the card shows what
// the user adds. It answers at once: the user sets up keys on their own time.
func (s *Service) raiseProposal(ctx context.Context, sb store.Sandbox, note string, prop SetupProposal) (any, error) {
	subject := "MCP server for " + sb.Name + ": proposes " + prop.Slug
	pending, err := s.Store.Approvals(ctx, sb.EnvironmentID, store.StatusPending, 1000)
	if err != nil {
		return nil, err
	}
	n, earlier := 0, ""
	for _, a := range pending {
		switch {
		case a.Kind != KindConnect || a.SandboxID != sb.ID:
		case a.Subject != subject:
			n++
		default:
			earlier = a.ID
		}
	}
	if n >= maxConnectPending {
		return nil, integrations.ToolError("the user has %d requests and proposals of this computer for MCP servers to answer already: wait for them with `studio wait <id>`", n)
	}
	p := ConnectPayload{Name: prop.Title, Reason: note, SandboxID: sb.ID, Computer: sb.Name, Matches: []ConnectMatch{}, Proposal: &prop}
	if sb.TeammateID != "" {
		if tm, err := s.Store.Teammate(ctx, sb.EnvironmentID, sb.TeammateID); err == nil {
			p.Teammate = tm.Name
		}
	}
	if id := agentproto.CallerChat(ctx); id != "" {
		if c, err := s.Store.Chat(ctx, sb.EnvironmentID, id); err == nil && c.SandboxID == sb.ID {
			p.ChatID = c.ID
		}
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	a, created, err := s.Store.RequestExactApproval(ctx, store.Approval{EnvironmentID: sb.EnvironmentID, SandboxID: sb.ID, Kind: KindConnect,
		Subject: subject, Payload: raw})
	if err != nil {
		return nil, err
	}
	replaced := created && earlier != ""
	if replaced {
		s.publishApproval(sb.EnvironmentID, earlier, sb.ID)
		s.waits().Changed(earlier)
	}
	if created {
		s.publishApproval(sb.EnvironmentID, a.ID, sb.ID)
	}
	if msg := s.notAsked(ctx, sb.EnvironmentID, "Setting up an MCP server", a.ID); msg != "" {
		return ConnectAnswer{Status: "awaiting approval", Approval: a.ID, Message: msg}, nil
	}
	msg := fmt.Sprintf("The user sees your proposal to set up %s on Home, with the Add form prefilled: they fill in the secret fields, may change anything, "+
		"and add it or decline. Go on with other work meanwhile; `studio wait %s` waits for the answer. Never ask for a key in the chat.", prop.Title, a.ID)
	switch {
	case replaced:
		msg = fmt.Sprintf("This proposal takes the place of your earlier one for %s (%s), which the user hadn't answered: they see this one only. ", prop.Slug, earlier) + msg
	case !created:
		msg = fmt.Sprintf("Your proposal to set up %s as %s waits for the user already; this one counts as asking again. `studio wait %s` waits for the answer.", prop.Title, prop.Slug, a.ID)
	}
	return ConnectAnswer{Status: "awaiting approval", Approval: a.ID, MCP: prop.Slug, Title: prop.Title, Message: msg}, nil
}

// proposedPolicies sets the tool policies a proposal's server waited to list, once it lists
// its first tools (a package's install, a sign-in): each tool the user kept a policy for whose
// policy no person has set since. With EditSettings it runs as the user's edit of the
// environment's settings, in the background: an install a settings edit waits for would
// otherwise wait for that edit's lock.
func (s *Service) proposedPolicies(ctx context.Context, m store.MCPServer) {
	if s.EditSettings == nil {
		s.setProposedPolicies(ctx, m)
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		err := s.EditSettings(ctx, m.EnvironmentID, func(ctx context.Context) error {
			s.setProposedPolicies(ctx, m)
			return nil
		})
		if err != nil {
			s.log().Warn("committing a proposal's tool policies", "mcp", m.ID, "err", err)
		}
	}()
}

func (s *Service) setProposedPolicies(ctx context.Context, m store.MCPServer) {
	list, err := s.Store.ApprovalsByKind(ctx, KindConnect, store.StatusApproved, 200)
	if err != nil {
		s.log().Warn("reading the proposals of an MCP server", "mcp", m.ID, "err", err)
		return
	}
	for _, a := range list {
		if a.EnvironmentID != m.EnvironmentID {
			continue
		}
		p, err := ReadConnect(a)
		if err != nil || p.MCPID != m.ID || p.Proposal == nil || len(p.Proposal.Waiting) == 0 {
			continue
		}
		tools, err := s.Store.MCPTools(ctx, m.ID)
		if err != nil {
			s.log().Warn("reading an MCP server's tools", "mcp", m.ID, "err", err)
			return
		}
		for _, name := range p.Proposal.Waiting {
			i := slices.IndexFunc(tools, func(t store.MCPTool) bool { return t.Name == name })
			if i < 0 || tools[i].PolicySource != "" {
				continue
			}
			if err := s.Store.SetMCPToolPolicy(ctx, m.ID, name, p.Proposal.Policies[name]); err != nil {
				s.log().Warn("setting a proposed tool policy", "mcp", m.ID, "tool", name, "err", err)
			}
		}
		s.publish(m.EnvironmentID, m.ID)
		return
	}
}

// applyProposalPolicies sets the tool policies the user kept on a proposal's card, for the
// tools m lists now, and keeps the others for proposedPolicies.
func (s *Service) applyProposalPolicies(ctx context.Context, m store.MCPServer, prop *SetupProposal, kept map[string]string) error {
	prop.Policies, prop.Waiting = nil, nil
	if len(kept) == 0 {
		return nil
	}
	if err := checkPolicies(kept); err != nil {
		return err
	}
	tools, err := s.Store.MCPTools(ctx, m.ID)
	if err != nil {
		return err
	}
	prop.Policies = map[string]string{}
	for _, name := range slices.Sorted(maps.Keys(kept)) {
		policy := kept[name]
		prop.Policies[name] = policy
		if !slices.ContainsFunc(tools, func(t store.MCPTool) bool { return t.Name == name }) {
			prop.Waiting = append(prop.Waiting, name)
			continue
		}
		if err := s.Store.SetMCPToolPolicy(ctx, m.ID, name, policy); err != nil {
			return err
		}
	}
	s.publish(m.EnvironmentID, m.ID)
	return nil
}

// checkPolicies checks the tool policies a decision keeps, before anything changes.
func checkPolicies(kept map[string]string) error {
	if len(kept) > maxProposalPolicies {
		return fmt.Errorf("%w: at most %d tool policies", ErrAction, maxProposalPolicies)
	}
	for name, policy := range kept {
		if !slices.Contains([]string{store.MCPAllow, store.MCPReview, store.MCPOff}, policy) {
			return fmt.Errorf("%w: the policy for %s is allow, review or off", ErrAction, name)
		}
	}
	return nil
}
