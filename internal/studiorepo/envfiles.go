package studiorepo

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/go-git/go-git/v5/plumbing/object"
	"go.yaml.in/yaml/v3"

	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// The environment repository's file formats: each file is strict YAML (a key Studio doesn't
// know is refused), written by Studio with a header that says what it holds, and read back by
// the checks and by what Studio applies when it lands (internal/envrepo).

// EnvNetwork is network/settings.yaml.
type EnvNetwork struct {
	Level         string   `yaml:"level"`
	Unknown       string   `yaml:"unknown"`
	BlockTrackers bool     `yaml:"block-trackers"`
	CuratedOff    []string `yaml:"curated-off,flow,omitempty"`
}

// EnvPrivateHost is an entry of the local network list.
type EnvPrivateHost struct {
	Host  string `yaml:"host"`
	Ports []int  `yaml:"ports,flow,omitempty"`
}

// EnvPrivateHosts is network/private-hosts.yaml.
type EnvPrivateHosts struct {
	Hosts     []EnvPrivateHost `yaml:"hosts"`
	HostPorts []int            `yaml:"host-ports,flow"`
}

// Computers are the computers an MCP server is given to: all of the environment's, present and
// future, or those named.
type Computers struct {
	All   bool
	Names []string
}

// MarshalYAML writes all, or the names.
func (c Computers) MarshalYAML() (any, error) {
	if c.All {
		return "all", nil
	}
	if c.Names == nil {
		return []string{}, nil
	}
	return c.Names, nil
}

// UnmarshalYAML reads all, or a list of names.
func (c *Computers) UnmarshalYAML(n *yaml.Node) error {
	switch n.Kind {
	case yaml.ScalarNode:
		if n.Value != "all" {
			return fmt.Errorf("line %d: computers is all, or a list of the computers' names", n.Line)
		}
		c.All = true
		return nil
	case yaml.SequenceNode:
		return n.Decode(&c.Names)
	}
	return fmt.Errorf("line %d: computers is all, or a list of the computers' names", n.Line)
}

// EnvTool is a tool's settings in an MCP server's file.
type EnvTool struct {
	Policy      string `yaml:"policy,omitempty"`
	Note        string `yaml:"note,omitempty"`
	TreatAsRead bool   `yaml:"treat-as-read,omitempty"`
}

// EnvLimits are an MCP server's own rate limits; 0 is the default.
type EnvLimits struct {
	Reads  int `yaml:"reads,omitempty"`
	Writes int `yaml:"writes,omitempty"`
	Day    int `yaml:"day,omitempty"`
}

// EnvMCP is mcp/<slug>.yaml: an MCP server.
type EnvMCP struct {
	Title string `yaml:"title,omitempty"`
	// Source, Target and Server are what it was set up from: server.json as YAML, and which of
	// its remotes or packages Studio runs.
	Source string `yaml:"source,omitempty"`
	Target string `yaml:"target,omitempty"`
	Server any    `yaml:"server,omitempty"`
	// Fields are the values of its fields that aren't secret; Secrets the secret each secret
	// field takes its value from, by the secret's name in secrets.yaml.
	Fields       map[string]string   `yaml:"fields,omitempty"`
	Secrets      map[string]string   `yaml:"secrets,omitempty"`
	Placeholders map[string][]string `yaml:"placeholders,omitempty"`
	Computers    Computers           `yaml:"computers"`
	Off          bool                `yaml:"off,omitempty"`
	Scripting    bool                `yaml:"scripting,omitempty"`
	Limits       EnvLimits           `yaml:"limits,omitempty"`
	StopIdle     int                 `yaml:"stop-idle-minutes,omitempty"`
	Tools        map[string]EnvTool  `yaml:"tools,omitempty"`
	// Extras are settings its server.json doesn't declare; their values are in Fields or Secrets
	// under env:<NAME> or header:<Name>. Companions run next to a package server's processes.
	Extras     []EnvExtra     `yaml:"extras,omitempty"`
	Companions []EnvCompanion `yaml:"companions,omitempty"`
}

// EnvExtra is an environment variable of a package server, or a header of a remote one, which
// its server.json doesn't declare.
type EnvExtra struct {
	Env    string `yaml:"env,omitempty"`
	Header string `yaml:"header,omitempty"`
	Secret bool   `yaml:"secret,omitempty"`
}

// Field is the name of the field that holds the setting's value.
func (e EnvExtra) Field() string {
	if e.Header != "" {
		return store.MCPExtra{Kind: store.MCPExtraHeader, Name: e.Header}.Field()
	}
	return store.MCPExtra{Kind: store.MCPExtraEnv, Name: e.Env}.Field()
}

// EnvCompanion is a program that runs next to a package server's processes: another program of
// its package, or a download.
type EnvCompanion struct {
	Name        string   `yaml:"name"`
	Program     string   `yaml:"program,omitempty"`
	URL         string   `yaml:"url,omitempty"`
	SHA256      string   `yaml:"sha256,omitempty"`
	ChecksumURL string   `yaml:"checksum-url,omitempty"`
	Path        string   `yaml:"path,omitempty"`
	Args        []string `yaml:"args,omitempty"`
	// Env are its variables' values; Secrets the secret a variable takes its value from, by
	// name.
	Env     map[string]string `yaml:"env,omitempty"`
	Secrets map[string]string `yaml:"secrets,omitempty"`
	// Ready is the port it listens on once it is ready, ReadyTimeout the seconds to wait for it.
	Ready        int `yaml:"ready-port,omitempty"`
	ReadyTimeout int `yaml:"ready-timeout,omitempty"`
	// KeepRunning keeps the server's VM running for it.
	KeepRunning bool `yaml:"keep-running,omitempty"`
}

// what says where the companion's program comes from.
func (c EnvCompanion) what() string {
	if c.URL != "" {
		return "downloaded from " + c.URL
	}
	return "the package's program " + c.Program
}

// SetInStudio stands for a secret Studio keeps for one field or variable itself: it has no name
// a file could give.
const SetInStudio = "(set in Studio)"

// FillEnvMCP is an MCP server's file as main has it with the extras and companions of export
// added at its end, for a file older than those keys; nil when there is nothing to add.
func FillEnvMCP(p string, main, export []byte) []byte {
	m, ds := ParseEnvMCP(p, main)
	x, dx := ParseEnvMCP(p, export)
	if Errors(ds) > 0 || Errors(dx) > 0 || len(m.Extras) > 0 || len(m.Companions) > 0 || len(x.Extras) == 0 && len(x.Companions) == 0 {
		return nil
	}
	var b bytes.Buffer
	b.Write(bytes.TrimRight(main, "\n"))
	b.WriteString("\n")
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if enc.Encode(struct {
		Extras     []EnvExtra     `yaml:"extras,omitempty"`
		Companions []EnvCompanion `yaml:"companions,omitempty"`
	}{x.Extras, x.Companions}) != nil {
		return nil
	}
	_ = enc.Close()
	if _, ds := ParseEnvMCP(p, b.Bytes()); Errors(ds) > 0 {
		return nil
	}
	return b.Bytes()
}

// ServerJSON is the server.json the file sets the server up from, as JSON; nil without one.
func (m EnvMCP) ServerJSON() json.RawMessage {
	if m.Server == nil {
		return nil
	}
	b, err := json.Marshal(jsonable(m.Server))
	if err != nil {
		return nil
	}
	return b
}

// jsonable turns what YAML decoded into what encoding/json writes: maps keyed by strings.
func jsonable(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, v := range x {
			out[k] = jsonable(v)
		}
		return out
	case map[any]any:
		out := make(map[string]any, len(x))
		for k, v := range x {
			out[fmt.Sprint(k)] = jsonable(v)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, v := range x {
			out[i] = jsonable(v)
		}
		return out
	}
	return v
}

// EnvForge is a forge of forges.yaml.
type EnvForge struct {
	Name     string `yaml:"name"`
	Kind     string `yaml:"kind"`
	URL      string `yaml:"url"`
	Username string `yaml:"username,omitempty"`
	// Auth is how Studio signs in: agent or key for ssh, none for local, token for the others.
	Auth    string `yaml:"auth,omitempty"`
	APIKind string `yaml:"api-kind,omitempty"`
	APIURL  string `yaml:"api-url,omitempty"`
}

// EnvForges is forges.yaml.
type EnvForges struct {
	Forges []EnvForge `yaml:"forges"`
}

// EnvSecret is a secret of secrets.yaml: its name, never its value.
type EnvSecret struct {
	Name string `yaml:"name"`
	// Hosts are where the value may be sent; Teammates whom it is for, none for every computer.
	Hosts     []string `yaml:"hosts,flow,omitempty"`
	Teammates []string `yaml:"teammates,flow,omitempty"`
	Kind      string   `yaml:"kind,omitempty"`
	Note      string   `yaml:"note,omitempty"`
}

// EnvGrant is a lasting grant of a secret's credentials to a teammate's computers.
type EnvGrant struct {
	Secret   string `yaml:"secret"`
	Teammate string `yaml:"teammate"`
}

// EnvSecrets is secrets.yaml.
type EnvSecrets struct {
	Secrets []EnvSecret `yaml:"secrets"`
	Grants  []EnvGrant  `yaml:"grants,omitempty"`
}

// EnvNotify is notify.yaml.
type EnvNotify struct {
	// Server is an MCP server's slug, Tool its tool; neither tells nobody.
	Server    string         `yaml:"server,omitempty"`
	Tool      string         `yaml:"tool,omitempty"`
	Arguments map[string]any `yaml:"arguments,omitempty"`
	What      string         `yaml:"what,omitempty"`
}

// ArgumentsJSON is the arguments as JSON, nil without them.
func (n EnvNotify) ArgumentsJSON() json.RawMessage {
	if len(n.Arguments) == 0 {
		return nil
	}
	b, _ := json.Marshal(jsonable(map[string]any(n.Arguments)))
	return b
}

// --- headers and format -------------------------------------------------------------------

var envHeaders = map[string]string{
	EnvNetworkFile: "# The environment's network. level is locked, guarded, assisted or open. unknown is ask, which holds\n" +
		"# a request nothing answers and asks you, or deny, which fails it at once. curated-off lists curated\n" +
		"# entries turned off.\n",
	EnvRulesFile: "# The environment's lasting network rules, for every computer. action is allow (left out) or deny;\n" +
		"# ports and port-ranges (8000-8100) left out cover any port; method and path (a prefix ending in *)\n" +
		"# narrow a rule to some requests.\n",
	EnvPrivateHostsFile: "# The local network list: hosts on the LAN or behind a VPN the computers may reach (ports left out\n" +
		"# are 80 and 443), and the ports of this computer open to them as host.studio.internal.\n",
	EnvForgesFile: "# The git forges. Tokens and keys stay in Studio: a new forge that needs one is set up in Studio.\n",
	EnvSecretsFile: "# The secrets' names, never their values: Studio keeps those sealed. hosts are where a value may be\n" +
		"# sent; teammates whom it is for (none: every computer). A new name takes its value in Studio.\n",
	EnvNotifyFile: "# Where Studio also tells you that something needs you: an MCP server's tool, called with these\n" +
		"# arguments ({text} and {link} filled in). what: needs, proposals or finished.\n",
	EnvPricingFile: "# The prices of the models Studio calls itself (memory, the network reviewer, Lead), in US dollars\n" +
		"# per million tokens. A model listed here takes this price instead of Studio's own; one Studio knows\n" +
		"# no price for is capped by calls until it has one. Subscriptions are capped by calls whatever it says.\n",
}

const envMCPHeader = "# An MCP server. A secret field names a secret of secrets.yaml, never its value. A tool not listed\n" +
	"# under tools keeps the policy it was pinned with. computers: all, or the computers' names.\n"

// FormatEnv writes v, one of the file's types, with p's header.
func FormatEnv(p string, v any) []byte {
	var b bytes.Buffer
	if h, ok := envHeaders[p]; ok {
		b.WriteString(h)
	} else if MCPSlugOf(p) != "" {
		b.WriteString(envMCPHeader)
	}
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	_ = enc.Encode(v)
	_ = enc.Close()
	return b.Bytes()
}

// FormatEnvRules writes network/rules.yaml of the environment.
func FormatEnvRules(rules []Rule) []byte {
	if rules == nil {
		rules = []Rule{}
	}
	return FormatEnv(EnvRulesFile, RulesDoc{Rules: rules})
}

// --- parse and check ----------------------------------------------------------------------

// decodeStrict decodes b into v, refusing keys v doesn't have.
func decodeStrict(p string, b []byte, v any) []Diagnostic {
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(v); err != nil && !errors.Is(err, io.EOF) {
		return yamlProblems(p, err)
	}
	return nil
}

// valueKeys are keys that would hold a secret's value: secrets.yaml never takes them.
var valueKeys = []string{"value", "values", "password", "token", "secret", "key", "private-key", "api-key"}

// secretValueKeys finds keys of b that would hold a secret's value, with their lines.
func secretValueKeys(b []byte) []int {
	var doc yaml.Node
	if yaml.Unmarshal(b, &doc) != nil {
		return nil
	}
	var out []int
	var top *yaml.Node
	if len(doc.Content) > 0 {
		top = doc.Content[0]
	}
	var walk func(n *yaml.Node)
	walk = func(n *yaml.Node) {
		if n.Kind == yaml.MappingNode {
			for i := 0; i+1 < len(n.Content); i += 2 {
				k := strings.ToLower(n.Content[i].Value)
				if n == top && k == "grants" {
					continue // a grant names its secret under secret:, which is a name
				}
				if slices.Contains(valueKeys, k) {
					out = append(out, n.Content[i].Line)
				}
				walk(n.Content[i+1])
			}
			return
		}
		for _, c := range n.Content {
			walk(c)
		}
	}
	walk(&doc)
	return out
}

// ParseEnvNetwork reads network/settings.yaml.
func ParseEnvNetwork(b []byte) (EnvNetwork, []Diagnostic) {
	var n EnvNetwork
	if ds := decodeStrict(EnvNetworkFile, b, &n); ds != nil {
		return n, ds
	}
	var out []Diagnostic
	bad := func(key, msg string) {
		out = append(out, Diagnostic{Path: EnvNetworkFile, Line: keyLine(b, key), Severity: Error, Code: CodeYAML, Message: msg})
	}
	if !slices.Contains(Levels, n.Level) {
		bad("level", fmt.Sprintf("level %q: one of locked, guarded, assisted, open", n.Level))
	}
	if n.Unknown != store.UnknownAsk && n.Unknown != store.UnknownDeny {
		bad("unknown", fmt.Sprintf("unknown %q: ask or deny", n.Unknown))
	}
	for _, id := range n.CuratedOff {
		if strings.TrimSpace(id) == "" || len(id) > 100 {
			bad("curated-off", "curated-off lists the IDs of curated entries")
			break
		}
	}
	return n, out
}

// Levels are the network's levels, from the strictest.
var Levels = []string{store.LevelLocked, store.LevelGuarded, store.LevelAssisted, store.LevelOpen}

// ParseEnvRules reads the environment's network/rules.yaml.
func ParseEnvRules(b []byte) ([]Rule, []Diagnostic) {
	return parseRulesAt(EnvRulesFile, b)
}

// ParseEnvPrivateHosts reads network/private-hosts.yaml.
func ParseEnvPrivateHosts(b []byte) (EnvPrivateHosts, []Diagnostic) {
	var h EnvPrivateHosts
	if ds := decodeStrict(EnvPrivateHostsFile, b, &h); ds != nil {
		return h, ds
	}
	var out []Diagnostic
	bad := func(msg string) {
		out = append(out, Diagnostic{Path: EnvPrivateHostsFile, Severity: Error, Code: CodeYAML, Message: msg})
	}
	if len(h.Hosts) > 64 {
		bad("at most 64 hosts")
	}
	for i, e := range h.Hosts {
		if strings.TrimSpace(e.Host) == "" || len(e.Host) > 253 {
			bad(fmt.Sprintf("host %d: a host name, a wildcard, a private address or a range of them", i+1))
		}
		for _, p := range e.Ports {
			if p < 1 || p > 65535 {
				bad(fmt.Sprintf("host %d (%s): port %d is not between 1 and 65535", i+1, e.Host, p))
			}
		}
	}
	if len(h.HostPorts) > 64 {
		bad("at most 64 host ports")
	}
	for _, p := range h.HostPorts {
		if p < 1 || p > 65535 {
			bad(fmt.Sprintf("host port %d is not between 1 and 65535", p))
		}
	}
	return h, out
}

// MCP tool policies a file takes.
var envPolicies = []string{store.MCPAllow, store.MCPReview, store.MCPOff}

// ParseEnvMCP reads mcp/<slug>.yaml at p.
func ParseEnvMCP(p string, b []byte) (EnvMCP, []Diagnostic) {
	var m EnvMCP
	if ds := decodeStrict(p, b, &m); ds != nil {
		return m, ds
	}
	var out []Diagnostic
	bad := func(key, msg string) {
		out = append(out, Diagnostic{Path: p, Line: keyLine(b, key), Severity: Error, Code: CodeYAML, Message: msg})
	}
	slug := MCPSlugOf(p)
	if slug != "" && !mcpSlug(slug) {
		out = append(out, Diagnostic{Path: p, Severity: Error, Code: CodeLayout, Message: "a server's file is named by its slug: lower-case letters, digits and dashes, at most 32"})
	}
	if len(m.Title) > 200 {
		bad("title", "a title is at most 200 characters")
	}
	if m.Source != "" && !slices.Contains([]string{"custom", "template", "registry"}, m.Source) {
		bad("source", "source is custom, template or registry")
	}
	if m.Target != "" && !validTarget(m.Target) {
		bad("target", "target is remote:<n> or package:<n>, which of server's remotes or packages Studio runs")
	}
	secretFields := map[string]bool{}
	if m.Server != nil {
		if _, ok := jsonable(m.Server).(map[string]any); !ok {
			bad("server", "server is the server.json it was set up from, a mapping")
		} else {
			for _, f := range SecretFields(m.ServerJSON()) {
				secretFields[f] = true
			}
		}
	}
	extras := map[string]bool{}
	for _, e := range m.Extras {
		switch f := e.Field(); {
		case (e.Env == "") == (e.Header == ""):
			bad("extras", "extras: each is env: <NAME>, a variable of a package server, or header: <Name>, a header of a remote one")
		case extras[f]:
			bad("extras", fmt.Sprintf("extras: %s is there twice", f))
		default:
			extras[f], secretFields[f] = true, e.Secret
		}
	}
	companions := map[string]bool{}
	for _, c := range m.Companions {
		if !mcpSlug(c.Name) || companions[c.Name] {
			bad("companions", fmt.Sprintf("companions: %q: each has a name of its own, lower-case letters, digits and dashes, at most 32", c.Name))
			continue
		}
		companions[c.Name] = true
		if (c.Program == "") == (c.URL == "") {
			bad("companions", fmt.Sprintf("companion %s: give program, another program of the server's package, or url, a download", c.Name))
		}
		if c.SHA256 != "" && c.ChecksumURL != "" {
			bad("companions", fmt.Sprintf("companion %s: give sha256 or checksum-url, not both", c.Name))
		}
		for v, name := range c.Secrets {
			if _, both := c.Env[v]; both || strings.TrimSpace(name) == "" || len(name) > 64 {
				bad("companions", fmt.Sprintf("companion %s: %s names a secret of secrets.yaml under secrets, or has its value under env, not both", c.Name, v))
			}
		}
	}
	for f := range m.Fields {
		if secretFields[f] || strings.HasPrefix(f, "secret:") {
			bad(f, fmt.Sprintf("field %s is secret: its value never goes in a repository. Name a secret of secrets.yaml under secrets instead", f))
		}
	}
	for f, name := range m.Secrets {
		if strings.TrimSpace(name) == "" || len(name) > 64 {
			bad("secrets", fmt.Sprintf("secrets: %s names a secret of secrets.yaml by its name", f))
		}
	}
	for f, hosts := range m.Placeholders {
		if _, ok := m.Secrets[f]; !ok {
			bad("placeholders", fmt.Sprintf("placeholders: %s is not a secret field of secrets", f))
		}
		if len(hosts) == 0 {
			bad("placeholders", fmt.Sprintf("placeholders: %s lists the hosts the server sends the value to", f))
		}
	}
	if !m.Computers.All {
		for _, n := range m.Computers.Names {
			if strings.TrimSpace(n) == "" {
				bad("computers", "computers: all, or the computers' names")
			}
		}
	}
	if m.Limits.Reads < 0 || m.Limits.Writes < 0 || m.Limits.Day < 0 || m.Limits.Reads > 10000 || m.Limits.Writes > 10000 || m.Limits.Day > 1000000 {
		bad("limits", "limits: reads and writes a minute at most 10000, day at most 1000000")
	}
	if m.StopIdle < -1 || m.StopIdle > 1440 {
		bad("stop-idle-minutes", "stop-idle-minutes is -1 (never), 0 (the default) or up to 1440")
	}
	for _, name := range slices.Sorted(maps.Keys(m.Tools)) {
		t := m.Tools[name]
		if t.Policy != "" && !slices.Contains(envPolicies, t.Policy) {
			bad(name, fmt.Sprintf("tool %s: policy is allow, review or off", name))
		}
		if len([]rune(t.Note)) > 300 {
			bad(name, fmt.Sprintf("tool %s: a note is at most 300 characters", name))
		}
	}
	return m, out
}

// mcpSlug is a server's slug: lower-case letters, digits and dashes.
func mcpSlug(s string) bool {
	if s == "" || len(s) > 32 || s[0] == '-' {
		return false
	}
	for _, r := range s {
		if ok := r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-'; !ok {
			return false
		}
	}
	return true
}

func validTarget(t string) bool {
	kind, n, ok := strings.Cut(t, ":")
	if !ok || (kind != "remote" && kind != "package") {
		return false
	}
	i, err := strconv.Atoi(n)
	return err == nil && i >= 0 && i < 100
}

// SecretFields are the names of the fields a server.json marks secret: headers, environment
// variables, arguments and variables with isSecret.
func SecretFields(server json.RawMessage) []string {
	var doc any
	if json.Unmarshal(server, &doc) != nil {
		return nil
	}
	var out []string
	var walk func(v any, key string)
	walk = func(v any, key string) {
		switch x := v.(type) {
		case map[string]any:
			if s, _ := x["isSecret"].(bool); s {
				name, _ := x["name"].(string)
				if name == "" {
					name = key
				}
				if name != "" && !slices.Contains(out, name) {
					out = append(out, name)
				}
			}
			for k, c := range x {
				walk(c, k)
			}
		case []any:
			for _, c := range x {
				walk(c, "")
			}
		}
	}
	walk(doc, "")
	slices.Sort(out)
	return out
}

// Forge kinds and auths a file takes.
var (
	envForgeKinds = []string{"forgejo", "github", "gitlab", "https", "ssh", "local"}
	envForgeAuths = []string{"agent", "key", "none", "token"}
)

// ParseEnvForges reads forges.yaml.
func ParseEnvForges(b []byte) (EnvForges, []Diagnostic) {
	var f EnvForges
	if ds := decodeStrict(EnvForgesFile, b, &f); ds != nil {
		return f, ds
	}
	var out []Diagnostic
	seen := map[string]bool{}
	for i, x := range f.Forges {
		bad := func(msg string) {
			out = append(out, Diagnostic{Path: EnvForgesFile, Severity: Error, Code: CodeYAML, Message: fmt.Sprintf("forge %d (%s): %s", i+1, x.Name, msg)})
		}
		switch {
		case x.Name == "" || len(x.Name) > 64:
			bad("a forge has a name, the URL segment computers use")
		case seen[x.Name]:
			bad("a second forge of that name")
		case x.Name == "studio":
			bad("studio is the name of the teammates' Studio repositories")
		}
		seen[x.Name] = true
		if !slices.Contains(envForgeKinds, x.Kind) {
			bad("kind is forgejo, github, gitlab, https, ssh or local")
		}
		if x.URL == "" {
			bad("url is the forge's address, or a folder on this computer for kind local")
		}
		if x.Auth != "" && !slices.Contains(envForgeAuths, x.Auth) {
			bad("auth is agent, key, none or token")
		}
	}
	return f, out
}

// ParseEnvSecrets reads secrets.yaml. A key that would hold a value is refused first.
func ParseEnvSecrets(b []byte) (EnvSecrets, []Diagnostic) {
	var s EnvSecrets
	if lines := secretValueKeys(b); len(lines) > 0 {
		var out []Diagnostic
		for _, l := range lines {
			out = append(out, Diagnostic{Path: EnvSecretsFile, Line: l, Severity: Error, Code: CodeSecret,
				Message: "a secret's value never goes in a repository: secrets.yaml holds names, hosts and whom each is for. Add the value in Studio → Secrets"})
		}
		return s, out
	}
	if ds := decodeStrict(EnvSecretsFile, b, &s); ds != nil {
		return s, ds
	}
	var out []Diagnostic
	seen := map[string]bool{}
	for i, x := range s.Secrets {
		bad := func(msg string) {
			out = append(out, Diagnostic{Path: EnvSecretsFile, Severity: Error, Code: CodeYAML, Message: fmt.Sprintf("secret %d (%s): %s", i+1, x.Name, msg)})
		}
		switch {
		case !secretName(x.Name):
			bad("a name is what computers see as a variable: letters, digits and underscores, at most 64")
		case seen[x.Name]:
			bad("a second secret of that name")
		}
		seen[x.Name] = true
		if len(x.Hosts) > 32 {
			bad("at most 32 hosts")
		}
		if len([]rune(x.Note)) > 500 {
			bad("a note is at most 500 characters")
		}
	}
	for i, g := range s.Grants {
		if !seen[g.Secret] || g.Teammate == "" {
			out = append(out, Diagnostic{Path: EnvSecretsFile, Severity: Error, Code: CodeYAML,
				Message: fmt.Sprintf("grant %d: secret names a secret of this file, teammate a teammate", i+1)})
		}
	}
	return s, out
}

func secretName(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for _, r := range s {
		if ok := r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_'; !ok {
			return false
		}
	}
	return true
}

// ParseEnvNotify reads notify.yaml.
func ParseEnvNotify(b []byte) (EnvNotify, []Diagnostic) {
	var n EnvNotify
	if ds := decodeStrict(EnvNotifyFile, b, &n); ds != nil {
		return n, ds
	}
	var out []Diagnostic
	if (n.Server == "") != (n.Tool == "") {
		out = append(out, Diagnostic{Path: EnvNotifyFile, Severity: Error, Code: CodeYAML, Message: "server and tool go together; leave both out to tell nobody elsewhere"})
	}
	if n.What != "" && !slices.Contains([]string{"needs", "proposals", "finished"}, n.What) {
		out = append(out, Diagnostic{Path: EnvNotifyFile, Line: keyLine(b, "what"), Severity: Error, Code: CodeYAML, Message: "what is needs, proposals or finished"})
	}
	if n.Server != "" && !strings.Contains(string(n.ArgumentsJSON()), "{text}") {
		out = append(out, Diagnostic{Path: EnvNotifyFile, Line: keyLine(b, "arguments"), Severity: Error, Code: CodeYAML, Message: "arguments say {text} somewhere, where the message goes"})
	}
	return n, out
}

// checkEnvFile checks a file of the environment repository by its type.
func checkEnvFile(_ Input, ch Change) []Diagnostic {
	_, ds := ParseEnvFile(ch.Path, ch.New)
	return ds
}

// ParseEnvFile reads any file of the environment that Studio applies.
func ParseEnvFile(p string, b []byte) (any, []Diagnostic) {
	switch p {
	case EnvNetworkFile:
		return ParseEnvNetwork(b)
	case EnvRulesFile:
		return ParseEnvRules(b)
	case EnvPrivateHostsFile:
		return ParseEnvPrivateHosts(b)
	case EnvForgesFile:
		return ParseEnvForges(b)
	case EnvSecretsFile:
		return ParseEnvSecrets(b)
	case EnvNotifyFile:
		return ParseEnvNotify(b)
	}
	if MCPSlugOf(p) != "" {
		return ParseEnvMCP(p, b)
	}
	switch _, file := TemplateFile(p); file {
	case EnvTemplateSpec:
		return ParseEnvTemplateSpec(p, b)
	case EnvTemplateSetup:
		return ParseEnvTemplateSetup(p, b)
	}
	if p == EnvPricingFile {
		return ParseEnvPricing(b)
	}
	return nil, nil
}

// envMCPCopy is a teammate's copy of an MCP server's file: its title and its tools. How the
// server is set up (server.json, fields, secrets, placeholders, computers, limits) is the
// user's, and its field values may be anything a person pasted: no copy carries them.
type envMCPCopy struct {
	Title string             `yaml:"title,omitempty"`
	Tools map[string]EnvTool `yaml:"tools,omitempty"`
}

// EnvMCPCopy is the copy a teammate gets of the MCP server's file b, or of a copy: its title and
// tools, comments aside.
func EnvMCPCopy(b []byte) ([]byte, error) {
	var c envMCPCopy
	if err := yaml.Unmarshal(b, &c); err != nil {
		return nil, err
	}
	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	if err := enc.Encode(c); err != nil {
		return nil, err
	}
	_ = enc.Close()
	return out.Bytes(), nil
}

// MergeEnvMCPCopy is the MCP server's file p, now env, with the tools of a teammate's copy:
// the only part of the file a copy proposes.
func MergeEnvMCPCopy(p string, env, copy []byte) ([]byte, []Diagnostic) {
	var c envMCPCopy
	if ds := decodeStrict(p, copy, &c); ds != nil {
		return nil, ds
	}
	m, ds := ParseEnvMCP(p, env)
	if Errors(ds) > 0 {
		return nil, ds
	}
	m.Tools = c.Tools
	return FormatEnv(p, m), nil
}

// checkProposedMCP checks a teammate's proposed change to its copy of an MCP server's file: its
// tools alone, as the environment's file has them. A new server is a request (`studio mcp
// request`), not a file.
func checkProposedMCP(ch Change) []Diagnostic {
	bad := func(code, msg string) []Diagnostic {
		return []Diagnostic{{Path: ch.Path, Severity: Error, Code: code, Message: msg}}
	}
	if ch.Old == nil {
		return bad(CodeLayout, "a copy proposes a change to a server your computers have; ask for a new MCP server with `studio mcp request`")
	}
	var c envMCPCopy
	if ds := decodeStrict(ch.Path, ch.New, &c); ds != nil {
		return append(bad(CodeGated, "a copy proposes its tools' policies and notes: how the server is set up, its fields and computers are the user's, in Studio"), ds...)
	}
	var o envMCPCopy
	if yaml.Unmarshal(ch.Old, &o) == nil && o.Title != c.Title {
		return bad(CodeGated, "the server's title is the user's: propose its tools")
	}
	_, ds := ParseEnvMCP(ch.Path, ch.New)
	return ds
}

// --- the plan -------------------------------------------------------------------------------

// PlanItem is one thing a change of an environment file does in Studio.
type PlanItem struct {
	Path string `json:"path"`
	// Text says it, such as "unknown: ask → deny" or "adds the rule allow api.example.com:443".
	Text string `json:"text"`
	// Relaxes says it lets more through than before: a passkey check on a paired device.
	Relaxes bool `json:"relaxes,omitempty"`
	// model is the model a pricing.yaml item is about (MarkUnusedPrices).
	model string
}

// PlanFile is what changing the environment file p from old to new does (nil for absent), with
// the problems of new. A file Studio doesn't apply has no plan.
func PlanFile(p string, old, new []byte) ([]PlanItem, []Diagnostic) {
	if new != nil {
		if _, ds := ParseEnvFile(p, new); Errors(ds) > 0 {
			return nil, ds
		}
	}
	var items []PlanItem
	add := func(relaxes bool, format string, args ...any) {
		items = append(items, PlanItem{Path: p, Text: fmt.Sprintf(format, args...), Relaxes: relaxes})
	}
	switch p {
	case EnvNetworkFile:
		if new == nil {
			add(false, "the level and the switches stay as they are; the next change of one in Studio writes the file again")
			break
		}
		o, _ := ParseEnvNetwork(old)
		n, _ := ParseEnvNetwork(new)
		if old == nil {
			o = n
		}
		if o.Level != n.Level {
			add(slices.Index(Levels, n.Level) > slices.Index(Levels, o.Level), "level: %s → %s", o.Level, n.Level)
		}
		if o.Unknown != n.Unknown {
			add(n.Unknown == store.UnknownAsk, "unknown: %s → %s", o.Unknown, n.Unknown)
		}
		if o.BlockTrackers != n.BlockTrackers {
			add(!n.BlockTrackers, "block-trackers: %t → %t", o.BlockTrackers, n.BlockTrackers)
		}
		for _, id := range n.CuratedOff {
			if !slices.Contains(o.CuratedOff, id) {
				add(false, "turns the curated entry %s off", id)
			}
		}
		for _, id := range o.CuratedOff {
			if !slices.Contains(n.CuratedOff, id) {
				add(true, "turns the curated entry %s on again", id)
			}
		}
	case EnvRulesFile:
		o, _ := ParseEnvRules(old)
		n, _ := ParseEnvRules(new)
		added, removed, noted := DiffRules(o, n)
		for _, r := range added {
			add(r.Action != store.ActionDeny, "adds the rule %s", describeRule(r))
		}
		for _, r := range removed {
			add(r.Action == store.ActionDeny, "removes the rule %s", describeRule(r))
		}
		for _, r := range noted {
			add(false, "changes the note of %s", describeRule(r))
		}
	case EnvPrivateHostsFile:
		o, _ := ParseEnvPrivateHosts(old)
		n, _ := ParseEnvPrivateHosts(new)
		for _, h := range n.Hosts {
			if !slices.ContainsFunc(o.Hosts, func(x EnvPrivateHost) bool { return x.Host == h.Host && slices.Equal(x.Ports, h.Ports) }) {
				add(true, "lets the computers reach %s%s", h.Host, portsText(h.Ports))
			}
		}
		for _, h := range o.Hosts {
			if !slices.ContainsFunc(n.Hosts, func(x EnvPrivateHost) bool { return x.Host == h.Host && slices.Equal(x.Ports, h.Ports) }) {
				add(false, "takes %s%s off the local network list", h.Host, portsText(h.Ports))
			}
		}
		for _, port := range n.HostPorts {
			if !slices.Contains(o.HostPorts, port) {
				add(true, "opens port %d of this computer to the computers", port)
			}
		}
		for _, port := range o.HostPorts {
			if !slices.Contains(n.HostPorts, port) {
				add(false, "closes port %d of this computer", port)
			}
		}
	case EnvForgesFile:
		o, _ := ParseEnvForges(old)
		n, _ := ParseEnvForges(new)
		for _, f := range n.Forges {
			i := slices.IndexFunc(o.Forges, func(x EnvForge) bool { return x.Name == f.Name })
			switch {
			case i < 0:
				add(true, "adds the forge %s (%s, %s)", f.Name, f.Kind, f.URL)
			case o.Forges[i] != f:
				add(true, "changes the forge %s", f.Name)
			}
		}
		for _, f := range o.Forges {
			if !slices.ContainsFunc(n.Forges, func(x EnvForge) bool { return x.Name == f.Name }) {
				add(false, "removes the forge %s", f.Name)
			}
		}
	case EnvSecretsFile:
		o, _ := ParseEnvSecrets(old)
		n, _ := ParseEnvSecrets(new)
		for _, x := range n.Secrets {
			i := slices.IndexFunc(o.Secrets, func(y EnvSecret) bool { return y.Name == x.Name })
			if i < 0 {
				add(true, "adds the secret %s (its value is added in Studio)", x.Name)
				continue
			}
			y := o.Secrets[i]
			if !slices.Equal(y.Hosts, x.Hosts) {
				add(slices.ContainsFunc(x.Hosts, func(h string) bool { return !slices.Contains(y.Hosts, h) }), "%s may be sent to %s", x.Name, listOr(x.Hosts, "no host"))
			}
			if !slices.Equal(y.Teammates, x.Teammates) {
				widens := len(x.Teammates) == 0 || slices.ContainsFunc(x.Teammates, func(t string) bool { return !slices.Contains(y.Teammates, t) })
				add(widens, "%s is for %s", x.Name, listOr(x.Teammates, "every computer"))
			}
			if y.Note != x.Note {
				add(false, "changes the note of %s", x.Name)
			}
		}
		for _, y := range o.Secrets {
			if !slices.ContainsFunc(n.Secrets, func(x EnvSecret) bool { return x.Name == y.Name }) {
				add(false, "removes the secret %s and its value", y.Name)
			}
		}
		for _, g := range n.Grants {
			if !slices.Contains(o.Grants, g) {
				add(true, "grants %s's credentials to %s for good", g.Secret, g.Teammate)
			}
		}
		for _, g := range o.Grants {
			if !slices.Contains(n.Grants, g) {
				add(false, "ends the grant of %s's credentials to %s", g.Secret, g.Teammate)
			}
		}
	case EnvNotifyFile:
		o, _ := ParseEnvNotify(old)
		n, _ := ParseEnvNotify(new)
		switch {
		case o.Server != n.Server || o.Tool != n.Tool:
			if n.Server == "" {
				add(false, "tells nobody elsewhere")
			} else {
				add(true, "tells you through %s's %s", n.Server, n.Tool)
			}
		case string(o.ArgumentsJSON()) != string(n.ArgumentsJSON()):
			add(true, "changes the arguments of %s's %s", n.Server, n.Tool)
		}
		if o.What != n.What {
			add(false, "tells about %s", orText(n.What, "needs"))
		}
	case EnvPricingFile:
		items = planPricing(old, new)
	default:
		if name, _ := TemplateFile(p); name != "" {
			return planTemplate(p, old, new), nil
		}
		slug := MCPSlugOf(p)
		if slug == "" {
			return nil, nil
		}
		items = append(items, planMCP(p, slug, old, new)...)
	}
	return items, nil
}

func planMCP(p, slug string, old, new []byte) []PlanItem {
	var items []PlanItem
	add := func(relaxes bool, format string, args ...any) {
		items = append(items, PlanItem{Path: p, Text: fmt.Sprintf(format, args...), Relaxes: relaxes})
	}
	if new == nil {
		add(false, "removes the MCP server %s", slug)
		return items
	}
	n, _ := ParseEnvMCP(p, new)
	if old == nil {
		add(true, "adds the MCP server %s (%s)", slug, orText(n.Title, slug))
	}
	o, _ := ParseEnvMCP(p, old)
	if old != nil {
		if string(o.ServerJSON()) != string(n.ServerJSON()) || o.Target != n.Target || o.Source != n.Source {
			add(true, "%s: sets it up from another server.json or entry", slug)
		}
		if o.Title != n.Title {
			add(false, "%s: title %q", slug, n.Title)
		}
		// Each field by name: a file holds no secret field's value, so its values show.
		for _, f := range slices.Sorted(maps.Keys(union(o.Fields, n.Fields))) {
			before, had := o.Fields[f]
			after, has := n.Fields[f]
			switch {
			case !has:
				add(true, "%s: field %s: %s → unset", slug, f, shortValue(before))
			case !had || before != after:
				add(true, "%s: field %s: %s → %s", slug, f, orText(shortValue(before), "unset"), shortValue(after))
			}
		}
		for _, f := range slices.Sorted(maps.Keys(union(o.Secrets, n.Secrets))) {
			if o.Secrets[f] != n.Secrets[f] {
				add(true, "%s: secret field %s: %s → %s", slug, f, orText(o.Secrets[f], "unset"), orText(n.Secrets[f], "unset"))
			}
		}
		// A placeholder's value goes only to its hosts: a host more lets it out to one more.
		for _, ph := range slices.Sorted(maps.Keys(union(o.Placeholders, n.Placeholders))) {
			var more, fewer []string
			for _, h := range n.Placeholders[ph] {
				if !slices.Contains(o.Placeholders[ph], h) {
					more = append(more, h)
				}
			}
			for _, h := range o.Placeholders[ph] {
				if !slices.Contains(n.Placeholders[ph], h) {
					fewer = append(fewer, h)
				}
			}
			if len(more) > 0 {
				add(true, "%s: placeholder %s also goes to %s", slug, ph, strings.Join(more, ", "))
			}
			if len(fewer) > 0 {
				add(false, "%s: placeholder %s no longer goes to %s", slug, ph, strings.Join(fewer, ", "))
			}
		}
		if o.Off != n.Off {
			add(!n.Off, "%s: %s", slug, map[bool]string{true: "turns it off", false: "turns it on"}[n.Off])
		}
		if o.Scripting != n.Scripting {
			add(n.Scripting, "%s: scripting %t", slug, n.Scripting)
		}
		if o.Limits != n.Limits {
			add(n.Limits.Reads > o.Limits.Reads || n.Limits.Writes > o.Limits.Writes || n.Limits.Day > o.Limits.Day, "%s: limits %+v", slug, n.Limits)
		}
		if o.StopIdle != n.StopIdle {
			add(false, "%s: stops when idle after %d minutes", slug, n.StopIdle)
		}
	}
	for _, e := range n.Extras {
		if !slices.Contains(o.Extras, e) {
			add(true, "%s: extra setting %s%s", slug, e.Field(), map[bool]string{true: ", a secret"}[e.Secret])
		}
	}
	for _, e := range o.Extras {
		if !slices.ContainsFunc(n.Extras, func(x EnvExtra) bool { return x.Field() == e.Field() }) {
			add(false, "%s: without the extra setting %s", slug, e.Field())
		}
	}
	// A companion is a program that runs: whatever changes of it, the user should see.
	for _, c := range n.Companions {
		i := slices.IndexFunc(o.Companions, func(x EnvCompanion) bool { return x.Name == c.Name })
		switch {
		case i < 0:
			add(true, "%s: runs the companion program %s, %s", slug, c.Name, c.what())
		case !reflect.DeepEqual(o.Companions[i], c):
			add(true, "%s: changes the companion program %s, %s", slug, c.Name, c.what())
		}
	}
	for _, c := range o.Companions {
		if !slices.ContainsFunc(n.Companions, func(x EnvCompanion) bool { return x.Name == c.Name }) {
			add(false, "%s: without the companion program %s", slug, c.Name)
		}
	}
	if old == nil || o.Computers.All != n.Computers.All || !slices.Equal(o.Computers.Names, n.Computers.Names) {
		widens := n.Computers.All && !o.Computers.All || slices.ContainsFunc(n.Computers.Names, func(x string) bool { return !slices.Contains(o.Computers.Names, x) })
		what := "every computer"
		if !n.Computers.All {
			what = listOr(n.Computers.Names, "no computer")
		}
		add(widens, "%s: given to %s", slug, what)
	}
	for _, name := range slices.Sorted(maps.Keys(n.Tools)) {
		t, was := n.Tools[name], o.Tools[name]
		if t.Policy != was.Policy && t.Policy != "" {
			add(policyRank(t.Policy) > policyRank(orText(was.Policy, store.MCPReview)), "%s: tool %s: %s → %s", slug, name, orText(was.Policy, "as pinned"), t.Policy)
		}
		if t.Note != was.Note {
			add(false, "%s: tool %s's note", slug, name)
		}
		if t.TreatAsRead != was.TreatAsRead {
			add(t.TreatAsRead, "%s: tool %s treated as a read: %t", slug, name, t.TreatAsRead)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(o.Tools)) {
		if _, ok := n.Tools[name]; !ok {
			add(false, "%s: tool %s back to the policy it was pinned with", slug, name)
		}
	}
	return items
}

// policyRank orders tool policies from the strictest.
func policyRank(p string) int { return -slices.Index(envPolicies, p) }

// DiffRules are the rules n adds to o, those it removes, and those whose note it changes.
func DiffRules(o, n []Rule) (added, removed, noted []Rule) {
	key := func(r Rule) string {
		sr, err := r.StoreRule("", "")
		if err != nil {
			return fmt.Sprintf("%#v", r)
		}
		return fmt.Sprint(sr.Host, sr.Ports, sr.PortRanges, sr.Action, sr.Method, sr.PathPrefix, sr.BrowserOnly)
	}
	have := map[string]Rule{}
	for _, r := range o {
		have[key(r)] = r
	}
	kept := map[string]bool{}
	for _, r := range n {
		k := key(r)
		if was, ok := have[k]; ok {
			kept[k] = true
			if was.Note != r.Note {
				noted = append(noted, r)
			}
			continue
		}
		added = append(added, r)
	}
	for _, r := range o {
		if !kept[key(r)] {
			removed = append(removed, r)
		}
	}
	return added, removed, noted
}

func describeRule(r Rule) string {
	action := r.Action
	if action == "" {
		action = store.ActionAllow
	}
	var ps []string
	for _, p := range r.Ports {
		ps = append(ps, strconv.Itoa(p))
	}
	ps = append(ps, r.PortRanges...)
	out := action + " " + r.Host
	if len(ps) > 0 {
		out += ":" + strings.Join(ps, ",")
	}
	if r.Method != "" || r.Path != "" {
		out += " " + strings.TrimSpace(r.Method+" "+r.Path)
	}
	return out
}

func portsText(ports []int) string {
	if len(ports) == 0 {
		return ""
	}
	var ps []string
	for _, p := range ports {
		ps = append(ps, strconv.Itoa(p))
	}
	return ":" + strings.Join(ps, ",")
}

func listOr(xs []string, none string) string {
	if len(xs) == 0 {
		return none
	}
	return strings.Join(xs, ", ")
}

func orText(s, or string) string {
	if s == "" {
		return or
	}
	return s
}

// union is a map with the keys of both, for walking them.
func union[V any](a, b map[string]V) map[string]bool {
	out := map[string]bool{}
	for k := range a {
		out[k] = true
	}
	for k := range b {
		out[k] = true
	}
	return out
}

// shortValue is a field's value as a plan line shows it: on one line, at most 60 characters.
func shortValue(v string) string {
	v = strings.Join(strings.Fields(v), " ")
	if r := []rune(v); len(r) > 60 {
		return string(r[:59]) + "…"
	}
	return v
}

// Relaxes reports whether any of items lets more through than before.
func Relaxes(items []PlanItem) bool {
	return slices.ContainsFunc(items, func(i PlanItem) bool { return i.Relaxes })
}

// --- renderers for proposals ----------------------------------------------------------------

// renderEnvRules shows a change of the environment's rules as the list, added and removed marked.
func renderEnvRules(r RenderInput) *approvals.ProposedFile { return renderRules(r) }

// renderEnvMCP shows a change of an MCP server's file as what it changes, comments aside.
func renderEnvMCP(r RenderInput) *approvals.ProposedFile {
	src := EnvSource(r.Path)
	if src == "" {
		src = r.Path
	}
	old, new := StripComments(r.Old), StripComments(r.New)
	items, ds := PlanFile(src, old, new)
	if Errors(ds) > 0 || len(items) == 0 {
		return nil
	}
	out := &approvals.ProposedFile{Renderer: approvals.RenderSettings}
	for i, it := range items {
		// "<what>: <before> → <after>" shows as the setting and its two values.
		label, before, after := it.Text, "", ""
		if a := strings.LastIndex(it.Text, " → "); a > 0 {
			if c := strings.LastIndex(it.Text[:a], ": "); c > 0 {
				label, before, after = it.Text[:c], it.Text[c+2:a], it.Text[a+len(" → "):]
			}
		}
		// The card names the file, and so the server.
		label = strings.TrimPrefix(label, MCPSlugOf(src)+": ")
		if it.Relaxes {
			label += RelaxedMark
		}
		out.Settings = append(out.Settings, approvals.SettingChange{Key: fmt.Sprintf("%s#%d", src, i), Label: label, Before: before, After: after})
	}
	return out
}

// CheckEnvEdit checks a change of one file of the environment's repository at c as its commit
// will be: the file itself, its place in the layout and what it needs beside it. nil removes it.
func CheckEnvEdit(c *object.Commit, p string, old, new []byte) ([]Diagnostic, error) {
	tree, err := c.Tree()
	if err != nil {
		return nil, err
	}
	ch := []Change{{Path: p, Old: old, New: new, Deleted: new == nil, Size: int64(len(new))}}
	return Check(Input{Branch: Branch, Commits: []Commit{{Changes: ch}}, Final: ch, Tip: Overlay(TreeOf(tree), ch),
		MarkStale: true, Studio: true, Gated: true, Environment: true}), nil
}

// RelaxedMark follows what lets more through than before, in a proposal's and a push's words.
const RelaxedMark = " (lets more through)"

// StripComments is a YAML file without its comments, as Studio writes the environment's files:
// a teammate's comments in its copy never reach the environment. Nil stays nil; a file that
// doesn't parse stays as it is, for the checks to refuse.
func StripComments(b []byte) []byte {
	if b == nil {
		return nil
	}
	var doc yaml.Node
	if yaml.Unmarshal(b, &doc) != nil || len(doc.Content) == 0 {
		return b
	}
	strip(&doc)
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if enc.Encode(&doc) != nil {
		return b
	}
	_ = enc.Close()
	return buf.Bytes()
}

// CarryComments writes src, a new copy of an environment file, with the comments a teammate
// added to its old copy: each comment stays on the key it was beside, where the new copy still
// has that key. Without comments in old, src is returned as it is.
func CarryComments(old, src []byte) []byte {
	var o, n yaml.Node
	if yaml.Unmarshal(old, &o) != nil || yaml.Unmarshal(src, &n) != nil || len(n.Content) == 0 {
		return src
	}
	comments := map[string][3]string{}
	collectComments(&o, "", comments)
	for k, c := range comments {
		if c == ([3]string{}) {
			delete(comments, k) // Studio's own comments only
		}
	}
	if len(comments) == 0 {
		return src
	}
	applyComments(&n, "", comments)
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if enc.Encode(&n) != nil {
		return src
	}
	_ = enc.Close()
	return buf.Bytes()
}

// collectComments notes the comments of each mapping key, by its path (a.b.c).
func collectComments(n *yaml.Node, at string, out map[string][3]string) {
	switch n.Kind {
	case yaml.DocumentNode:
		for _, c := range n.Content {
			collectComments(c, at, out)
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			k, v := n.Content[i], n.Content[i+1]
			p := k.Value
			if at != "" {
				p = at + "." + p
			}
			if k.HeadComment != "" || k.LineComment != "" || k.FootComment != "" || v.LineComment != "" {
				line := k.LineComment
				if line == "" {
					line = v.LineComment
				}
				out[p] = [3]string{teammateComment(k.HeadComment), teammateComment(line), teammateComment(k.FootComment)}
			}
			collectComments(v, p, out)
		}
	}
}

// teammateComment keeps the lines of a comment that a teammate signed, # note (Name, date): …;
// Studio's own header lines go.
func teammateComment(c string) string {
	var keep []string
	for _, l := range strings.Split(c, "\n") {
		if note.MatchString(strings.TrimSpace(l)) {
			keep = append(keep, l)
		}
	}
	return strings.Join(keep, "\n")
}

func applyComments(n *yaml.Node, at string, cs map[string][3]string) {
	switch n.Kind {
	case yaml.DocumentNode:
		for _, c := range n.Content {
			applyComments(c, at, cs)
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			k, v := n.Content[i], n.Content[i+1]
			p := k.Value
			if at != "" {
				p = at + "." + p
			}
			if c, ok := cs[p]; ok {
				if c[0] != "" {
					k.HeadComment = joinComment(k.HeadComment, c[0])
				}
				if c[1] != "" {
					k.LineComment = c[1]
				}
				if c[2] != "" {
					k.FootComment = c[2]
				}
			}
			applyComments(v, p, cs)
		}
	}
}

func joinComment(a, b string) string {
	if a == "" {
		return b
	}
	return a + "\n" + b
}
