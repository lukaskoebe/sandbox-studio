package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/net/http/httpguts"
	"golang.org/x/net/publicsuffix"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/dnsproxy"
	"github.com/lukaskoebe/sandbox-studio/internal/imageref"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// ErrInvalid marks a server setup Studio can't use; the message says why, for the user.
var ErrInvalid = errors.New("invalid MCP server")

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

// fieldSecret checks that secret id of an environment may give a secret field its value: one
// of the environment, not a computer's (it would go with the computer, and so would the
// server's value), a browser login or a secret with a kind (Studio sends neither as is).
func (s *Service) fieldSecret(ctx context.Context, envID, field, id string) error {
	sec, err := s.Store.SecretByID(ctx, envID, id)
	if errors.Is(err, store.ErrNotFound) {
		return invalid("field %s: no such secret", field)
	} else if err != nil {
		return err
	}
	if sec.SandboxID != "" || sec.BrowserOnly || sec.Kind != "" {
		return invalid("field %s: secret %s belongs to a computer, is a browser login or has a kind; pick a secret of the environment", field, sec.Name)
	}
	return nil
}

// Slug is a server's name in the harnesses and its path under https://mcp.studio.internal/.
var Slug = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// ServerJSON is the part of a server.json (the MCP registry's format) Studio reads. The whole
// file is stored as it was given.
type ServerJSON struct {
	Name        string    `json:"name"`
	Title       string    `json:"title,omitempty"`
	Description string    `json:"description,omitempty"`
	Version     string    `json:"version,omitempty"`
	Remotes     []Remote  `json:"remotes,omitempty"`
	Packages    []Package `json:"packages,omitempty"`
}

// Remote is a server.json entry for a server reached over HTTP.
type Remote struct {
	Type      string           `json:"type"` // streamable-http or sse
	URL       string           `json:"url"`
	Headers   []Header         `json:"headers,omitempty"`
	Variables map[string]Input `json:"variables,omitempty"` // the {name} parts of URL
}

// Header is a header Studio sends the server. Without Value, the user gives the whole value,
// as the field named Name; a Value's {name} parts are fields from Variables.
type Header struct {
	Input
	Name      string           `json:"name"`
	Variables map[string]Input `json:"variables,omitempty"`
}

// Input describes a value the user gives.
type Input struct {
	Description string   `json:"description,omitempty"`
	IsRequired  bool     `json:"isRequired,omitempty"`
	IsSecret    bool     `json:"isSecret,omitempty"`
	Format      string   `json:"format,omitempty"`
	Value       string   `json:"value,omitempty"`
	Default     string   `json:"default,omitempty"`
	Choices     []string `json:"choices,omitempty"`
}

// SetupField is a value a server's setup needs from the user.
type SetupField struct {
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Required    bool     `json:"required"`
	Secret      bool     `json:"secret" doc:"The value is kept in Studio's vault as a studio-only secret, and never reaches a computer"`
	SecretName  bool     `json:"secretName,omitempty" doc:"The name looks like a secret's, such as a key, token or password: custom JSON's fields of such a name are secret by default, others plain values. A field of an environment variable or a header can be switched (secretFields)"`
	Default     string   `json:"default,omitempty"`
	Choices     []string `json:"choices,omitempty"`
	Format      string   `json:"format,omitempty"`
	// In is where the value goes, for the form to group the fields.
	In string `json:"in,omitempty" enum:"url,header,argument,env" doc:"Where the value goes: a part of the remote's URL, a header, the package's command line, or an environment variable of its process"`
}

// Parsed is a server set up from custom JSON.
type Parsed struct {
	ServerJSON json.RawMessage // the server.json, converted from a Claude-style entry if need be
	Server     ServerJSON
	Slug       string // suggested from the JSON
	Title      string
	// Values are field values the JSON itself held: the literal headers or environment values
	// of a Claude-style entry that are fields (claudeValue), most of them secret.
	Values map[string]string
	// Unusable says, by index, why Studio can't run a package of the server.json; empty for one
	// it can.
	Unusable []string
	// Pythons are, by index, the CPython each PyPI package runs on, as CheckReleases picked it
	// from the release's requires-python; empty for the image's, or before the check.
	Pythons []string
	// RequiresPython are, by index, the PyPI releases' requires-python CheckReleases read.
	RequiresPython []string
	// Images are, by index, the container images CheckReleases resolved; nil for another package,
	// or an image whose registry didn't answer.
	Images []*imageref.Image
	// Bin is the program a Claude-style entry runs when it isn't the package's own, as in
	// `uvx --from pkg==1.0 tool`.
	Bin string
}

var variable = regexp.MustCompile(`\{([A-Za-z_][A-Za-z0-9_.-]*)\}`)

// claudeVariable is ${NAME} or ${NAME:-default} in a Claude-style entry's headers.
var claudeVariable = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)(?::-[^}]*)?\}`)

// ParseCustom reads custom JSON: a server.json with remotes or packages, a Claude-style
// {"mcpServers": {"name": {...}}} with one server, or one such entry alone. An entry is of type
// http or sse with a url and headers, or a stdio command: npx or uvx with a pinned package, or
// docker run with an image.
// A link alone, such as https://mcp.example.com/mcp, is an entry of type http with that url.
func ParseCustom(raw []byte) (Parsed, error) {
	if link := strings.TrimSpace(string(raw)); !strings.ContainsAny(link, " \t\r\n{\"") &&
		(strings.HasPrefix(link, "https://") || strings.HasPrefix(link, "http://")) {
		entry, err := json.Marshal(map[string]string{"url": link})
		if err != nil {
			return Parsed{}, err
		}
		return parseClaude("", entry)
	}
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(raw, &probe); err != nil {
		return Parsed{}, invalid("the JSON doesn't parse: %v", err)
	}
	if servers, ok := probe["mcpServers"]; ok {
		var entries map[string]json.RawMessage
		if err := json.Unmarshal(servers, &entries); err != nil {
			return Parsed{}, invalid("mcpServers is not an object of servers")
		}
		if len(entries) != 1 {
			return Parsed{}, invalid("mcpServers has %d servers: add them one at a time", len(entries))
		}
		for name, entry := range entries {
			return parseClaude(name, entry)
		}
	}
	_, remotes := probe["remotes"]
	_, packages := probe["packages"]
	if remotes || packages {
		return parseServerJSON(raw)
	}
	_, hasURL := probe["url"]
	_, hasCommand := probe["command"]
	if hasURL || hasCommand {
		return parseClaude("", raw)
	}
	return Parsed{}, invalid("give the server's link, a server.json with remotes or packages, or an mcpServers entry with a url or a command")
}

func parseServerJSON(raw []byte) (Parsed, error) {
	var sj ServerJSON
	if err := json.Unmarshal(raw, &sj); err != nil {
		return Parsed{}, invalid("the server.json doesn't parse: %v", err)
	}
	if len(sj.Remotes) == 0 && len(sj.Packages) == 0 {
		return Parsed{}, invalid("the server.json has no remotes and no packages")
	}
	for i, r := range sj.Remotes {
		if err := checkRemote(r); err != nil {
			return Parsed{}, invalid("remote %d: %v", i, err)
		}
	}
	// A package Studio can't run, such as a NuGet one, doesn't spoil the others.
	unusable := make([]string, len(sj.Packages))
	usable := len(sj.Remotes)
	for i, p := range sj.Packages {
		if err := checkPackage(p); err != nil {
			unusable[i] = err.Error()
			continue
		}
		usable++
	}
	if usable == 0 {
		return Parsed{}, invalid("package 0: %s", unusable[0])
	}
	name := sj.Name[strings.LastIndex(sj.Name, "/")+1:]
	title := sj.Title
	if title == "" {
		title = name
	}
	return Parsed{ServerJSON: json.RawMessage(raw), Server: sj, Slug: slugFrom(name), Title: title, Values: map[string]string{}, Unusable: unusable}, nil
}

// parseClaude converts a Claude-style entry into a server.json. A header's value is the
// header's own when it is written out, and each ${NAME} in it a field (claudeValue). An entry
// with a command is a stdio server (parseStdio).
func parseClaude(name string, raw []byte) (Parsed, error) {
	var e struct {
		Type    string            `json:"type"`
		URL     string            `json:"url"`
		Headers map[string]string `json:"headers"`
		Command string            `json:"command"`
		Args    []string          `json:"args"`
		Env     map[string]string `json:"env"`
	}
	if err := json.Unmarshal(raw, &e); err != nil {
		return Parsed{}, invalid("the entry doesn't parse: %v", err)
	}
	if e.Command != "" || e.Type == "stdio" {
		if e.URL != "" {
			return Parsed{}, invalid("the entry has both a url and a command: give one")
		}
		return parseStdio(name, e.Command, e.Args, e.Env)
	}
	kind := "streamable-http"
	switch e.Type {
	case "http", "streamable-http", "":
	case "sse":
		kind = "sse"
	default:
		return Parsed{}, invalid("type %q: want http, sse or stdio", e.Type)
	}
	if e.URL == "" {
		return Parsed{}, invalid("the entry has no url")
	}
	r := Remote{Type: kind, URL: e.URL}
	values := map[string]string{}
	for _, h := range slices.Sorted(maps.Keys(e.Headers)) {
		in, vars, given := claudeValue(h, e.Headers[h])
		r.Headers = append(r.Headers, Header{Name: h, Input: in, Variables: vars})
		if given {
			values[h] = e.Headers[h]
		}
	}
	if err := checkRemote(r); err != nil {
		return Parsed{}, invalid("%v", err)
	}
	if name == "" {
		if u, err := url.Parse(e.URL); err == nil {
			name = hostLabel(u.Hostname())
		}
	}
	sj := ServerJSON{Name: "custom/" + slugFrom(name), Title: name, Remotes: []Remote{r}}
	b, err := json.Marshal(sj)
	if err != nil {
		return Parsed{}, err
	}
	return Parsed{ServerJSON: b, Server: sj, Slug: slugFrom(name), Title: name, Values: values}, nil
}

// claudeValue converts the value of a Claude-style entry's header or environment variable
// into a server.json's:
//   - each ${NAME} in it is a field, secret when its name or the entry's looks like a
//     secret's (secretByName);
//   - an empty value is a field of the entry's name, secret by its name;
//   - a value written out is the entry's own, as a server.json's value is, and needs no field.
//     One whose name or shape looks secret, such as Authorization or ghp_…, is a secret field
//     instead, whose value the JSON gives (given), kept in the vault; so is one with a {name}
//     part, which a server.json would read as a field, but not secret unless it looks so.
func claudeValue(name, v string) (in Input, vars map[string]Input, given bool) {
	secret := secretByName(name)
	if claudeVariable.MatchString(v) {
		vars = map[string]Input{}
		for _, m := range claudeVariable.FindAllStringSubmatch(v, -1) {
			vars[m[1]] = Input{IsRequired: true, IsSecret: secret || secretByName(m[1])}
		}
		return Input{IsRequired: true, IsSecret: secret, Value: claudeVariable.ReplaceAllString(v, "{$1}")}, vars, false
	}
	if v == "" {
		return Input{IsRequired: true, IsSecret: secret}, nil, false
	}
	if secret || credentialShape.MatchString(v) || variable.MatchString(v) {
		return Input{IsRequired: true, IsSecret: secret || credentialShape.MatchString(v)}, nil, true
	}
	return Input{Value: v}, nil, false
}

// credentialShape is a value that looks like a credential whatever its name: an
// Authorization scheme, a private key, or a token of a well-known shape.
var credentialShape = regexp.MustCompile(`^(?:Bearer|Basic|Token) |-----BEGIN [A-Z ]*PRIVATE KEY-----|\b(?:sk-[A-Za-z0-9_-]{16,}|gh[pousr]_[A-Za-z0-9]{20,}|github_pat_\w{20,}|glpat-[\w-]{20,}|xox[abprs]-[\w-]{10,}|AKIA[0-9A-Z]{16})`)

// secretByName tells whether a value of this name is a secret by default: a word of the name
// is key, token, secret or password (secretLike), or auth, authorization, credential, cookie,
// pass or pwd, as MAIL_PASSWORD, X-Api-Key, Authorization or DB_CREDENTIALS.
func secretByName(name string) bool {
	if secretLike(name) {
		return true
	}
	for _, w := range nameWords(name) {
		switch w {
		case "auth", "authorization", "credential", "credentials", "cookie", "pass", "pwd":
			return true
		}
	}
	return false
}

// hostLabel names a server after the host it answers at: the first label of its registrable
// domain, so www.name.app, mcp.example.com and api.foo.co.uk are name, example and foo. An
// address, localhost or a name without a registrable domain gives its first label that isn't
// www, mcp, api or app.
func hostLabel(host string) string {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	skip := []string{"www", "mcp", "api", "app"}
	if _, err := netip.ParseAddr(host); err != nil && strings.Contains(host, ".") {
		if domain, err := publicsuffix.EffectiveTLDPlusOne(host); err == nil {
			if l, _, _ := strings.Cut(domain, "."); !slices.Contains(skip, l) {
				return l
			}
		}
	}
	labels := strings.Split(host, ".")
	for _, l := range labels {
		if !slices.Contains(skip, l) {
			return l
		}
	}
	return labels[0]
}

// slugFrom makes a slug of a name: lower case, other characters as dashes, at most 32.
func slugFrom(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		} else if b.Len() > 0 && !strings.HasSuffix(b.String(), "-") {
			b.WriteByte('-')
		}
	}
	s := strings.Trim(b.String(), "-")
	if len(s) > 32 {
		s = strings.TrimRight(s[:32], "-")
	}
	if s == "" {
		s = "server"
	}
	return s
}

// headers Studio sets itself, or that never go to a server.
var reservedHeaders = []string{"Host", "Content-Length", "Content-Type", "Accept", "Connection", "Keep-Alive", "Proxy-Authorization",
	"Proxy-Connection", "Te", "Trailer", "Transfer-Encoding", "Upgrade", "Cookie", "Mcp-Session-Id", "Mcp-Protocol-Version", "Mcp-Method", "Mcp-Name",
	"Last-Event-Id"}

func checkRemote(r Remote) error {
	switch r.Type {
	case "streamable-http", "sse":
	default:
		return fmt.Errorf("type %q: want streamable-http or sse", r.Type)
	}
	for _, m := range variable.FindAllStringSubmatch(r.URL, -1) {
		if in, ok := r.Variables[m[1]]; ok && in.IsSecret {
			return fmt.Errorf("the URL's variable %s is secret: Studio puts secrets in headers only", m[1])
		}
	}
	// The URL with every variable filled in must be one Studio dials.
	if _, err := checkURL(variable.ReplaceAllString(r.URL, "x")); err != nil {
		return err
	}
	for _, h := range r.Headers {
		if !httpguts.ValidHeaderFieldName(h.Name) {
			return fmt.Errorf("header %q: not a header name", h.Name)
		}
		if slices.ContainsFunc(reservedHeaders, func(n string) bool { return strings.EqualFold(n, h.Name) }) {
			return fmt.Errorf("header %s: Studio sets it itself", h.Name)
		}
	}
	return nil
}

// onThisMachine reports whether a server's URL names the computer Studio runs on, whose ports the
// environment opens under Settings → Ports and LAN (Service.DialHost).
func onThisMachine(u *url.URL) bool {
	return strings.EqualFold(strings.TrimSuffix(u.Hostname(), "."), dnsproxy.HostName)
}

// checkURL accepts an https URL without credentials, and plain http to this machine, which Studio
// reaches over loopback.
func checkURL(s string) (*url.URL, error) {
	u, err := url.Parse(s)
	if err != nil {
		return nil, fmt.Errorf("the URL doesn't parse: %v", err)
	}
	if ip, err := netip.ParseAddr(u.Hostname()); u.Scheme == "http" && (u.Hostname() == "localhost" || err == nil && ip.IsLoopback()) {
		port := ""
		if u.Port() != "" {
			port = ":" + u.Port()
		}
		return nil, fmt.Errorf("the URL %s: for a server on this machine, want http://%s%s%s, with its port open in Settings → Ports and LAN", s, dnsproxy.HostName, port, u.EscapedPath())
	}
	here := u.Scheme == "http" && onThisMachine(u)
	if u.Scheme != "https" && !here || u.Host == "" || u.Hostname() == "" {
		return nil, fmt.Errorf("the URL %s: want https://host/path", s)
	}
	if u.User != nil {
		return nil, errors.New("the URL holds credentials: give them as a header")
	}
	if u.Fragment != "" {
		return nil, errors.New("the URL has a fragment")
	}
	return u, nil
}

// Fields lists what a remote needs from the user, in order: the URL's variables, then the
// headers'.
func (r Remote) Fields() []SetupField {
	var out []SetupField
	where := "url"
	add := func(name string, in Input) {
		if slices.ContainsFunc(out, func(f SetupField) bool { return f.Name == name }) {
			return
		}
		out = append(out, SetupField{Name: name, Description: in.Description, Required: in.IsRequired, Secret: in.IsSecret, SecretName: secretByName(name), Default: in.Default,
			Choices: in.Choices, Format: in.Format, In: where})
	}
	for _, m := range variable.FindAllStringSubmatch(r.URL, -1) {
		add(m[1], r.Variables[m[1]])
	}
	where = "header"
	for _, h := range r.Headers {
		if h.Value == "" {
			add(h.Name, h.Input)
			continue
		}
		for _, m := range variable.FindAllStringSubmatch(h.Value, -1) {
			in, ok := h.Variables[m[1]]
			if !ok {
				// Registry entries often leave a header's variable out: it takes the header's.
				in = Input{Description: h.Description, IsRequired: h.IsRequired}
			}
			// A secret header's parts are secret.
			in.IsSecret = in.IsSecret || h.IsSecret
			add(m[1], in)
		}
	}
	return out
}

// Target is the server.json entry a server uses: "remote:<index>".
func Target(i int) string { return "remote:" + strconv.Itoa(i) }

// PackageTarget is a package of the server.json a server uses: "package:<index>".
func PackageTarget(i int) string { return "package:" + strconv.Itoa(i) }

// IsPackage tells whether a server runs a package in a broker VM, rather than being remote.
func IsPackage(m store.MCPServer) bool { return strings.HasPrefix(m.Target, "package:") }

// remoteOf returns the remote a target names.
func remoteOf(sj ServerJSON, target string) (Remote, error) {
	n, ok := strings.CutPrefix(target, "remote:")
	i, err := strconv.Atoi(n)
	if !ok || err != nil || i < 0 || i >= len(sj.Remotes) {
		return Remote{}, invalid("target %q: the server.json has %d remotes", target, len(sj.Remotes))
	}
	return sj.Remotes[i], nil
}

// CheckValues checks the values given for a remote's fields: every required one is given,
// as one of its choices where it has them, and no field is unknown. Defaults fill in what is
// missing.
func CheckValues(r Remote, values map[string]string) (map[string]string, error) {
	return checkFields(r.Fields(), values)
}

func checkFields(fields []SetupField, values map[string]string) (map[string]string, error) {
	out := map[string]string{}
	for name := range values {
		if !slices.ContainsFunc(fields, func(f SetupField) bool { return f.Name == name }) {
			if IsExtraField(name) {
				return nil, invalid("the server has no %s: add it to its extra settings first", describeField(name))
			}
			return nil, invalid("the server has no field %s", name)
		}
	}
	for _, f := range fields {
		v, ok := values[f.Name]
		if !ok || v == "" {
			v = f.Default
		}
		if v == "" {
			if f.Required && IsExtraField(f.Name) {
				return nil, invalid("%s needs a value: give it one, or remove it", describeField(f.Name))
			}
			if f.Required {
				return nil, invalid("field %s is required", f.Name)
			}
			continue
		}
		if len(f.Choices) > 0 && !slices.Contains(f.Choices, v) {
			return nil, invalid("field %s: want one of %s", f.Name, strings.Join(f.Choices, ", "))
		}
		if strings.ContainsAny(v, "\r\n\x00") {
			return nil, invalid("%s holds a line break", describeField(f.Name))
		}
		if IsExtraField(f.Name) && len(v) > agentproto.MaxMCPEnvValue {
			return nil, invalid("%s is longer than %d KiB", describeField(f.Name), agentproto.MaxMCPEnvValue>>10)
		}
		out[f.Name] = v
	}
	return out, nil
}

// resolve fills a remote's URL and headers in with field values.
func resolve(r Remote, values map[string]string) (string, http.Header, error) {
	fill := func(s string) string {
		return variable.ReplaceAllStringFunc(s, func(m string) string { return values[m[1:len(m)-1]] })
	}
	raw := variable.ReplaceAllStringFunc(r.URL, func(m string) string { return url.PathEscape(values[m[1:len(m)-1]]) })
	u, err := checkURL(raw)
	if err != nil {
		return "", nil, invalid("%v", err)
	}
	h := http.Header{}
	for _, hd := range r.Headers {
		v := hd.Value
		if v == "" {
			v = values[hd.Name]
		} else {
			v = fill(v)
		}
		if v == "" {
			continue
		}
		if !httpguts.ValidHeaderFieldValue(v) {
			return "", nil, invalid("header %s: not a header value", hd.Name)
		}
		h.Set(hd.Name, v)
	}
	return u.String(), h, nil
}
