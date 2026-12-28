// Package mcp serves the MCP servers that Studio owns (docs/mcp.md). The user sets a server up
// once in Studio; each computer it is assigned to reaches it at
// https://mcp.studio.internal/<slug>, through the gateway, with no credentials of its own.
//
// Studio terminates MCP on both sides: it is the server towards the agent and the client
// towards the real server, and the gate sits between them. The tool list comes from the
// pinned definitions, so a changed tool never reaches an agent unreviewed: it drops back to
// review and raises an mcp.tools card. A call of a tool at review raises an mcp.call card and
// is held for up to HoldFor, then queued; an allowed one runs once the user allows it, and
// `studio wait` hands the agent the result. The server's credentials are studio-only secrets.
package mcp

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentcall"
	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/events"
	"github.com/lukaskoebe/sandbox-studio/internal/gateway"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	vault "github.com/lukaskoebe/sandbox-studio/internal/secrets"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// Host is the virtual host every server is served under, a path per server.
const Host = "mcp.studio.internal"

// URL is where a computer reaches a server.
func URL(slug string) string { return "https://" + Host + "/" + slug }

// Decisions, as integrations has them.
type Decision = integrations.Decision

const (
	Allow   = integrations.Allow
	Deny    = integrations.Deny
	Dismiss = integrations.Dismiss
)

// ErrAction is a decision a card doesn't support.
var ErrAction = integrations.ErrAction

// How long the server's call log keeps calls, and how many per server at most.
const (
	keepCallsFor = 7 * 24 * time.Hour
	keepCalls    = 5000
)

// refreshEvery is how often Studio reads each server's list again, to catch a changed tool
// before an agent calls it.
const refreshEvery = 15 * time.Minute

// Vault reads studio-only secrets (secrets.Vault).
type Vault interface {
	Value(ctx context.Context, envID, id string) (string, error)
}

// Service is the mcp integration.
type Service struct {
	Store *store.Store
	Vault Vault
	Bus   *events.Bus
	Log   *slog.Logger
	// HTTPClient's transport reaches the servers; nil dials public addresses only.
	HTTPClient *http.Client
	// DialHost connects to a port of this computer that the environment opened, for a server at
	// dnsproxy.HostName (gateway.DialHost). Nil reaches none.
	DialHost func(ctx context.Context, envID, network string, port int) (net.Conn, error)
	// Hold is how long a call at review waits for the user; zero is HoldFor.
	Hold time.Duration
	// ConnectHold is how long request_mcp waits for the user; zero is Hold.
	ConnectHold time.Duration
	// Waiters wakes the calls held for an approval when it changes: the one Studio shares, so
	// an answer from anywhere wakes them. Nil uses the service's own.
	Waiters *approvals.Waiters
	// Presence tells whether the user is there while a teammate works on its own (approvals.Asks).
	Presence *approvals.Presence
	// PlainDashes tells whether Studio replaces the em dashes in the calls that write
	// (package dashes). Nil never does.
	PlainDashes func(ctx context.Context) bool
	// Registry searches the MCP Registry; nil has no registry.
	Registry *Registry
	// Index reads npm and PyPI releases and GitHub repositories: a release's requirements, and
	// a server added by its link or package name. Nil reads none.
	Index *Index
	// Images resolves container images at their registries. Nil can't set such a server up.
	Images Images
	// ExtraTemplates are offered after Studio's own templates, as the e2e build's.
	ExtraTemplates []Template
	// Brokers runs package servers' broker VMs, and Guest reaches their guest agents. Without
	// them, Studio can't set up a package server.
	Brokers Brokers
	Guest   Guest
	// Windows runs the browsers of Studio's login windows (login_browser.go). Without it, a
	// sign-in a program asks for opens in the user's own browser alone.
	Windows LoginBrowsers
	// ViewModel asks an environment's utility model for a tool's view (views.go) and returns
	// its answer and the model's name; nil writes no views, and cards show the form.
	ViewModel func(ctx context.Context, envID, system, user string, maxTokens int) (text, model string, err error)
	// EditSettings runs write, which changes the environment's settings rows, as the user's edit
	// of its settings (envrepo's Edit): mcp/<slug>.yaml records it. nil runs write alone.
	EditSettings func(ctx context.Context, envID string, write func(context.Context) error) error

	mu       sync.Mutex
	brokers  brokerState
	sessions map[sessionKey]*upstream
	// dialing holds the connects under way, so parallel first calls share one session.
	dialing    map[sessionKey]*dialing
	ownWaiters approvals.Waiters // held calls, when Waiters is nil
	// started holds the hash of the MCP set each harness session or chat agent started with,
	// for Restart to apply.
	started map[string]startedSet
	// syncMu runs one comparison of tool lists at a time, so two can't raise cards that
	// disagree.
	syncMu sync.Mutex
	// oauth is the OAuth sign-ins under way (oauth.go).
	oauth oauthState
	// windows is the login windows (login_browser.go).
	windows windowState
	// limits is the per-minute rate limits' buckets (limits.go).
	limits limitState
	// watches is the watches in flight and the commands waiting for them (watch.go).
	watches watchState
	// lookups is each computer's searches, inspects and proposals of MCP servers (agentsetup.go).
	lookups lookupState
	// views is the views the utility model is writing (views.go).
	views viewState
	// fails is each server's failed calls (failing.go).
	fails failures
	// weakWarned holds the server fields whose secret is too weak to mask, once logged
	// (warnWeak).
	weakWarned sync.Map
	// clock stands in for time.Now in tests.
	clock func() time.Time
	// limitsOf stands in for LimitsOf in tests, whose calls would run into the limits.
	limitsOf func(store.MCPServer) Limits
}

var _ integrations.Integration = (*Service)(nil)

func (s *Service) ID() string { return "mcp" }

func (s *Service) Routes() []gateway.VirtualHost {
	return []gateway.VirtualHost{{Name: Host, Serve: s.serve}}
}

func (s *Service) ApprovalKinds() []integrations.ApprovalKind {
	return []integrations.ApprovalKind{
		{Kind: KindCall, Decide: s.decideCall, Outcome: s.callResult, Lifetimes: []string{approvals.Once, approvals.Timed, approvals.Always}, Options: CallOptions{}},
		{Kind: KindTools, Decide: s.decideTools},
		{Kind: KindConnect, Decide: s.decideConnect, Outcome: s.connectResult, Options: ConnectOptions{}, Proposed: s.connectProposed},
		{Kind: KindLogin, Decide: s.decideLogin},
		{Kind: KindScripting, Decide: s.decideScripting, Outcome: s.scriptingResult},
		{Kind: KindLimit, Decide: s.decideLimit, Outcome: s.limitResult},
		{Kind: KindWatch, Decide: s.decideWatch, Outcome: s.watchResult},
		{Kind: KindWatched, Decide: s.decideWatched, Outcome: s.watchResult},
	}
}

func (s *Service) Tools() []integrations.Tool {
	return []integrations.Tool{
		{Def: agentcall.RequestMCPTool, Handle: s.requestMCP},
		{Def: agentcall.MCPSearchCall, Handle: s.agentSearch},
		{Def: agentcall.MCPInspectCall, Handle: s.agentInspect},
		{Def: agentcall.MCPProposeCall, Handle: s.agentPropose},
		{Def: agentcall.MCPServersCall, Handle: s.scriptServers},
		{Def: agentcall.MCPToolsCall, Handle: s.scriptTools},
		{Def: agentcall.MCPCallCall, Handle: s.scriptCall},
		{Def: agentcall.MCPPutCall, Handle: s.putFile},
		{Def: agentcall.MCPWatchCall, Handle: s.scriptWatch},
		{Def: agentcall.MCPWatchStatusCall, Handle: s.scriptWatchStatus},
		{Def: agentcall.MCPWatchesCall, Handle: s.scriptWatches},
		{Def: agentcall.MCPWatchStopCall, Handle: s.scriptWatchStop},
	}
}

func (s *Service) Jobs() []integrations.Job {
	return []integrations.Job{
		{Name: "mcp-prune", Every: time.Hour, Run: s.prune},
		{Name: "mcp-idle", Every: time.Minute, Run: s.closeIdle},
		{Name: "mcp-refresh", Every: refreshEvery, Run: s.refreshAll},
		{Name: "mcp-login", Every: refreshLoginsEvery, Run: s.refreshLogins},
		{Name: "mcp-device", Every: deviceEvery, Run: s.watchDevices},
		{Name: "mcp-windows", Every: windowSweep, Run: s.sweepWindows},
		{Name: "mcp-companions", Every: time.Minute, Run: s.keepCompanions},
		{Name: "mcp-watch", Every: watchTick, Run: s.runWatches},
	}
}

func (s *Service) log() *slog.Logger {
	if s.Log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return s.Log
}

// prune drops calls older than keepCallsFor and past the newest keepCalls of each server, and
// the daily counts of days before then.
func (s *Service) prune(ctx context.Context) error {
	if _, err := s.Store.PruneMCPCalls(ctx, time.Now().Add(-keepCallsFor), keepCalls); err != nil {
		return err
	}
	if err := s.Store.PruneMCPCallDays(ctx, s.now().Add(-keepCallsFor).Local().Format(time.DateOnly)); err != nil {
		return err
	}
	if err := s.Store.PruneMCPFiles(ctx, s.now().Add(-agentproto.MCPFileDays*24*time.Hour)); err != nil {
		return err
	}
	return s.Store.PruneMCPWatches(ctx, s.now().Add(-keepWatchesFor))
}

// refreshAll reads every server's list again.
func (s *Service) refreshAll(ctx context.Context) error {
	envs, err := s.Store.Environments(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, env := range envs {
		list, err := s.Store.MCPServers(ctx, env.ID)
		if err != nil {
			return err
		}
		for _, m := range list {
			if m.Status == "off" || m.Status == "installing" {
				continue
			}
			if err := s.refresh(ctx, m.EnvironmentID, m.ID); err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", m.Slug, err))
			}
		}
	}
	return errors.Join(errs...)
}

// failed records that a server can't be reached or refused Studio's credentials.
func (s *Service) failed(ctx context.Context, m store.MCPServer, err error) {
	status := "failed"
	if errors.Is(err, ErrUnauthorized) {
		status = "needs-login"
	}
	note := err.Error()
	if status == "needs-login" && m.Auth == "oauth" {
		note = s.loginRefused(ctx, m, err)
	}
	if m.Status == status && m.StatusNote == note {
		return
	}
	if serr := s.Store.SetMCPServerStatus(context.WithoutCancel(ctx), m.EnvironmentID, m.ID, status, note); serr == nil {
		s.publish(m.EnvironmentID, m.ID)
	}
}

// ready records that a server answered.
func (s *Service) ready(ctx context.Context, m store.MCPServer) {
	if m.Status == "ready" || m.Status == "off" || m.Status == "installing" {
		return
	}
	if err := s.Store.SetMCPServerStatus(ctx, m.EnvironmentID, m.ID, "ready", ""); err == nil {
		s.publish(m.EnvironmentID, m.ID)
	}
}

// Setup is a server as the user sets it up.
type Setup struct {
	EnvironmentID string
	Parsed        Parsed
	Slug, Title   string
	Remote        int
	// Package picks a package of the server.json instead of a remote; nil picks the first one
	// Studio can run when the server.json has no remotes, an npm or PyPI one before a container
	// image.
	Package *int
	// Values are the fields' values; a secret field's value becomes a studio-only secret.
	Values map[string]string
	// SecretIDs name existing secrets for secret fields instead.
	SecretIDs map[string]string
	// Placeholders put a package's secret fields in placeholder mode, by field: the broker VM
	// gets a placeholder, which the gateway swaps for the value in requests to these hosts.
	Placeholders map[string][]string
	AssignAll    bool
	SandboxIDs   []string
	// Source is what it was set up from: custom (the default), template or registry.
	Source string
	// Companions are a package server's companion programs, which its install makes.
	Companions []store.MCPCompanion
	// Extras are settings the server.json doesn't declare: their values are in Values,
	// SecretIDs and Placeholders under their fields, env:<NAME> or header:<Name>.
	Extras []store.MCPExtra
	// SecretFields switch fields of an environment variable or a header between a secret
	// (true) and a plain value (false), whatever the server.json says (switchSecret).
	SecretFields map[string]bool
}

// SecretStore keeps the studio-only secrets of a server's secret fields (secrets.Vault).
type SecretStore interface {
	Create(ctx context.Context, sec store.Secret, value string) (store.Secret, error)
	Update(ctx context.Context, envID, id string, value *string, hosts []string, note string, username *string) (store.Secret, error)
	Delete(ctx context.Context, envID, id string) error
}

// Create sets a server up: it checks the fields, stores secret values as studio-only
// secrets, connects to list the tools, and pins them, read-only ones allowed and the rest at
// review. A server that can't be reached isn't created.
func (s *Service) Create(ctx context.Context, secrets SecretStore, in Setup) (store.MCPServer, error) {
	if in.Slug == "" {
		// One more instance of a server the environment has gets the next free name (names.go).
		slug, title, err := s.freeName(ctx, in.EnvironmentID, in.Parsed.Slug, in.Parsed.Title)
		if err != nil {
			return store.MCPServer{}, err
		}
		in.Slug = slug
		if in.Title == "" {
			in.Title = title
		}
	}
	if !Slug.MatchString(in.Slug) {
		return store.MCPServer{}, invalid("name %q: lower-case letters, digits and dashes, at most 32", in.Slug)
	}
	if in.Slug == "studio" {
		return store.MCPServer{}, invalid("studio is the name of Studio's own MCP server: choose another")
	}
	if slices.Contains(ReservedSlugs, in.Slug) {
		return store.MCPServer{}, invalid("%s is a subcommand of `studio mcp` in the computers: choose another name", in.Slug)
	}
	if in.Title == "" {
		in.Title = in.Parsed.Title
	}
	if in.Title == "" {
		in.Title = in.Slug
	}
	if in.Package != nil || len(in.Parsed.Server.Remotes) == 0 {
		return s.createPackage(ctx, secrets, in)
	}
	if len(in.Placeholders) > 0 {
		return store.MCPServer{}, invalid("placeholder mode is for a package's secret fields: a remote server's secrets never leave Studio")
	}
	if len(in.Companions) > 0 {
		return store.MCPServer{}, invalid("companion programs run next to a package server's processes: a remote server has none")
	}
	if in.Remote < 0 || in.Remote >= len(in.Parsed.Server.Remotes) {
		return store.MCPServer{}, invalid("the server.json has %d remotes", len(in.Parsed.Server.Remotes))
	}
	if err := switchParsed(&in.Parsed, Target(in.Remote), in.SecretFields); err != nil {
		return store.MCPServer{}, err
	}
	r := in.Parsed.Server.Remotes[in.Remote]
	m := store.MCPServer{EnvironmentID: in.EnvironmentID, Slug: in.Slug, Title: in.Title, Source: cmp.Or(in.Source, "custom"), ServerJSON: in.Parsed.ServerJSON,
		Target: Target(in.Remote), FieldValues: map[string]string{}, Secrets: map[string]string{}, Auth: "none", AssignAll: in.AssignAll, Status: "ready",
		Extras: slices.Clone(in.Extras)}
	if err := checkExtras(m, m.Extras); err != nil {
		return store.MCPServer{}, err
	}
	given := map[string]string{}
	for k, v := range in.Parsed.Values {
		given[k] = v
	}
	for k, v := range in.Values {
		given[k] = v
	}
	fields := append(r.Fields(), ExtraFields(m.Extras)...)
	for name, id := range in.SecretIDs {
		i := slices.IndexFunc(fields, func(f SetupField) bool { return f.Name == name })
		if i < 0 || !fields[i].Secret {
			return store.MCPServer{}, invalid("%s is not a secret field", describeField(name))
		}
		if id != "" {
			given[name] = "secret:" + id // stands in for the check of required fields
		}
	}
	values, err := checkFields(fields, given)
	if err != nil {
		return store.MCPServer{}, err
	}
	// The endpoint with the values given, to connect before anything is stored.
	plain := map[string]string{}
	var secretValues [][]byte
	for _, f := range fields {
		v, ok := values[f.Name]
		if !ok {
			continue
		}
		if f.Secret {
			if !IsExtraField(f.Name) {
				m.Auth = "header" // an extra secret goes along with whatever signs in: headerAuth
			}
			if id := in.SecretIDs[f.Name]; id != "" {
				if err := s.fieldSecret(ctx, in.EnvironmentID, f.Name, id); err != nil {
					return store.MCPServer{}, err
				}
				m.Secrets[f.Name] = id
				if v, err = s.Vault.Value(ctx, in.EnvironmentID, id); err != nil {
					return store.MCPServer{}, fmt.Errorf("the secret of field %s: %w", f.Name, err)
				}
			}
			secretValues = append(secretValues, []byte(v))
		} else {
			m.FieldValues[f.Name] = v
		}
		plain[f.Name] = v
	}
	if hasExtraHeader(m, "Authorization") {
		m.Auth = "header"
	}
	u, h, err := resolveServer(r, m.Extras, plain, false)
	if err != nil {
		return store.MCPServer{}, err
	}
	listed, err := s.listEndpoint(ctx, endpoint{Kind: r.Type, URL: u, Headers: h, Secrets: secretValues, envID: in.EnvironmentID})
	if err != nil {
		if out, ok, err := s.createLogin(ctx, secrets, in, m, fields, values, u, err); ok {
			return out, err
		}
		return store.MCPServer{}, setupError(u, err, secretValues)
	}
	tools, err := SetupTools(listed)
	if err != nil {
		return store.MCPServer{}, invalid("%v", err)
	}
	return s.saveNew(ctx, secrets, in, m, fields, values, tools)
}

// saveNew keeps a new server: new secret values go into the vault, studio-only, and are removed
// again if the server isn't stored after all.
func (s *Service) saveNew(ctx context.Context, secrets SecretStore, in Setup, m store.MCPServer, fields []SetupField, values map[string]string,
	tools []store.MCPTool) (store.MCPServer, error) {
	var made []string
	for _, f := range fields {
		if !f.Secret || m.Secrets[f.Name] != "" {
			continue
		}
		v, ok := values[f.Name]
		if !ok {
			continue
		}
		sec, err := secrets.Create(ctx, store.Secret{EnvironmentID: in.EnvironmentID, Name: uniqueSecretName(ctx, s.Store, in.EnvironmentID, secretName(in.Slug, f.Name)), StudioOnly: true,
			Note: secretNote(in.Slug, f.Name)}, v)
		if err != nil {
			s.forget(ctx, secrets, in.EnvironmentID, made)
			return store.MCPServer{}, fmt.Errorf("storing field %s: %w", f.Name, err)
		}
		made = append(made, sec.ID)
		m.Secrets[f.Name] = sec.ID
	}
	var err error
	if m.Companions, made, err = s.keepCompanionValues(ctx, secrets, m, m.Companions, made); err != nil {
		s.forget(ctx, secrets, in.EnvironmentID, made)
		return store.MCPServer{}, err
	}
	created, err := s.Store.CreateMCPServer(ctx, m, tools)
	if err != nil {
		s.forget(ctx, secrets, in.EnvironmentID, made)
		return store.MCPServer{}, err
	}
	if !in.AssignAll {
		if err := s.Store.SetMCPAssignments(ctx, in.EnvironmentID, created.ID, false, in.SandboxIDs); err != nil {
			_ = s.Store.DeleteMCPServer(ctx, in.EnvironmentID, created.ID)
			s.forget(ctx, secrets, in.EnvironmentID, made)
			return store.MCPServer{}, err
		}
	}
	s.publish(in.EnvironmentID, created.ID)
	return created, nil
}

// createPackage sets a package server up: it checks the fields, stores secret values as
// studio-only secrets and the server as installing, and starts the install in its broker VM.
// The install pins the tools once it lists them.
func (s *Service) createPackage(ctx context.Context, secrets SecretStore, in Setup) (store.MCPServer, error) {
	if s.Brokers == nil || s.Guest == nil {
		return store.MCPServer{}, invalid("%v", errNoBrokers)
	}
	i := in.Parsed.defaultPackage()
	if in.Package != nil {
		i = *in.Package
	}
	if i < 0 || i >= len(in.Parsed.Server.Packages) {
		return store.MCPServer{}, invalid("the server.json has %d packages", len(in.Parsed.Server.Packages))
	}
	if err := switchParsed(&in.Parsed, PackageTarget(i), in.SecretFields); err != nil {
		return store.MCPServer{}, err
	}
	p := in.Parsed.Server.Packages[i]
	if err := checkPackage(p); err != nil {
		return store.MCPServer{}, invalid("package %d: %v", i, err)
	}
	if i < len(in.Parsed.Unusable) && in.Parsed.Unusable[i] != "" {
		return store.MCPServer{}, invalid("package %d: %s", i, in.Parsed.Unusable[i])
	}
	install := in.Parsed.install(i)
	m := store.MCPServer{EnvironmentID: in.EnvironmentID, Slug: in.Slug, Title: in.Title, Source: cmp.Or(in.Source, "custom"), ServerJSON: in.Parsed.ServerJSON,
		Target: PackageTarget(i), FieldValues: map[string]string{}, Secrets: map[string]string{}, PlaceholderHosts: map[string][]string{},
		Placeholders: map[string]string{}, Auth: "none", AssignAll: in.AssignAll, Status: "installing", StatusNote: "Waiting to install",
		Install: &install, Extras: slices.Clone(in.Extras)}
	if err := checkExtras(m, m.Extras); err != nil {
		return store.MCPServer{}, err
	}
	fields := append(p.Fields(), ExtraFields(m.Extras)...)
	given := maps.Clone(in.Parsed.Values)
	if given == nil {
		given = map[string]string{}
	}
	maps.Copy(given, in.Values)
	for name, id := range in.SecretIDs {
		f, ok := findField(fields, name)
		if !ok || !f.Secret {
			return store.MCPServer{}, invalid("%s is not a secret field", describeField(name))
		}
		if id != "" {
			given[name] = "secret:" + id // stands in for the check of required fields
		}
	}
	values, err := checkFields(fields, given)
	if err != nil {
		return store.MCPServer{}, err
	}
	if err := setPlaceholders(&m, fields, in.Placeholders); err != nil {
		return store.MCPServer{}, err
	}
	if m.Companions, err = s.checkCompanions(ctx, m, in.Companions); err != nil {
		return store.MCPServer{}, err
	}
	for _, f := range fields {
		v, ok := values[f.Name]
		if !ok {
			continue
		}
		if !f.Secret {
			m.FieldValues[f.Name] = v
			continue
		}
		if id := in.SecretIDs[f.Name]; id != "" {
			if err := s.fieldSecret(ctx, in.EnvironmentID, f.Name, id); err != nil {
				return store.MCPServer{}, err
			}
			m.Secrets[f.Name] = id
		}
	}
	created, err := s.saveNew(ctx, secrets, in, m, fields, values, nil)
	if err != nil {
		return created, err
	}
	if err := s.startInstall(created); err != nil {
		return created, err
	}
	return created, nil
}

// defaultPackage is the package a setup takes when it names none: the first Studio can run, an
// npm or PyPI one before a container image, which takes a bigger VM.
func (p Parsed) defaultPackage() int {
	image := -1
	for i, pkg := range p.Server.Packages {
		switch {
		case i < len(p.Unusable) && p.Unusable[i] != "":
		case pkg.RegistryType != agentproto.RegistryOCI:
			return i
		case image < 0:
			image = i
		}
	}
	return max(image, 0)
}

// setPlaceholders puts secret fields of a package server in placeholder mode, or back in value
// mode with no hosts. A field keeps its placeholder while it stays in placeholder mode.
func setPlaceholders(m *store.MCPServer, fields []SetupField, hosts map[string][]string) error {
	for _, name := range slices.Sorted(maps.Keys(hosts)) {
		f, ok := findField(fields, name)
		if !ok && IsExtraField(name) {
			return invalid("the server has no %s", describeField(name))
		}
		if !ok {
			return invalid("the server has no field %s", name)
		}
		if !f.Secret {
			return invalid("%s isn't secret: only a secret field takes a placeholder", describeField(name))
		}
		if len(hosts[name]) == 0 {
			delete(m.PlaceholderHosts, name)
			delete(m.Placeholders, name)
			continue
		}
		hs, err := vault.Hosts(hosts[name])
		if err != nil {
			return invalid("%s: %v", describeField(name), err)
		}
		m.PlaceholderHosts[name] = hs
		if m.Placeholders[name] == "" {
			m.Placeholders[name] = vault.NewPlaceholder()
		}
	}
	return nil
}

func findField(fields []SetupField, name string) (SetupField, bool) {
	i := slices.IndexFunc(fields, func(f SetupField) bool { return f.Name == name })
	if i < 0 {
		return SetupField{}, false
	}
	return fields[i], true
}

func (s *Service) forget(ctx context.Context, secrets SecretStore, envID string, ids []string) {
	for _, id := range ids {
		if err := secrets.Delete(context.WithoutCancel(ctx), envID, id); err != nil {
			s.log().Warn("removing a secret of an MCP server not set up", "secret", id, "err", err)
		}
	}
}

// secretName is the name of a field's studio-only secret: MCP_<SLUG>_<FIELD>, upper case.
func secretName(slug, field string) string {
	b := []byte("MCP_" + slug + "_" + field)
	for i, c := range b {
		switch {
		case c >= 'a' && c <= 'z':
			b[i] = c - 'a' + 'A'
		case c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		default:
			b[i] = '_'
		}
	}
	if len(b) > 64 {
		b = b[:64]
	}
	return string(b)
}

// Test connects to a server and lists its tools, comparing them with the pinned ones as a
// session would: a difference raises the mcp.tools card.
func (s *Service) Test(ctx context.Context, m store.MCPServer) (TestResult, error) {
	start := time.Now()
	if s.Installing(m.ID) {
		return TestResult{Error: ErrInstalling.Error()}, nil
	}
	listed, err := s.listUpstream(ctx, m)
	if err != nil {
		s.failed(ctx, m, err)
		return TestResult{OK: false, Error: err.Error(), Login: m.Auth == "oauth" && errors.Is(err, ErrUnauthorized), Ms: time.Since(start).Milliseconds()}, nil
	}
	s.ready(ctx, m)
	changed, err := s.Sync(ctx, m, listed)
	if err != nil {
		return TestResult{}, err
	}
	names := make([]string, len(listed))
	for i, t := range listed {
		names[i] = t.Name
	}
	return TestResult{OK: true, Tools: names, Changed: changed, Ms: time.Since(start).Milliseconds()}, nil
}

// TestResult is what POST /mcp/{id}/test answers.
type TestResult struct {
	OK      bool     `json:"ok"`
	Error   string   `json:"error,omitempty" doc:"Why Studio couldn't connect or list the tools"`
	Tools   []string `json:"tools,omitempty" doc:"The tools the server lists"`
	Changed bool     `json:"changed,omitempty" doc:"The list differs from the pinned one: an mcp.tools card shows how"`
	Login   bool     `json:"login,omitempty" doc:"The server wants a sign-in: Sign in on its page"`
	Ms      int64    `json:"ms"`
}

// Changed closes a server's sessions after its setup changed or it was deleted, and tells
// open tabs and its computers.
func (s *Service) Changed(envID, mcpID string) {
	s.closeServer(mcpID)
	s.publish(envID, mcpID)
	// A watch whose computer lost the server, or whose tool went off or to Review, ends.
	s.watches.wg.Go(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		s.sweepWatches(ctx, envID, mcpID)
	})
}

// ReadCall decodes an mcp.call approval for the inbox.
func ReadCall(a store.Approval) (*CallPayload, error) {
	var p CallPayload
	if err := json.Unmarshal(a.Payload, &p); err != nil {
		return nil, err
	}
	return &p, nil
}

// ReadTools decodes an mcp.tools approval for the inbox.
func ReadTools(a store.Approval) (*ToolsPayload, error) {
	var p ToolsPayload
	if err := json.Unmarshal(a.Payload, &p); err != nil {
		return nil, err
	}
	return &p, nil
}
