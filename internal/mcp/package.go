package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// Package is a server.json entry for a server Studio installs from npm or PyPI, or as a
// container image (image.go), and runs in a broker VM of its own, speaking MCP over stdio
// (docs/mcp.md#local-servers).
type Package struct {
	RegistryType         string     `json:"registryType"`
	RegistryBaseURL      string     `json:"registryBaseUrl,omitempty"`
	Identifier           string     `json:"identifier"`
	Version              string     `json:"version,omitempty"`
	RuntimeHint          string     `json:"runtimeHint,omitempty"`
	Transport            *Transport `json:"transport,omitempty"`
	RuntimeArguments     []Argument `json:"runtimeArguments,omitempty"`
	PackageArguments     []Argument `json:"packageArguments,omitempty"`
	EnvironmentVariables []EnvVar   `json:"environmentVariables,omitempty"`
}

// Transport is how a package's server speaks MCP. Studio runs stdio ones.
type Transport struct {
	Type string `json:"type"`
}

// Argument is a command-line argument of a package: a positional one goes in as it is, a
// named one as name=value. Without Value, the user gives the value as a field, named by
// ValueHint or by Name without its dashes.
type Argument struct {
	Input
	Type       string           `json:"type"` // positional or named
	Name       string           `json:"name,omitempty"`
	ValueHint  string           `json:"valueHint,omitempty"`
	IsRepeated bool             `json:"isRepeated,omitempty"`
	Variables  map[string]Input `json:"variables,omitempty"`
}

// EnvVar is an environment variable of a package's process. Without Value, the user gives it
// as the field named Name; a Value's {name} parts are fields from Variables.
type EnvVar struct {
	Input
	Name      string           `json:"name"`
	Variables map[string]Input `json:"variables,omitempty"`
}

// defaultRegistry is the one registry of each type Studio installs from.
var defaultRegistry = map[string]string{
	agentproto.RegistryNPM:  "https://registry.npmjs.org",
	agentproto.RegistryPyPI: "https://pypi.org",
}

// programName is a program a uvx --from entry runs.
var programName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// fieldName is what a field may be called: a {name} of a value.
var fieldName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]*$`)

// checkPackage accepts a package Studio can install and run: npm or PyPI from the default
// registry, at an exact version, or a container image, over stdio, with secrets in its
// environment only.
func checkPackage(p Package) error {
	switch p.RegistryType {
	case agentproto.RegistryNPM, agentproto.RegistryPyPI:
		if err := checkRelease(p); err != nil {
			return err
		}
	case agentproto.RegistryOCI:
		if err := checkImagePackage(p); err != nil {
			return err
		}
	default:
		return fmt.Errorf("registry type %q: Studio installs npm and PyPI packages and container images only", p.RegistryType)
	}
	if p.Transport != nil && p.Transport.Type != "" && p.Transport.Type != "stdio" {
		return fmt.Errorf("transport %s: Studio runs packages that speak stdio; one that serves HTTP itself isn't supported yet", p.Transport.Type)
	}
	for i, a := range p.PackageArguments {
		if err := checkArgument(a); err != nil {
			return fmt.Errorf("argument %d: %v", i, err)
		}
	}
	for _, e := range p.EnvironmentVariables {
		if err := agentproto.CheckMCPEnv(e.Name); err != nil {
			return fmt.Errorf("environment variable %s: %v", e.Name, err)
		}
		if err := checkVariables(e.Value, e.Variables); err != nil {
			return fmt.Errorf("environment variable %s: %v", e.Name, err)
		}
	}
	if fields := p.Fields(); len(fields) > agentproto.MaxMCPEnv {
		return fmt.Errorf("the package takes %d fields, more than %d", len(fields), agentproto.MaxMCPEnv)
	}
	return nil
}

// checkRelease accepts one exact release of the default npm or PyPI registry.
func checkRelease(p Package) error {
	if b := strings.TrimSuffix(p.RegistryBaseURL, "/"); b != "" && b != defaultRegistry[p.RegistryType] {
		return fmt.Errorf("registry %s: Studio installs from %s only", p.RegistryBaseURL, defaultRegistry[p.RegistryType])
	}
	if !agentproto.ValidPackage(p.RegistryType, p.Identifier) {
		return fmt.Errorf("%q isn't a valid %s package name", p.Identifier, p.RegistryType)
	}
	if !agentproto.ExactVersion(p.RegistryType, p.Version) {
		return fmt.Errorf("version %q of %s isn't one exact release: pin one, such as %s", p.Version, p.Identifier, pinExample(p.RegistryType, p.Identifier))
	}
	for _, a := range p.RuntimeArguments {
		if !isYes(a) {
			return fmt.Errorf("runtime argument %q: Studio runs the installed program itself, without npx or uvx, so it takes no runtime arguments", argText(a))
		}
	}
	return nil
}

func pinExample(registry, name string) string {
	if registry == agentproto.RegistryPyPI {
		return name + "==1.2.3"
	}
	return name + "@1.2.3"
}

// isYes is npx's -y, which a server.json may list as a runtime argument: Studio runs no npx,
// so it doesn't matter.
func isYes(a Argument) bool {
	v := a.Value
	if a.Type == "named" {
		v = a.Name
	}
	return v == "-y" || v == "--yes"
}

func argText(a Argument) string {
	if a.Type == "named" {
		return strings.TrimSuffix(a.Name+"="+a.Value, "=")
	}
	if a.Value == "" {
		return a.ValueHint
	}
	return a.Value
}

func checkArgument(a Argument) error {
	switch a.Type {
	case "positional":
	case "named":
		if !strings.HasPrefix(a.Name, "-") || strings.ContainsAny(a.Name, "= \t") {
			return fmt.Errorf("named argument %q: want a name such as --flag", a.Name)
		}
	default:
		return fmt.Errorf("type %q: want positional or named", a.Type)
	}
	if a.IsSecret || slices.ContainsFunc(slices.Collect(maps.Values(a.Variables)), func(in Input) bool { return in.IsSecret }) {
		return fmt.Errorf("%s is secret: Studio passes secrets to a server in its environment only, never on its command line", argText(a))
	}
	if a.Value == "" && !fieldName.MatchString(a.fieldName()) {
		return fmt.Errorf("%q can't name a field: give the argument a valueHint of letters, digits and underscores", a.fieldName())
	}
	return checkVariables(a.Value, a.Variables)
}

// checkVariables accepts a value's {name} parts.
func checkVariables(value string, vars map[string]Input) error {
	for _, m := range variable.FindAllStringSubmatch(value, -1) {
		if _, ok := vars[m[1]]; !ok {
			return fmt.Errorf("{%s} isn't one of its variables", m[1])
		}
	}
	return nil
}

// fieldName is the field that gives an argument without a value its value.
func (a Argument) fieldName() string {
	if a.Type == "named" {
		return strings.TrimLeft(a.Name, "-")
	}
	return a.ValueHint
}

// Fields lists what a package needs from the user, in order: its arguments', then its
// environment variables'.
func (p Package) Fields() []SetupField {
	var out []SetupField
	where := "argument"
	add := func(name string, in Input) {
		if slices.ContainsFunc(out, func(f SetupField) bool { return f.Name == name }) {
			return
		}
		out = append(out, SetupField{Name: name, Description: in.Description, Required: in.IsRequired, Secret: in.IsSecret, SecretName: secretByName(name), Default: in.Default,
			Choices: in.Choices, Format: in.Format, In: where})
	}
	vars := func(value string, vars map[string]Input) {
		for _, m := range variable.FindAllStringSubmatch(value, -1) {
			add(m[1], vars[m[1]])
		}
	}
	for _, a := range p.PackageArguments {
		if a.Value == "" {
			add(a.fieldName(), a.Input)
			continue
		}
		vars(a.Value, a.Variables)
	}
	where = "env"
	for _, e := range p.env() {
		if e.Value == "" {
			add(e.Name, e.Input)
			continue
		}
		vars(e.Value, e.Variables)
	}
	return out
}

// run is a package's arguments after its program, and its environment, with values filled
// in. A value that is empty leaves its argument or variable out.
func (p Package) run(values map[string]string) ([]string, map[string]string) {
	fill := func(s string) (string, bool) {
		filled := false
		out := variable.ReplaceAllStringFunc(s, func(m string) string {
			v := values[m[1:len(m)-1]]
			filled = filled || v != ""
			return v
		})
		return out, filled || !variable.MatchString(s)
	}
	var args []string
	for _, a := range p.PackageArguments {
		v, ok := fill(a.Value)
		if a.Value == "" {
			v = values[a.fieldName()]
			ok = v != ""
		}
		switch {
		case !ok:
		case a.Type == "named" && a.Value == "" && a.Format == "boolean":
			if v == "true" {
				args = append(args, a.Name)
			}
		case a.Type == "named":
			args = append(args, a.Name+"="+v)
		default:
			args = append(args, v)
		}
	}
	env := map[string]string{}
	for _, e := range p.env() {
		v, ok := fill(e.Value)
		if e.Value == "" {
			v = values[e.Name]
			ok = v != ""
		}
		if ok {
			env[e.Name] = v
		}
	}
	return args, env
}

// packageOf returns the package a target names.
func packageOf(sj ServerJSON, target string) (Package, error) {
	n, ok := strings.CutPrefix(target, "package:")
	i, err := strconv.Atoi(n)
	if !ok || err != nil || i < 0 || i >= len(sj.Packages) {
		return Package{}, invalid("target %q: the server.json has %d packages", target, len(sj.Packages))
	}
	return sj.Packages[i], nil
}

// PackageOf returns the package a package server runs.
func PackageOf(m store.MCPServer) (Package, error) {
	var sj ServerJSON
	if err := json.Unmarshal(m.ServerJSON, &sj); err != nil {
		return Package{}, fmt.Errorf("server %s: %w", m.Slug, err)
	}
	return packageOf(sj, m.Target)
}

// installRequest is what the broker's guest agent installs for a server: its package, and its
// companions, each download pinned to the hash an earlier install of its source found.
func installRequest(slug string, in store.MCPInstall, companions []store.MCPCompanion) (agentproto.MCPInstall, error) {
	req := agentproto.MCPInstall{Server: slug, Registry: in.Registry, Package: in.Package, Version: in.Version, Bin: in.Bin, Python: in.Python}
	if in.Registry == agentproto.RegistryOCI {
		req.Version, req.Size = in.Integrity, in.Size // the digest: a tag may move
	}
	m := store.MCPServer{Install: &in}
	for _, c := range companions {
		ci, err := companionInstall(c, pinOf(m, c))
		if err != nil {
			return req, err
		}
		req.Companions = append(req.Companions, ci)
	}
	return req, nil
}

// Command is what Studio runs for a package server, as the setup form shows it before the
// install and the server's page after it.
type Command struct {
	Install []string          `json:"install" doc:"The commands the install runs in the broker VM, in order, as the agent user"`
	Hosts   []string          `json:"hosts" doc:"The hosts the install downloads from. The broker VM reaches them during the install only; afterwards it asks for each host, as a computer does. A companion's download may also reach the hosts it redirects to"`
	Run     string            `json:"run" doc:"The command each computer's process runs: the installed program and its arguments"`
	Env     map[string]string `json:"env" doc:"The variables the process gets from fields and extra settings: a secret one's value as ****, or its placeholder in placeholder mode"`
	// Companions are the commands the server's companion programs run, by name.
	Companions map[string]string `json:"companions,omitempty" doc:"The command each companion program runs, by name"`
}

// CommandOf is the command of package p, installed for server slug as in, with values filled
// in: secret ones as **** and placeholders as they are. Before the first install, the program
// is where the install will put it.
func CommandOf(slug string, p Package, in store.MCPInstall, values map[string]string, companions []store.MCPCompanion) Command {
	req, err := installRequest(slug, in, companions)
	if err != nil {
		req.Companions = nil
	}
	c := Command{Install: []string{}, Hosts: append(agentproto.MCPInstallHosts(in.Registry), agentproto.CompanionHosts(req)...), Env: map[string]string{}}
	image := in.Registry == agentproto.RegistryOCI
	steps := agentproto.MCPInstallSteps(req)
	if image {
		if r, err := p.imageRef(); err == nil {
			c.Hosts = r.Hosts()
		}
		if req.Version == "" {
			// The registry didn't say yet: the install pins the tag's digest.
			steps = []agentproto.MCPStep{{Args: []string{"docker", "pull", strings.TrimSuffix(in.Package+":"+in.Version, ":")}}}
		}
	}
	for _, step := range steps {
		line := shellLine(step.Args)
		if step.Stdin != "" {
			line = "printf '%s\\n' " + shellQuote(strings.TrimSuffix(step.Stdin, "\n")) + " | " + line
		}
		c.Install = append(c.Install, line)
	}
	program := in.Path
	if program == "" {
		program = expectedProgram(req, in.Version)
	}
	args, env := p.run(values)
	c.Run = shellLine(append([]string{program}, args...))
	if run, err := startImage(p, in); err == nil && image {
		c.Run = shellLine(agentproto.MCPImageCommand(agentproto.StartMCP{Server: slug, Command: append([]string{program}, args...), Env: env, Image: run}, ""))
	}
	maps.Copy(c.Env, env)
	if len(companions) > 0 {
		c.Companions = companionCommands(slug, companions, &in)
	}
	return c
}

// expectedProgram is where an install of in will most likely put its program, for showing
// before it ran: the guest picks it as npx or uvx would.
func expectedProgram(in agentproto.MCPInstall, tag string) string {
	switch {
	case in.Registry == agentproto.RegistryOCI && in.Version == "": // not resolved yet
		return strings.TrimSuffix(in.Package+":"+tag, ":")
	case in.Registry == agentproto.RegistryOCI:
		return agentproto.MCPImageProgram(in.Package, in.Version)
	}
	name := in.Bin
	if name == "" {
		name = in.Package[strings.LastIndex(in.Package, "/")+1:]
	}
	if in.Registry == agentproto.RegistryPyPI {
		return path.Join(agentproto.MCPDir(in.Server), "venv", "bin", name)
	}
	return path.Join(agentproto.MCPDir(in.Server), "node_modules", ".bin", name)
}

// displayValues are a server's values for showing: secret ones as ****, those in placeholder
// mode as the placeholder.
func displayValues(m store.MCPServer, fields []SetupField) map[string]string {
	out := maps.Clone(m.FieldValues)
	if out == nil {
		out = map[string]string{}
	}
	for _, f := range fields {
		if !f.Secret {
			continue
		}
		switch {
		case m.Placeholders[f.Name] != "":
			out[f.Name] = m.Placeholders[f.Name]
		case m.Secrets[f.Name] != "":
			out[f.Name] = "****"
		}
	}
	return out
}

// ParsedCommand is the command of package i of custom JSON before any value is given: a field
// shows as {name}, a value the JSON held as it is, and a secret one as ****.
func ParsedCommand(p Parsed, i int) Command {
	pkg := p.Server.Packages[i]
	values := map[string]string{}
	for _, f := range pkg.Fields() {
		switch {
		case f.Secret && p.Values[f.Name] != "":
			values[f.Name] = "****"
		case p.Values[f.Name] != "":
			values[f.Name] = p.Values[f.Name]
		case f.Default != "":
			values[f.Name] = f.Default
		default:
			values[f.Name] = "{" + f.Name + "}"
		}
	}
	return CommandOf(p.Slug, pkg, p.install(i), values, nil)
}

// install is what an install of package i of p starts from.
func (p Parsed) install(i int) store.MCPInstall {
	pkg := p.Server.Packages[i]
	in := store.MCPInstall{Registry: pkg.RegistryType}
	in.Package, in.Version = pkg.named()
	if i < len(p.Images) && p.Images[i] != nil {
		pin(&in, *p.Images[i])
	}
	if i == 0 {
		in.Bin = p.Bin
	}
	if i < len(p.Pythons) {
		in.Python, in.RequiresPython = p.Pythons[i], p.RequiresPython[i]
	}
	return in
}

// ServerCommand is the command of a package server as its page shows it.
func ServerCommand(m store.MCPServer) (Command, bool) {
	if m.Install == nil {
		return Command{}, false
	}
	p, err := PackageOf(m)
	if err != nil {
		return Command{}, false
	}
	values := displayValues(m, append(p.Fields(), ExtraFields(m.Extras)...))
	c := CommandOf(m.Slug, p, *m.Install, values, m.Companions)
	withExtraEnv(c.Env, m.Extras, values)
	return c, true
}

func shellLine(args []string) string {
	q := make([]string, len(args))
	for i, a := range args {
		q[i] = shellQuote(a)
	}
	return strings.Join(q, " ")
}

var shellSafe = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./-]+$`)

func shellQuote(s string) string {
	if shellSafe.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// parseStdio converts a Claude-style stdio entry into a server.json with one package. Studio
// installs the package at setup and runs its program, so the command must be npx or uvx with
// an exact version: `npx -y pkg@1.2.3`, `uvx pkg==1.2.3` or `uvx --from pkg==1.2.3 tool`; or
// docker or podman with `run` and an image. The
// rest of args are the program's, each ${NAME} in them a field. An environment value is the
// variable's own when it is written out, and each ${NAME} in it a field (claudeValue).
func parseStdio(name, command string, args []string, env map[string]string) (Parsed, error) {
	var p Package
	var bin string
	var err error
	switch command {
	case "npx":
		p, bin, args, err = parseNpx(args)
	case "uvx":
		p, bin, args, err = parseUvx(args)
	case "docker", "podman":
		p, args, env, err = parseDocker(args, env)
	case "":
		return Parsed{}, invalid("the stdio entry has no command")
	default:
		return Parsed{}, invalid("command %q: Studio installs servers run with npx or uvx, at an exact version, such as npx -y pkg@1.2.3 or uvx pkg==1.2.3, or a container image with docker run", command)
	}
	if err != nil {
		return Parsed{}, invalid("%v", err)
	}
	p.Transport = &Transport{Type: "stdio"}
	p.RuntimeHint = command
	for _, a := range args {
		arg := Argument{Type: "positional", Input: Input{Value: claudeVariable.ReplaceAllString(a, "{$1}")}}
		for _, m := range claudeVariable.FindAllStringSubmatch(a, -1) {
			if arg.Variables == nil {
				arg.Variables = map[string]Input{}
			}
			arg.Variables[m[1]] = Input{IsRequired: true}
		}
		p.PackageArguments = append(p.PackageArguments, arg)
	}
	values := map[string]string{}
	for _, k := range slices.Sorted(maps.Keys(env)) {
		in, vars, given := claudeValue(k, env[k])
		p.EnvironmentVariables = append(p.EnvironmentVariables, EnvVar{Name: k, Input: in, Variables: vars})
		if given {
			values[k] = env[k]
		}
	}
	if err := checkPackage(p); err != nil {
		return Parsed{}, invalid("%v", err)
	}
	if name == "" {
		name, _ = p.named()
		name = name[strings.LastIndex(name, "/")+1:]
	}
	sj := ServerJSON{Name: "custom/" + slugFrom(name), Title: name, Packages: []Package{p}}
	b, err := json.Marshal(sj)
	if err != nil {
		return Parsed{}, err
	}
	return Parsed{ServerJSON: b, Server: sj, Slug: slugFrom(name), Title: name, Values: values, Unusable: []string{""}, Bin: bin}, nil
}

// parseNpx reads `npx [-y] pkg@version args...` or `npx [-y] -p pkg@version bin args...`.
func parseNpx(args []string) (p Package, bin string, rest []string, err error) {
	spec := ""
	for len(args) > 0 && spec == "" {
		a := args[0]
		args = args[1:]
		switch {
		case a == "-y" || a == "--yes":
		case a == "-p" || a == "--package":
			if len(args) == 0 {
				return p, "", nil, fmt.Errorf("npx %s needs a package", a)
			}
			spec, args = args[0], args[1:]
		case strings.HasPrefix(a, "--package="):
			spec = strings.TrimPrefix(a, "--package=")
		case strings.HasPrefix(a, "-"):
			return p, "", nil, fmt.Errorf("npx option %s isn't supported: give npx -y pkg@1.2.3 and the server's arguments", a)
		default:
			spec = a
		}
		if spec != "" && (a == "-p" || a == "--package" || strings.HasPrefix(a, "--package=")) {
			if len(args) == 0 || strings.HasPrefix(args[0], "-") {
				return p, "", nil, fmt.Errorf("npx --package %s needs the program to run after it", spec)
			}
			bin, args = args[0], args[1:]
		}
	}
	if spec == "" {
		return p, "", nil, errors.New("npx has no package to run")
	}
	at := strings.LastIndex(spec, "@")
	pkg, version := spec, ""
	if at > 0 {
		pkg, version = spec[:at], spec[at+1:]
	}
	if !agentproto.ExactVersion(agentproto.RegistryNPM, version) {
		return p, "", nil, fmt.Errorf("%s isn't pinned to one exact version: give %s@1.2.3", spec, pkg)
	}
	return Package{RegistryType: agentproto.RegistryNPM, Identifier: pkg, Version: version}, bin, args, nil
}

// parseUvx reads `uvx pkg==version args...`, `uvx pkg@version args...` or
// `uvx --from pkg==version tool args...`.
func parseUvx(args []string) (p Package, bin string, rest []string, err error) {
	from := ""
	for len(args) > 0 && strings.HasPrefix(args[0], "-") {
		a := args[0]
		args = args[1:]
		switch {
		case a == "--from":
			if len(args) == 0 {
				return p, "", nil, errors.New("uvx --from needs a package")
			}
			from, args = args[0], args[1:]
		case strings.HasPrefix(a, "--from="):
			from = strings.TrimPrefix(a, "--from=")
		default:
			return p, "", nil, fmt.Errorf("uvx option %s isn't supported: give uvx pkg==1.2.3 and the server's arguments", a)
		}
	}
	if len(args) == 0 {
		return p, "", nil, errors.New("uvx has no tool to run")
	}
	spec := args[0]
	args = args[1:]
	if from != "" {
		bin, spec = spec, from
		if !programName.MatchString(bin) {
			return p, "", nil, fmt.Errorf("uvx --from %s: %q isn't a program name", from, bin)
		}
	}
	pkg, version := spec, ""
	if i := strings.Index(spec, "=="); i > 0 {
		pkg, version = spec[:i], spec[i+2:]
	} else if i := strings.LastIndex(spec, "@"); i > 0 {
		pkg, version = spec[:i], spec[i+1:]
	}
	if !agentproto.ExactVersion(agentproto.RegistryPyPI, version) {
		return p, "", nil, fmt.Errorf("%s isn't pinned to one exact version: give %s==1.2.3", spec, pkg)
	}
	if bin == pkg {
		bin = ""
	}
	return Package{RegistryType: agentproto.RegistryPyPI, Identifier: pkg, Version: version}, bin, args, nil
}
