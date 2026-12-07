package agentcall

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// `studio mcp` (docs/agent-cli.md#mcp-servers): the MCP servers Studio gives the computer, as
// commands made at run time from the tools Studio pinned, so a new tool shows up without a new
// command. A call goes through the call socket to Studio, which passes it through the same
// limits and gate as the harness's MCP client's, once the server's Scripting is on.

// MCPServersCall lists the computer's MCP servers. It is the command's own, like the others
// here: MCP doesn't list them.
var MCPServersCall = Tool{agentproto.MethodMCPServers,
	"List the MCP servers Studio gives this computer: name, title, status, whether Scripting is on, and how many tools each has.",
	obj(nil, map[string]any{})}

// MCPToolsCall lists a server's tools with their schemas, which the flags are made from.
var MCPToolsCall = Tool{agentproto.MethodMCPTools,
	"List an MCP server's tools as Studio pinned them: name, read or write, policy, description and input schema.",
	obj([]string{"server"}, map[string]any{"server": str("The server's name, as `studio mcp` lists it", "maxLength", 32)})}

// MCPCallCall calls a server's tool.
var MCPCallCall = Tool{agentproto.MethodMCPCall,
	"Call a tool of an MCP server Studio gives this computer, through Studio's limits and gate. The server needs Scripting on; without it, " +
		"Studio asks the user and answers \"awaiting approval\".",
	obj([]string{"server", "tool"}, map[string]any{
		"server":    str("The server's name", "maxLength", 32),
		"tool":      str("The tool's name", "maxLength", 200),
		"arguments": map[string]any{"type": "object", "description": "The tool's arguments"},
	})}

// scriptTools are `studio mcp`'s own tools, which `studio call` takes too.
func scriptTools() []Tool {
	return []Tool{MCPServersCall, MCPToolsCall, MCPCallCall, MCPWatchCall, MCPWatchStatusCall, MCPWatchesCall, MCPWatchStopCall}
}

// MCPSubcommands are the words after `studio mcp` that name no server. Studio refuses them as
// a new server's name; a server named so before can be reached with --server.
var MCPSubcommands = []string{"request", "watch", "watches", "help"}

// ExitLimited is a call one of Studio's per-minute limits refused: it says when to try again.
const ExitLimited = 9

// mcpHelpLines are `studio mcp`'s commands, for the help.
var mcpHelpLines = [][2]string{
	{"mcp", "The MCP servers Studio gives this computer, with Scripting on or off."},
	{"mcp <server>", "A server's tools: read or write, policy, what each does."},
	{"mcp <server> <tool> [--flags]", "Call a tool; its flags come from its schema (--help), --json '{...}' or - gives nested arguments."},
	{"mcp watch <server> <tool> [--flags]", "Have Studio call a read tool every so often and wake you when its answer changes."},
	{"mcp watches", "This computer's watches; `mcp watch stop <id>` stops one."},
	{"mcp request <name>", "Ask the user for an MCP server you don't have."},
}

const mcpHelp = `studio mcp: the MCP servers Studio gives this computer, as commands. A call goes through
Studio, as your MCP client's do: the same limits, the same Allow/Review/Off policy per tool.

  studio mcp                              the servers, with Scripting on or off
  studio mcp <server>                     a server's tools: read or write, policy, description
  studio mcp <server> <tool> --help       a tool's flags, made from its input schema
  studio mcp <server> <tool> [--flags]    one call: --name value per argument, or
                                          --json '{"nested": {...}}' (- reads stdin); flags win
  studio mcp watch <server> <tool> ...    have Studio call a read tool every so often on the host and
                                          wake you when its answer changes (studio mcp watch --help)
  studio mcp watches                      this computer's watches; studio mcp watch stop <id>
  studio mcp request <name> --reason ...  ask the user for a server you don't have
  studio mcp --server <name> ...          a server whose name is one of these subcommands

A call needs the server's Scripting switch on; without it, Studio asks the user once ("wants to
script") and exits 75. Listing needs nothing. Output: the tool's structuredContent as JSON, else
its text; --raw prints the whole result as JSON. A tool's error exits 1 with its text on stderr.

Exit codes: 0 done, 1 the tool failed or Studio refused, 2 a usage mistake, 9 a per-minute limit
(it says when to try again), 75 waiting for the user: a review, the daily cap or Scripting.
--wait waits for the user's answer, then makes the call. A watch's --wait exits 124 when it ran
out of time without firing.`

// runMCP is `studio mcp ...`.
func runMCP(ctx context.Context, c Caller, args []string, env CLIEnv) int {
	server := ""
	if len(args) > 0 && (args[0] == "--server" || strings.HasPrefix(args[0], "--server=")) {
		if v, ok := strings.CutPrefix(args[0], "--server="); ok {
			server, args = v, args[1:]
		} else if len(args) > 1 {
			server, args = args[1], args[2:]
		}
		if server == "" {
			fmt.Fprintln(env.Stderr, "studio mcp: --server needs a server's name")
			return ExitUsage
		}
	}
	if server == "" {
		if len(args) == 0 || len(args) == 1 && args[0] == "--json" {
			return mcpServers(ctx, c, len(args) == 1, env)
		}
		switch args[0] {
		case "help", "--help", "-h":
			fmt.Fprintln(env.Stdout, mcpHelp)
			return ExitOK
		case "request":
			cmd, rest, _ := findCommand(commands(), append([]string{"mcp"}, args...))
			return runCommand(ctx, c, cmd, rest, env)
		case "watch":
			return runWatchCmd(ctx, c, args[1:], env)
		case "watches":
			return mcpWatches(ctx, c, args[1:], env)
		}
		if strings.HasPrefix(args[0], "-") {
			fmt.Fprintf(env.Stderr, "studio mcp: unknown flag %s; `studio mcp --help` explains the command\n", args[0])
			return ExitUsage
		}
		server, args = args[0], args[1:]
	}
	if len(args) == 0 || len(args) == 1 && slices.Contains([]string{"--json", "--help", "-h", "help"}, args[0]) {
		return mcpTools(ctx, c, server, len(args) == 1 && args[0] == "--json", env)
	}
	tool, rest := args[0], args[1:]
	t, code := mcpTool(ctx, c, server, tool, env)
	if code != ExitOK {
		return code
	}
	params, opts, err := parseToolArgs(t.InputSchema, rest, env)
	if errors.Is(err, errHelp) {
		printMCPToolHelp(env.Stdout, server, t)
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
	Name        string         `json:"name"`
	Description string         `json:"description"`
	ReadOnly    bool           `json:"readOnly"`
	Policy      string         `json:"policy"`
	InputSchema map[string]any `json:"inputSchema"`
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
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%d\t%d reads, %d writes a minute; %d calls a day\n", s.Slug, s.Title, s.Status, onOff(s.Scripting), s.Tools,
			s.Limits.Reads, s.Limits.Writes, s.Limits.Day)
	}
	w.Flush()
	fmt.Fprintln(env.Stdout, "\n`studio mcp <server>` lists a server's tools; `studio mcp --help` explains the rest.")
	return ExitOK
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
	fmt.Fprintf(env.Stdout, "%s (%s), %d tools. Scripting is %s.\n\n", srv.Slug, srv.Title, len(tools), how)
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
	fmt.Fprintf(env.Stderr, "studio mcp: %s has no tool %q; `studio mcp %s` lists them\n", srv.Slug, tool, srv.Slug)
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

// parseToolArgs turns a tool command's flags into the tool's arguments: --json '{...}' (or -
// for stdin) first, then a --flag per property, which wins; --<flag>-file reads a string from a
// file or stdin. --wait and --raw are the command's own.
func parseToolArgs(schema map[string]any, args []string, env CLIEnv) (map[string]any, mcpOpts, error) {
	var opts mcpOpts
	params := map[string]any{}
	props, _ := schema["properties"].(map[string]any)
	var base map[string]any
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "-") || a == "-" || a == "--" {
			return nil, opts, fmt.Errorf("a tool takes flags, not %q: --<argument> <value>, or --json '{...}'", a)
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
		switch name {
		case "h", "help":
			return nil, opts, errHelp
		case "wait":
			opts.wait = true
			continue
		case "raw":
			opts.raw = true
			continue
		case "json":
			v, err := next()
			if err != nil {
				return nil, opts, err
			}
			raw := []byte(v)
			if v == "-" {
				if raw, err = io.ReadAll(io.LimitReader(env.Stdin, agentproto.MaxCallLine)); err != nil {
					return nil, opts, err
				}
			}
			if err := json.Unmarshal(raw, &base); err != nil {
				return nil, opts, fmt.Errorf("--json takes the arguments as a JSON object: %v", err)
			}
			continue
		}
		key, ok := flagKey(props, name)
		fromFile := false
		if !ok {
			if k, isFile := strings.CutSuffix(name, "-file"); isFile {
				if key, ok = flagKey(props, k); ok {
					fromFile = true
				}
			}
		}
		if !ok {
			return nil, opts, fmt.Errorf("unknown flag --%s; --help lists the tool's", name)
		}
		s, _ := props[key].(map[string]any)
		if s["type"] == "boolean" && !fromFile {
			b := true
			if hasValue {
				var err error
				if b, err = strconv.ParseBool(value); err != nil {
					return nil, opts, fmt.Errorf("--%s is true or false", name)
				}
			}
			params[key] = b
			continue
		}
		v, err := next()
		if err != nil {
			return nil, opts, err
		}
		if fromFile {
			data, err := readArg(env, v)
			if err != nil {
				return nil, opts, err
			}
			params[key] = string(data)
			continue
		}
		if params[key], err = convert(key, s, v); err != nil {
			return nil, opts, err
		}
	}
	for k, v := range base {
		if _, set := params[k]; !set {
			params[k] = v
		}
	}
	required, _ := schema["required"].([]string)
	for _, r := range required {
		if _, ok := params[r]; !ok {
			return nil, opts, fmt.Errorf("give --%s", r)
		}
	}
	return params, opts, nil
}

// printMCPToolHelp shows a tool's flags, made from its schema.
func printMCPToolHelp(w io.Writer, server string, t mcpToolDef) {
	kind := "a write: it may change something"
	if t.ReadOnly {
		kind = "a read: the server marks it read-only"
	}
	fmt.Fprintf(w, "studio mcp %s %s [--flags]   (%s; policy %s)\n\n%s\n", server, t.Name, kind, t.Policy, strings.TrimSpace(t.Description))
	cmd := command{words: []string{"mcp", server, t.Name}, tool: Tool{Name: t.Name, Description: t.Description, InputSchema: t.InputSchema}, external: true}
	printArguments(w, cmd)
	fmt.Fprintln(w, "\n  --json '{...}'  the arguments as JSON, - reads it from stdin; a flag wins over it")
	fmt.Fprintln(w, "  --raw           print the whole result as JSON    --wait  wait for the user's decision, then call")
}

// callMCPTool makes the call and prints the tool's answer. A call that waits for the user
// exits 75, or with --wait waits for the answer and then makes it.
func callMCPTool(ctx context.Context, c Caller, server, tool string, params map[string]any, opts mcpOpts, env CLIEnv) int {
	args := map[string]any{"server": server, "tool": tool, "arguments": params}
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
					Status string          `json:"status"`
					Result json.RawMessage `json:"result"`
					Error  string          `json:"error"`
					Note   string          `json:"note"`
				}
				_ = json.Unmarshal(st.Result, &res)
				if len(res.Result) > 0 {
					return printToolResult(res.Result, opts, env)
				}
				msg := "the user denied the call"
				switch {
				case res.Error != "":
					msg = "the call failed: " + res.Error
				case res.Note != "":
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
		return printToolResult(ans.Result, opts, env)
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
