package agentcall

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// `studio mcp` (docs/agent-cli.md#mcp-servers): the MCP servers Studio gives the computer, as
// commands made at run time from the tools Studio pinned, so a new tool shows up without a new
// command. A call goes through the call socket to Studio, which passes it through the same
// limits and gate as the harness's MCP client's, once the server's CLI usage is on.

// MCPServersCall lists the computer's MCP servers. It is the command's own, like the others
// here: MCP doesn't list them.
var MCPServersCall = Tool{agentproto.MethodMCPServers,
	"List the MCP servers Studio gives this computer: name, title, status, whether CLI usage is on, and how many tools each has.",
	obj(nil, map[string]any{})}

// MCPToolsCall lists a server's tools with their schemas, which the flags are made from.
var MCPToolsCall = Tool{agentproto.MethodMCPTools,
	"List an MCP server's tools as Studio pinned them: name, read or write, policy, description and input schema.",
	obj([]string{"server"}, map[string]any{"server": str("The server's name, as `studio mcp` lists it", "maxLength", 32)})}

// MCPCallCall calls a server's tool.
var MCPCallCall = Tool{agentproto.MethodMCPCall,
	"Call a tool of an MCP server Studio gives this computer, through Studio's limits and gate. The server needs CLI usage allowed; without it, " +
		"Studio asks the user and answers \"awaiting approval\".",
	obj([]string{"server", "tool"}, map[string]any{
		"server":    str("The server's name", "maxLength", 32),
		"tool":      str("The tool's name", "maxLength", 200),
		"arguments": map[string]any{"type": "object", "description": "The tool's arguments"},
		"draft": map[string]any{"type": "boolean", "description": "Raise the call as a draft for the user to fill in or change, then send: " +
			"it waits for them whatever the tool's policy, and the answer says what they changed"},
	})}

// MCPPutCall copies a file to where a local server's tools can read it.
var MCPPutCall = Tool{agentproto.MethodMCPPut,
	"Copy a file of this computer to the machine an MCP server runs on, for a tool that takes a file's path, such as an attachment. Answers the " +
		"path to give the tool. The copy stays as it is for 7 days; a file that changed is copied again.",
	obj([]string{"server", "path"}, map[string]any{
		"server": str("The server's name", "maxLength", 32),
		"path":   str("The file's absolute path, at most 25 MiB", "maxLength", 4096),
	})}

// scriptTools are `studio mcp`'s own tools, which `studio call` takes too.
func scriptTools() []Tool {
	return []Tool{MCPServersCall, MCPToolsCall, MCPCallCall, MCPPutCall, MCPWatchCall, MCPWatchStatusCall, MCPWatchesCall, MCPWatchStopCall}
}

// MCPSubcommands are the words after `studio mcp` that name no server. Studio refuses them as
// a new server's name; a server named so before can be reached with --server.
var MCPSubcommands = []string{"request", "search", "inspect", "propose", "put", "watch", "watches", "help"}

// ExitLimited is a call one of Studio's per-minute limits refused: it says when to try again.
const ExitLimited = 9

// mcpHelpLines are `studio mcp`'s commands, for the help.
var mcpHelpLines = [][2]string{
	{"mcp", "The MCP servers Studio gives this computer, with CLI usage on or off."},
	{"mcp <server>", "A server's tools: read or write, policy, what each does."},
	{"mcp <server> <tool> [--flags]", "Call a tool; its flags come from its schema (--help), --args '{...}' or - gives nested arguments."},
	{"mcp <server> <tool> --draft ...", "Draft a call for the user to fill in or change and send; you hear what they changed."},
	{"mcp put <server> <file>...", "Copy files to a server's machine, for a tool that takes a file's path; prints the paths to give it."},
	{"mcp watch <server> <tool> [--flags]", "Have Studio call a read tool every so often and wake you when its answer changes."},
	{"mcp watches", "This computer's watches; `mcp watch stop <id>` stops one."},
	{"mcp request <name>", "Ask the user for an MCP server you don't have."},
	{"mcp search <name|link>", "Search for an MCP server as the user's Add dialog does; each result has a ref."},
	{"mcp inspect <ref>", "What setting one up takes, as the Add form would show it: fields, secrets, command."},
	{"mcp propose <ref> --note ...", "Propose a setup: the user's Add form, prefilled on a card; they add the secrets."},
}

const mcpHelp = `studio mcp: the MCP servers Studio gives this computer, as commands. A call goes through
Studio, as your MCP client's do: the same limits, the same Allow/Review/Off policy per tool.

  studio mcp                              the servers, with CLI usage on or off
  studio mcp <server>                     a server's tools: read or write, policy, description
  studio mcp <server> <tool> --help       a tool's flags, made from its input schema
  studio mcp <server> <tool> [--flags]    one call: --name value per argument, or
                                          --args '{"nested": {...}}' (- reads stdin); flags win
  studio mcp put <server> <file>...       copy files to the machine the server runs on, for a tool that
                                          takes a file's path, such as an attachment: prints the path to
                                          give it for each (up to 25 MiB a file, kept 7 days)
  studio mcp watch <server> <tool> ...    have Studio call a read tool every so often on the host and
                                          wake you when its answer changes (studio mcp watch --help)
  studio mcp watches                      this computer's watches; studio mcp watch stop <id>
  studio mcp request <name> --reason ...  ask the user for a server you don't have
  studio mcp search <name|link>           search as the user's Add dialog does: the user's servers,
                                          templates, the MCP Registry, npm; a link or npm:<pkg> is looked up
  studio mcp inspect <ref>                what setting one up takes, as the Add form shows it
  studio mcp propose <ref> --note N ...   propose a setup on the user's Home; studio mcp propose --help
  studio mcp --server <name> ...          a server whose name is one of these subcommands

A new server's keys are the user's: a proposal leaves its secret fields to them, and they fill
them in on its card in Studio. Never ask for a key, token or password in the chat.

A call's own flags: --args, --json (print the whole result as JSON; --raw is the same),
--wait (wait for the user's decision, then call) and --draft (raise the call as a draft on the
user's Home, even for a tool at Allow: they fill it in or change it, then send it or decline).
After the tool, a tool's argument of the same name wins; before the server they are always the
command's: studio mcp --json <server> <tool>. -h and --help always show the help.

The user may edit a call on its card before allowing it, or a draft before sending it. The call
then runs with their changes: stderr says what they changed and their note, before the result.

A call needs the server's CLI usage switch on; without it, Studio asks the user once ("wants to
script") and exits 75. Listing needs nothing. Output: the tool's structuredContent as JSON, else
its text. A tool's error exits 1 with its text on stderr.

Exit codes: 0 done, 1 the tool failed or Studio refused, 2 a usage mistake, 9 a per-minute limit
(it says when to try again), 75 waiting for the user: a review, the daily cap or CLI usage.
--wait waits for the user's answer, then makes the call. A watch's --wait exits 124 when it ran
out of time without firing.`

// runMCP is `studio mcp ...`.
func runMCP(ctx context.Context, c Caller, args []string, env CLIEnv) int {
	var opts mcpOpts
	server := ""
	// The command's own flags before the server, where no tool's argument takes them.
	for len(args) > 0 && strings.HasPrefix(args[0], "-") && args[0] != "-" {
		name, value, hasValue := strings.Cut(strings.TrimLeft(args[0], "-"), "=")
		args = args[1:]
		next := func() (string, error) {
			if hasValue {
				return value, nil
			}
			if len(args) == 0 {
				return "", fmt.Errorf("--%s needs a value", name)
			}
			v := args[0]
			args = args[1:]
			return v, nil
		}
		var err error
		switch name {
		case "h", "help":
			fmt.Fprintln(env.Stdout, mcpHelp)
			return ExitOK
		case "server":
			if server, err = next(); err == nil && server == "" {
				err = errors.New("--server needs a server's name")
			}
		default:
			var ok bool
			if ok, err = opts.set(name, value, hasValue, next); !ok && err == nil {
				err = fmt.Errorf("unknown flag --%s; `studio mcp --help` explains the command", name)
			}
		}
		if err != nil {
			fmt.Fprintf(env.Stderr, "studio mcp: %v\n", err)
			return ExitUsage
		}
	}
	if server == "" {
		if len(args) == 0 {
			return mcpServers(ctx, c, opts.raw, env)
		}
		switch args[0] {
		case "help":
			fmt.Fprintln(env.Stdout, mcpHelp)
			return ExitOK
		case "request", "search", "inspect", "propose":
			cmd, rest, _ := findCommand(commands(), append([]string{"mcp"}, args...))
			return runCommand(ctx, c, cmd, rest, env)
		case "put":
			return mcpPut(ctx, c, args[1:], env)
		case "watch":
			return runWatchCmd(ctx, c, args[1:], env)
		case "watches":
			return mcpWatches(ctx, c, args[1:], env)
		}
		if strings.HasPrefix(args[0], "-") {
			fmt.Fprintf(env.Stderr, "studio mcp: unknown argument %s; `studio mcp --help` explains the command\n", args[0])
			return ExitUsage
		}
		server, args = args[0], args[1:]
	}
	if len(args) == 0 || len(args) == 1 && slices.Contains([]string{"--json", "--help", "-h", "help"}, args[0]) {
		return mcpTools(ctx, c, server, opts.raw || len(args) == 1 && args[0] == "--json", env)
	}
	tool, rest := args[0], args[1:]
	t, code := mcpTool(ctx, c, server, tool, env)
	if code != ExitOK {
		return code
	}
	params, err := parseToolArgs(t.InputSchema, rest, env, callFlags, &opts)
	if errors.Is(err, errHelp) {
		printMCPToolHelp(env.Stdout, "mcp "+server+" "+t.Name, t, callFlagHelp, "studio mcp --json "+server+" "+t.Name)
		return ExitOK
	}
	if err != nil {
		fmt.Fprintf(env.Stderr, "studio mcp %s %s: %v\n", server, tool, err)
		return ExitUsage
	}
	return callMCPTool(ctx, c, server, tool, params, opts, env)
}

// runCommand parses a command's arguments and makes its call.
func runCommand(ctx context.Context, c Caller, cmd command, rest []string, env CLIEnv) int {
	inv, err := parseArgs(ctx, cmd, rest, env)
	if errors.Is(err, errHelp) {
		printCommandHelp(env.Stdout, cmd)
		return ExitOK
	}
	if err != nil {
		fmt.Fprintf(env.Stderr, "studio %s: %v\n", strings.Join(cmd.words, " "), err)
		return ExitUsage
	}
	return invoke(ctx, c, cmd.tool.Name, inv, env)
}

// mcpServer is a server as mcp_servers lists it.
type mcpServer struct {
	Slug      string `json:"slug"`
	Title     string `json:"title"`
	Status    string `json:"status"`
	Scripting bool   `json:"scripting"`
	Tools     int    `json:"tools"`
	Limits    struct {
		Reads  int `json:"reads"`
		Writes int `json:"writes"`
		Day    int `json:"day"`
	} `json:"limits"`
}

// mcpToolDef is a tool as mcp_tools lists it.
type mcpToolDef struct {
	Name          string         `json:"name"`
	Description   string         `json:"description"`
	Note          string         `json:"note"`
	ReadOnly      bool           `json:"readOnly"`
	TreatedAsRead bool           `json:"treatedAsRead"`
	Policy        string         `json:"policy"`
	InputSchema   map[string]any `json:"inputSchema"`
}

// mcpPut is `studio mcp put <server> <file>...`.
func mcpPut(ctx context.Context, c Caller, args []string, env CLIEnv) int {
	help := slices.ContainsFunc(args, func(a string) bool { return a == "-h" || a == "--help" })
	if help || len(args) < 2 {
		w, code := env.Stderr, ExitUsage
		if help {
			w, code = env.Stdout, ExitOK
		}
		fmt.Fprintln(w, "usage: studio mcp put <server> <file>...\nCopies files to the machine the server runs on and prints the path of each there, to give its tools.")
		return code
	}
	for _, file := range args[1:] {
		raw, err := call(ctx, c, agentproto.MethodMCPPut, map[string]any{"server": args[0], "path": fromHere(env, file)})
		if err != nil {
			fmt.Fprintf(env.Stderr, "studio mcp put: %v\n", err)
			return ExitFailed
		}
		var out struct {
			Path string `json:"path"`
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			fmt.Fprintf(env.Stderr, "studio mcp put: %v\n", err)
			return ExitFailed
		}
		fmt.Fprintln(env.Stdout, out.Path)
	}
	return ExitOK
}

func mcpServers(ctx context.Context, c Caller, asJSON bool, env CLIEnv) int {
	raw, err := call(ctx, c, agentproto.MethodMCPServers, map[string]any{})
	if err != nil {
		fmt.Fprintf(env.Stderr, "studio mcp: %v\n", err)
		return ExitFailed
	}
	if asJSON {
		fmt.Fprintln(env.Stdout, string(raw))
		return ExitOK
	}
	var out struct {
		Servers []mcpServer `json:"servers"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		fmt.Fprintf(env.Stderr, "studio mcp: %v\n", err)
		return ExitFailed
	}
	if len(out.Servers) == 0 {
		fmt.Fprintln(env.Stdout, "Studio gives this computer no MCP servers. `studio mcp request <name> --reason <why>` asks the user for one.")
		return ExitOK
	}
	w := tabwriter.NewWriter(env.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "SERVER\tTITLE\tSTATUS\tSCRIPTING\tTOOLS\tLIMITS")
	for _, s := range out.Servers {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%d\t%s, %s a minute; %s a day\n", s.Slug, s.Title, s.Status, onOff(s.Scripting), s.Tools,
			Plural(s.Limits.Reads, "read"), Plural(s.Limits.Writes, "write"), Plural(s.Limits.Day, "call"))
	}
	w.Flush()
	for _, s := range out.Servers {
		if slices.Contains(MCPSubcommands, s.Slug) {
			fmt.Fprintf(env.Stdout, "\n`studio mcp %s` is the subcommand: reach the server %s with `studio mcp --server %s ...`.", s.Slug, s.Slug, s.Slug)
		}
	}
	fmt.Fprintln(env.Stdout, "\n`studio mcp <server>` lists a server's tools; `studio mcp --help` explains the rest.")
	return ExitOK
}

// Plural is n with its noun, as 1 tool or 1,000 calls.
func Plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return Thousands(n) + " " + noun + "s"
}

// Thousands writes n with commas between its thousands, as 1,000.
func Thousands(n int) string {
	if n < 0 {
		return "-" + Thousands(-n)
	}
	s := strconv.Itoa(n)
	var b strings.Builder
	for i, r := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(r)
	}
	return b.String()
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

// fetchTools asks Studio for a server's tools, as it pinned them now.
func fetchTools(ctx context.Context, c Caller, server string) (json.RawMessage, mcpServer, []mcpToolDef, error) {
	raw, err := call(ctx, c, agentproto.MethodMCPTools, map[string]any{"server": server})
	if err != nil {
		return nil, mcpServer{}, nil, err
	}
	var out struct {
		Server mcpServer    `json:"server"`
		Tools  []mcpToolDef `json:"tools"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, mcpServer{}, nil, err
	}
	return raw, out.Server, out.Tools, nil
}

func mcpTools(ctx context.Context, c Caller, server string, asJSON bool, env CLIEnv) int {
	raw, srv, tools, err := fetchTools(ctx, c, server)
	if err != nil {
		fmt.Fprintf(env.Stderr, "studio mcp %s: %v\n", server, err)
		return ExitFailed
	}
	if asJSON {
		fmt.Fprintln(env.Stdout, string(raw))
		return ExitOK
	}
	how := "on: its tools are commands here"
	if !srv.Scripting {
		how = "off: a call asks the user to turn it on first"
	}
	fmt.Fprintf(env.Stdout, "%s (%s), %s. CLI usage is %s.\n\n", srv.Slug, srv.Title, Plural(len(tools), "tool"), how)
	w := tabwriter.NewWriter(env.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "TOOL\tKIND\tPOLICY\tDESCRIPTION")
	for _, t := range tools {
		kind := "write"
		if t.ReadOnly {
			kind = "read"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", t.Name, kind, t.Policy, firstLine(t.Description))
	}
	w.Flush()
	// The user's notes on tools, which the descriptions end with, in full: a table cuts them.
	first := true
	for _, t := range tools {
		if t.Note == "" {
			continue
		}
		if first {
			fmt.Fprintln(env.Stdout, "\nThe user's notes on tools:")
			first = false
		}
		fmt.Fprintf(env.Stdout, "  %s: %s\n", t.Name, t.Note)
	}
	fmt.Fprintf(env.Stdout, "\n`studio mcp %s <tool> --help` shows a tool's flags.\n", srv.Slug)
	return ExitOK
}

// mcpTool finds a server's tool for its flags.
func mcpTool(ctx context.Context, c Caller, server, tool string, env CLIEnv) (mcpToolDef, int) {
	_, srv, tools, err := fetchTools(ctx, c, server)
	if err != nil {
		fmt.Fprintf(env.Stderr, "studio mcp %s: %v\n", server, err)
		return mcpToolDef{}, ExitFailed
	}
	for _, t := range tools {
		if t.Name == tool {
			normalizeSchema(t.InputSchema)
			return t, ExitOK
		}
	}
	hint := ""
	names := make([]string, 0, len(tools))
	for _, t := range tools {
		names = append(names, t.Name)
	}
	if near := agentproto.NearestName(tool, names); near != "" {
		hint = ". Did you mean " + near + "?"
	}
	fmt.Fprintf(env.Stderr, "studio mcp: %s has no tool %q%s; `studio mcp %s` lists them\n", srv.Slug, tool, hint, srv.Slug)
	return mcpToolDef{}, ExitUsage
}

// firstLine is a description's first line, cut for a table.
func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return firstSentence(strings.TrimSpace(s))
}

// normalizeSchema makes a schema decoded from JSON read like Studio's own: required and an
// enum of strings as []string, and a type that may be null as its other type.
func normalizeSchema(schema map[string]any) {
	if schema == nil {
		return
	}
	if r, ok := schema["required"].([]any); ok {
		schema["required"] = stringsOf(r)
	}
	props, _ := schema["properties"].(map[string]any)
	for _, v := range props {
		p, ok := v.(map[string]any)
		if !ok {
			continue
		}
		if types, ok := p["type"].([]any); ok {
			for _, t := range types {
				if s, ok := t.(string); ok && s != "null" {
					p["type"] = s
					break
				}
			}
		}
		if e, ok := p["enum"].([]any); ok {
			if list := stringsOf(e); len(list) == len(e) {
				p["enum"] = list
			} else {
				delete(p, "enum")
			}
		}
	}
}

// stringsOf is the strings of a list.
func stringsOf(list []any) []string {
	out := make([]string, 0, len(list))
	for _, v := range list {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// mcpOpts are a tool command's own flags.
type mcpOpts struct {
	wait, raw bool
	// draft is --draft: the call waits for the user to fill it in and send it.
	draft bool
	// args is --args: the tool's arguments as a JSON object, or - to read them from stdin.
	args    string
	argsSet bool
}

// callFlags are a call's own flags after the tool, where the tool has no argument of the name.
var callFlags = []string{"args", "draft", "json", "raw", "wait"}

// ownFlag is one of a command's own flags, for a tool's help.
type ownFlag struct {
	names       []string
	usage, help string
}

// callFlagHelp are a call's own flags, for a tool's help.
var callFlagHelp = []ownFlag{
	{[]string{"args"}, "--args '{...}'", "the arguments as JSON, - reads them from stdin; a flag wins over it"},
	{[]string{"json", "raw"}, "--json, --raw", "print the whole result as JSON"},
	{[]string{"wait"}, "--wait", "wait for the user's decision, then call"},
	{[]string{"draft"}, "--draft", "raise it as a draft for the user to fill in or change, then send"},
}

// set reads one of a call's own flags: name without its dashes, value and hasValue its
// =value, next the value that follows. It reports whether name was one.
func (o *mcpOpts) set(name, value string, hasValue bool, next func() (string, error)) (bool, error) {
	var err error
	switch name {
	case "wait":
		o.wait, err = boolFlag(name, value, hasValue)
	case "draft":
		o.draft, err = boolFlag(name, value, hasValue)
	case "raw", "json":
		o.raw, err = boolFlag(name, value, hasValue)
	case "args":
		o.args, err = next()
		o.argsSet = err == nil
	default:
		return false, nil
	}
	return true, err
}

// boolFlag is a flag that is true on its own, or --name=true or false.
func boolFlag(name, value string, hasValue bool) (bool, error) {
	if !hasValue {
		return true, nil
	}
	b, err := strconv.ParseBool(value)
	if err != nil {
		return false, fmt.Errorf("--%s is true or false", name)
	}
	return b, nil
}

// flagKey finds the property a flag names: its name as it is, or with - for _.
func flagKey(props map[string]any, name string) (string, bool) {
	if _, ok := props[name]; ok {
		return name, true
	}
	if k := strings.ReplaceAll(name, "-", "_"); props[k] != nil {
		return k, true
	}
	return "", false
}

// toolFlag finds the tool's argument a flag names: --name, or --name-file for a string read
// from a file or stdin. -h and --help are never the tool's.
func toolFlag(props map[string]any, name string) (key string, fromFile, ok bool) {
	if name == "h" || name == "help" {
		return "", false, false
	}
	if key, ok := flagKey(props, name); ok {
		return key, false, true
	}
	if k, isFile := strings.CutSuffix(name, "-file"); isFile {
		if key, ok := flagKey(props, k); ok {
			return key, true, true
		}
	}
	return "", false, false
}

// takesValue says whether a tool's flag takes the argument after it as its value.
func takesValue(props map[string]any, key string, fromFile bool) bool {
	s, _ := props[key].(map[string]any)
	return fromFile || s["type"] != "boolean"
}

// parseToolArgs turns a tool command's flags into the tool's arguments: a --flag per property
// (--<flag>-file reads a string from a file or stdin), which wins over --args '{...}' (or -
// for stdin). A flag the tool has is the tool's; of the others, those in own are the
// command's, into opts. -h and --help are the help.
func parseToolArgs(schema map[string]any, args []string, env CLIEnv, own []string, opts *mcpOpts) (map[string]any, error) {
	params := map[string]any{}
	props, _ := schema["properties"].(map[string]any)
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "-") || a == "-" || a == "--" {
			return nil, fmt.Errorf("a tool takes flags, not %q: --<argument> <value>, or --args '{...}'", a)
		}
		name, value, hasValue := strings.Cut(strings.TrimLeft(a, "-"), "=")
		next := func() (string, error) {
			if hasValue {
				return value, nil
			}
			if i+1 >= len(args) {
				return "", fmt.Errorf("%s needs a value", a)
			}
			i++
			return args[i], nil
		}
		if name == "h" || name == "help" {
			return nil, errHelp
		}
		key, fromFile, ok := toolFlag(props, name)
		if !ok {
			if slices.Contains(own, name) {
				if _, err := opts.set(name, value, hasValue, next); err != nil {
					return nil, err
				}
				continue
			}
			return nil, fmt.Errorf("unknown flag --%s; --help lists the tool's", name)
		}
		s, _ := props[key].(map[string]any)
		if !takesValue(props, key, fromFile) {
			b, err := boolFlag(name, value, hasValue)
			if err != nil {
				return nil, err
			}
			params[key] = b
			continue
		}
		v, err := next()
		if err != nil {
			return nil, err
		}
		if fromFile {
			data, err := readArg(env, v)
			if err != nil {
				return nil, err
			}
			params[key] = string(data)
			continue
		}
		if params[key], err = convert(key, s, v); err != nil {
			return nil, err
		}
	}
	if opts.argsSet {
		raw := []byte(opts.args)
		if opts.args == "-" {
			var err error
			if raw, err = io.ReadAll(io.LimitReader(env.Stdin, agentproto.MaxCallLine)); err != nil {
				return nil, err
			}
		}
		var base map[string]any
		if err := json.Unmarshal(raw, &base); err != nil {
			return nil, fmt.Errorf("--args takes the arguments as a JSON object: %v", err)
		}
		for k, v := range base {
			if _, set := params[k]; !set {
				params[k] = v
			}
		}
	}
	required, _ := schema["required"].([]string)
	for _, r := range required {
		if _, ok := params[r]; !ok {
			if r == "help" || r == "h" {
				return nil, fmt.Errorf("give %s in --args, as -h and --help show the help", r)
			}
			return nil, fmt.Errorf("give --%s", r)
		}
	}
	return params, nil
}

// printMCPToolHelp shows a tool's flags, made from its schema, then the command's own: each
// once, and those the tool has a flag of the name for as flags before the server only (as in
// before).
func printMCPToolHelp(w io.Writer, words string, t mcpToolDef, own []ownFlag, before string) {
	kind := "a write: it may change something"
	if t.ReadOnly {
		kind = "a read: the server marks it read-only"
		if t.TreatedAsRead {
			kind = "a read: the user treats it as one"
		}
	}
	fmt.Fprintf(w, "studio %s [--flags]   (%s; policy %s)\n\n%s\n", words, kind, t.Policy, strings.TrimSpace(t.Description))
	props, _ := t.InputSchema["properties"].(map[string]any)
	schema := t.InputSchema
	var inArgs []string
	for _, k := range []string{"h", "help"} {
		if _, ok := props[k]; ok {
			inArgs = append(inArgs, k)
		}
	}
	if len(inArgs) > 0 {
		schema = maps.Clone(t.InputSchema)
		p := maps.Clone(props)
		for _, k := range inArgs {
			delete(p, k)
		}
		schema["properties"] = p
	}
	printArguments(w, command{words: strings.Fields(words), tool: Tool{Name: t.Name, Description: t.Description, InputSchema: schema}, external: true})
	for _, k := range inArgs {
		fmt.Fprintf(w, "  The tool's %q goes in --args: -h and --help always show this help.\n", k)
	}
	fmt.Fprintf(w, "\nThe command's own flags, which also go before the server (%s ...):\n", before)
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for _, f := range own {
		shadowed := 0
		for _, n := range f.names {
			if _, _, ok := toolFlag(props, n); ok {
				shadowed++
			}
		}
		help := f.help
		switch {
		case shadowed == len(f.names):
			help = "only before the server, as the tool's arguments above take the name: " + help
		case shadowed > 0:
			help += " (one of them only before the server, as an argument above takes its name)"
		}
		fmt.Fprintf(tw, "  %s\t%s\n", f.usage, help)
	}
	fmt.Fprintf(tw, "  -h, --help\tthis help\n")
	tw.Flush()
}

// callMCPTool makes the call and prints the tool's answer. A call that waits for the user
// exits 75, or with --wait waits for the answer and then makes it.
func callMCPTool(ctx context.Context, c Caller, server, tool string, params map[string]any, opts mcpOpts, env CLIEnv) int {
	args := map[string]any{"server": server, "tool": tool, "arguments": params}
	if opts.draft {
		args["draft"] = true
	}
	for round := 0; ; round++ {
		raw, err := call(ctx, c, agentproto.MethodMCPCall, args)
		if err != nil {
			fmt.Fprintf(env.Stderr, "studio mcp: %v\n", err)
			return ExitFailed
		}
		var ans struct {
			Status     string          `json:"status"`
			Result     json.RawMessage `json:"result"`
			Approval   string          `json:"approval"`
			RetryAfter int             `json:"retryAfter"`
			Message    string          `json:"message"`
			Source     string          `json:"source"`
			Removed    string          `json:"removed"`
			Edited     *struct {
				Approval string                 `json:"approval"`
				Changes  []agentproto.ArgChange `json:"changes"`
				Note     string                 `json:"note"`
			} `json:"edited"`
		}
		if err := json.Unmarshal(raw, &ans); err != nil {
			fmt.Fprintf(env.Stderr, "studio mcp: %v\n", err)
			return ExitFailed
		}
		switch ans.Status {
		case "limited":
			fmt.Fprintf(env.Stderr, "studio mcp: %s\n", ans.Message)
			return ExitLimited
		case "awaiting approval":
			if !opts.wait || round >= 3 {
				fmt.Fprintf(env.Stderr, "studio mcp: %s\n", ans.Message)
				fmt.Fprintf(env.Stderr, "studio mcp: waiting for the user; `studio wait %s` waits for the answer, or run it again with --wait\n", ans.Approval)
				return ExitWaiting
			}
			st, code := waitApproval(ctx, c, ans.Approval, env)
			if code != ExitOK {
				return code
			}
			if st.Kind == "mcp.call" {
				// The call ran on the user's Allow: its result is the answer.
				var res struct {
					Status  string                 `json:"status"`
					Result  json.RawMessage        `json:"result"`
					Error   string                 `json:"error"`
					Note    string                 `json:"note"`
					Draft   bool                   `json:"draft"`
					Edited  bool                   `json:"edited"`
					Changes []agentproto.ArgChange `json:"changes"`
					Source  string                 `json:"source"`
					Removed string                 `json:"removed"`
				}
				_ = json.Unmarshal(st.Result, &res)
				if res.Edited {
					printEdit(env, ans.Approval, res.Changes, res.Note)
				}
				if len(res.Result) > 0 {
					printSource(env, res.Source, res.Removed)
					return printToolResult(res.Result, opts, env)
				}
				msg := "the user denied the call"
				if res.Draft {
					msg = "the user declined the draft"
				}
				switch {
				case res.Error != "":
					msg = "the call failed: " + res.Error
				case res.Note != "" && !res.Edited:
					msg += ": " + res.Note
				case st.Status == "dismissed":
					msg = "the call's card was closed without an answer"
				}
				fmt.Fprintf(env.Stderr, "studio mcp: %s\n", msg)
				return ExitFailed
			}
			if st.Status != "approved" {
				var res struct {
					Message string `json:"message"`
				}
				_ = json.Unmarshal(st.Result, &res)
				if res.Message == "" {
					res.Message = "the user said no"
				}
				fmt.Fprintf(env.Stderr, "studio mcp: %s\n", res.Message)
				return ExitFailed
			}
			continue // allowed: make the call
		}
		if e := ans.Edited; e != nil {
			printEdit(env, e.Approval, e.Changes, e.Note)
		}
		printSource(env, ans.Source, ans.Removed)
		return printToolResult(ans.Result, opts, env)
	}
}

// printEdit says on stderr what the user changed in a call before it ran, and their note, as
// a soul edit's approval_status does.
func printEdit(env CLIEnv, approval string, changes []agentproto.ArgChange, note string) {
	fmt.Fprintf(env.Stderr, "studio mcp: the user edited the call in Studio before it ran (approval %s):\n", approval)
	for _, c := range changes {
		fmt.Fprintf(env.Stderr, "  %s\n", c)
	}
	if note != "" {
		fmt.Fprintf(env.Stderr, "studio mcp: their note: %s\n", note)
	}
}

// approvalState is what approval_status says of an approval.
type approvalState struct {
	Kind    string          `json:"kind"`
	Status  string          `json:"status"`
	Settled bool            `json:"settled"`
	Result  json.RawMessage `json:"result"`
}

// waitApproval asks approval_status again until the approval is settled.
func waitApproval(ctx context.Context, c Caller, id string, env CLIEnv) (approvalState, int) {
	for {
		raw, err := call(ctx, c, agentproto.MethodApprovalStatus, map[string]any{"approval": id})
		if err != nil {
			fmt.Fprintf(env.Stderr, "studio mcp: %v\n", err)
			return approvalState{}, ExitFailed
		}
		var st approvalState
		if err := json.Unmarshal(raw, &st); err != nil {
			fmt.Fprintf(env.Stderr, "studio mcp: %v\n", err)
			return st, ExitFailed
		}
		if st.Settled {
			return st, ExitOK
		}
		if !sleep(ctx, env.Poll) {
			return st, ExitFailed
		}
	}
}

// printToolResult prints a tool's answer: its structuredContent as JSON where it has one,
// else its text; --raw the whole result. An error result exits 1 with its text on stderr.
// printSource says on stderr where a result came from and what Studio removed from it, so a
// script's stdout stays the server's own output.
func printSource(env CLIEnv, source, removed string) {
	for _, line := range []string{source, removed} {
		if line != "" {
			fmt.Fprintln(env.Stderr, line)
		}
	}
}

func printToolResult(raw json.RawMessage, opts mcpOpts, env CLIEnv) int {
	var res struct {
		Content []struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			MIMEType string `json:"mimeType"`
		} `json:"content"`
		StructuredContent json.RawMessage `json:"structuredContent"`
		IsError           bool            `json:"isError"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		fmt.Fprintf(env.Stderr, "studio mcp: the result doesn't read: %v\n", err)
		return ExitFailed
	}
	if opts.raw {
		fmt.Fprintln(env.Stdout, string(raw))
		if res.IsError {
			return ExitFailed
		}
		return ExitOK
	}
	var text []string
	for _, c := range res.Content {
		switch {
		case c.Type == "text":
			text = append(text, strings.TrimRight(c.Text, "\n"))
		case c.Type != "":
			text = append(text, fmt.Sprintf("(%s content %s: --raw prints it)", c.Type, c.MIMEType))
		}
	}
	if res.IsError {
		fmt.Fprintf(env.Stderr, "%s\n", strings.Join(text, "\n"))
		return ExitFailed
	}
	if len(res.StructuredContent) > 0 && string(res.StructuredContent) != "null" {
		var v any
		if err := json.Unmarshal(res.StructuredContent, &v); err == nil {
			out, _ := json.MarshalIndent(v, "", "  ")
			fmt.Fprintln(env.Stdout, string(out))
			return ExitOK
		}
	}
	if len(text) > 0 {
		fmt.Fprintln(env.Stdout, strings.Join(text, "\n"))
	}
	return ExitOK
}
