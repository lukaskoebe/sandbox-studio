package agentcall

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// `studio mcp watch` (docs/agent-cli.md#watches): Studio calls a read tool on the host every so
// often until its answer changes, or a jq condition holds, and then wakes the agent: the
// --wait command that waits for it prints the answer, or Studio writes into the chat that
// started it.

// MCPWatchCall starts a watch.
var MCPWatchCall = Tool{agentproto.MethodMCPWatch,
	"Have Studio call a read tool of an MCP server every so often, on the host, until its answer changes from the first one, or until a jq " +
		"condition holds; then Studio writes the answer into this chat. Needs the server's Scripting on.",
	obj([]string{"server", "tool"}, map[string]any{
		"server":       str("The server's name", "maxLength", 32),
		"tool":         str("A read tool's name", "maxLength", 200),
		"arguments":    map[string]any{"type": "object", "description": "The tool's arguments"},
		"everySeconds": map[string]any{"type": "integer", "minimum": 30, "maximum": 86400, "description": "How often to call it; default 120"},
		"forSeconds":   map[string]any{"type": "integer", "minimum": 30, "maximum": 86400, "description": "How long to watch; default 3600"},
		"select":       str("A jq expression: what of the answer to compare with the first answer's (default: all of it)", "maxLength", 1024),
		"until":        str("A jq expression: fire once it yields anything but false or null, instead of on a change", "maxLength", 1024),
		"note":         str("What the watch is for, in the news it sends", "maxLength", 1000),
	})}

// MCPWatchStatusCall says how a watch stands; with wait, it waits for it to end for up to a
// minute and a half.
var MCPWatchStatusCall = Tool{agentproto.MethodMCPWatchStatus,
	"How one of this computer's watches stands: live, fired with its answer, expired, stopped or failed. With wait, waits up to 90 s for it to end.",
	obj([]string{"watch"}, map[string]any{
		"watch": str("The watch's ID", "maxLength", 64),
		"wait":  map[string]any{"type": "boolean", "description": "Wait for it to end, up to 90 s"},
	})}

// MCPWatchesCall lists the computer's watches.
var MCPWatchesCall = Tool{agentproto.MethodMCPWatches,
	"List this computer's MCP watches, live ones first, with the ones that ended in the last week.", obj(nil, map[string]any{})}

// MCPWatchStopCall stops a watch.
var MCPWatchStopCall = Tool{agentproto.MethodMCPWatchStop,
	"Stop one of this computer's MCP watches.",
	obj([]string{"watch"}, map[string]any{"watch": str("The watch's ID", "maxLength", 64)})}

// ExitExpired is a watch that `--wait` waited for and that ran out of time without firing.
const ExitExpired = 124

const watchHelp = `studio mcp watch: have Studio call a read tool every so often, on the host, and wake you
when its answer changes. Its calls count toward the server's limits; it needs Scripting.

  studio mcp watch <server> <tool> [--tool-flags] [--every 2m] [--for 1h]
                   [--select JQ] [--until JQ] [--note TEXT] [--wait]
  studio mcp watches                     this computer's watches
  studio mcp watch stop <id>             stop one

  --every D     how often Studio calls the tool: 30s at the least, 2m by default
  --for D       how long it watches: 1h by default, 24h at the most
  --select JQ   compare only what this jq expression picks of the answer (default: all of it),
                so a timestamp that changes on every call doesn't fire it: '.messages[0].id'
  --until JQ    fire once this jq expression yields anything but false or null, instead of on a
                change; it reads what --select picked: '.status == "done"', 'test("deployed")'
  --note TEXT   what the watch is for; the news repeats it
  --wait        wait here for it to fire and print what it fired with

jq reads the tool's structuredContent, else its text as JSON where it is JSON, else the text
as a string. Only read tools (the server marks them readOnlyHint) can be watched; a tool at
Review asks the user once for the whole watch. Without --wait, Studio writes the news into
the chat that started the watch, after its turn, and starts the computer if it is off.
At most 5 live watches per computer. A tool argument named like these flags goes in --json.

Exit codes: 0 started (or with --wait, fired), 1 refused, stopped or failed, 2 a usage mistake
(a bad jq expression), 75 waiting for the user, 124 with --wait: it ran out of time.`

// watchFlags are the watch's own flags; any other flag is the tool's.
var watchFlags = map[string]bool{"every": true, "for": true, "select": true, "until": true, "note": true, "wait": false}

// watchOpts are a watch command's own flags.
type watchOpts struct {
	every, dur          time.Duration
	sel, until, note    string
	wait                bool
	everySet, forSet    bool
	selectSet, untilSet bool
}

// splitWatchArgs takes the watch's own flags out of a watch command's arguments, leaving the
// tool's: a tool flag's value is skipped by the tool's schema, so a value that looks like a
// watch flag stays the tool's.
func splitWatchArgs(schema map[string]any, args []string) ([]string, watchOpts, error) {
	var o watchOpts
	var rest []string
	props, _ := schema["properties"].(map[string]any)
	for i := 0; i < len(args); i++ {
		a := args[i]
		name, value, hasValue := strings.Cut(strings.TrimLeft(a, "-"), "=")
		if !strings.HasPrefix(a, "-") || a == "-" {
			rest = append(rest, a)
			continue
		}
		takes, own := watchFlags[name]
		if !own {
			rest = append(rest, a)
			// The tool's flag: its value, if it takes one, is the tool's too.
			if hasValue || name == "raw" || name == "h" || name == "help" {
				continue
			}
			if key, ok := flagKey(props, name); ok {
				if s, _ := props[key].(map[string]any); s["type"] == "boolean" {
					continue
				}
			}
			if i+1 < len(args) {
				i++
				rest = append(rest, args[i])
			}
			continue
		}
		if !takes {
			o.wait = true
			continue
		}
		if !hasValue {
			if i+1 >= len(args) {
				return nil, o, fmt.Errorf("--%s needs a value", name)
			}
			i++
			value = args[i]
		}
		var err error
		switch name {
		case "every":
			o.every, err = watchDuration(name, value)
			o.everySet = true
		case "for":
			o.dur, err = watchDuration(name, value)
			o.forSet = true
		case "select":
			o.sel, o.selectSet = value, true
		case "until":
			o.until, o.untilSet = value, true
		case "note":
			o.note = value
		}
		if err != nil {
			return nil, o, err
		}
	}
	return rest, o, nil
}

// watchDuration reads --every or --for: a Go duration (90s, 2m, 1h30m) or seconds.
func watchDuration(flag, v string) (time.Duration, error) {
	if n, err := strconv.Atoi(v); err == nil {
		return time.Duration(n) * time.Second, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("--%s takes a duration such as 90s, 2m or 1h", flag)
	}
	return d, nil
}

// runWatchCmd is `studio mcp watch ...`.
func runWatchCmd(ctx context.Context, c Caller, args []string, env CLIEnv) int {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" || args[0] == "help" {
		fmt.Fprintln(env.Stdout, watchHelp)
		return ExitOK
	}
	if args[0] == "stop" {
		if len(args) != 2 || strings.HasPrefix(args[1], "-") {
			fmt.Fprintln(env.Stderr, "studio mcp watch stop: give the watch's ID; `studio mcp watches` lists them")
			return ExitUsage
		}
		if _, err := call(ctx, c, agentproto.MethodMCPWatchStop, map[string]any{"watch": args[1]}); err != nil {
			fmt.Fprintf(env.Stderr, "studio mcp watch stop: %v\n", err)
			return ExitFailed
		}
		fmt.Fprintf(env.Stdout, "Stopped watch %s.\n", args[1])
		return ExitOK
	}
	server := args[0]
	if server == "--server" || strings.HasPrefix(server, "--server=") {
		if v, ok := strings.CutPrefix(server, "--server="); ok {
			server, args = v, args[1:]
		} else if len(args) > 1 {
			server, args = args[1], args[2:]
		} else {
			server = ""
		}
		args = append([]string{server}, args...)
	}
	if server == "" || strings.HasPrefix(server, "-") || len(args) < 2 || strings.HasPrefix(args[1], "-") {
		fmt.Fprintln(env.Stderr, "studio mcp watch: give a server and a read tool: studio mcp watch <server> <tool> [--flags]; --help explains it")
		return ExitUsage
	}
	tool := args[1]
	t, code := mcpTool(ctx, c, server, tool, env)
	if code != ExitOK {
		return code
	}
	rest, o, err := splitWatchArgs(t.InputSchema, args[2:])
	if err == nil {
		var params map[string]any
		params, _, err = parseToolArgs(t.InputSchema, rest, env)
		if errors.Is(err, errHelp) {
			fmt.Fprintln(env.Stdout, watchHelp)
			fmt.Fprintln(env.Stdout)
			printMCPToolHelp(env.Stdout, server, t)
			return ExitOK
		}
		if err == nil {
			return startWatch(ctx, c, server, tool, params, o, env)
		}
	}
	fmt.Fprintf(env.Stderr, "studio mcp watch %s %s: %v\n", server, tool, err)
	return ExitUsage
}

// watchView is a watch as Studio answers it.
type watchView struct {
	ID           string    `json:"id"`
	Server       string    `json:"server"`
	Tool         string    `json:"tool"`
	State        string    `json:"state"`
	EverySeconds int       `json:"everySeconds"`
	EndsAt       time.Time `json:"endsAt"`
	EndedAt      time.Time `json:"endedAt"`
	Calls        int       `json:"calls"`
	Errors       int       `json:"errors"`
	LastError    string    `json:"lastError"`
	Note         string    `json:"note"`
	Result       string    `json:"result"`
	Reason       string    `json:"reason"`
	Delivered    string    `json:"delivered"`
	Select       string    `json:"select"`
	Until        string    `json:"until"`
}

func (w watchView) live() bool { return w.State == "pending" || w.State == "active" }

// startWatch asks Studio for the watch, through the Scripting card if need be, and with --wait
// waits for it to end.
func startWatch(ctx context.Context, c Caller, server, tool string, params map[string]any, o watchOpts, env CLIEnv) int {
	args := map[string]any{"server": server, "tool": tool, "arguments": params, "note": o.note}
	if o.everySet {
		args["everySeconds"] = int(o.every / time.Second)
	}
	if o.forSet {
		args["forSeconds"] = int(o.dur / time.Second)
	}
	if o.selectSet {
		args["select"] = o.sel
	}
	if o.untilSet {
		args["until"] = o.until
	}
	for round := 0; ; round++ {
		raw, err := call(ctx, c, agentproto.MethodMCPWatch, args)
		if err != nil {
			fmt.Fprintf(env.Stderr, "studio mcp watch: %v\n", err)
			return ExitFailed
		}
		var ans struct {
			Status   string     `json:"status"`
			Watch    *watchView `json:"watch"`
			Approval string     `json:"approval"`
			Message  string     `json:"message"`
		}
		if err := json.Unmarshal(raw, &ans); err != nil {
			fmt.Fprintf(env.Stderr, "studio mcp watch: %v\n", err)
			return ExitFailed
		}
		switch ans.Status {
		case "invalid":
			fmt.Fprintf(env.Stderr, "studio mcp watch: %s\n", ans.Message)
			return ExitUsage
		case "awaiting approval":
			fmt.Fprintf(env.Stderr, "studio mcp watch: %s\n", ans.Message)
			if !o.wait || round >= 3 {
				fmt.Fprintf(env.Stderr, "studio mcp watch: waiting for the user; `studio wait %s` waits for the answer\n", ans.Approval)
				return ExitWaiting
			}
			st, code := waitApproval(ctx, c, ans.Approval, env)
			if code != ExitOK {
				return code
			}
			if st.Status != "approved" {
				var res struct {
					Message string `json:"message"`
				}
				_ = json.Unmarshal(st.Result, &res)
				if res.Message == "" {
					res.Message = "the user said no"
				}
				fmt.Fprintf(env.Stderr, "studio mcp watch: %s\n", res.Message)
				return ExitFailed
			}
			if ans.Watch == nil {
				continue // Scripting is on now: ask for the watch
			}
			return waitWatch(ctx, c, ans.Watch.ID, env)
		}
		if ans.Watch == nil {
			fmt.Fprintf(env.Stderr, "studio mcp watch: Studio answered %q\n", ans.Status)
			return ExitFailed
		}
		if !o.wait {
			fmt.Fprintln(env.Stdout, ans.Message)
			return ExitOK
		}
		fmt.Fprintln(env.Stderr, ans.Message)
		return waitWatch(ctx, c, ans.Watch.ID, env)
	}
}

// waitWatch waits for a watch to end and says how it did.
func waitWatch(ctx context.Context, c Caller, id string, env CLIEnv) int {
	for {
		raw, err := call(ctx, c, agentproto.MethodMCPWatchStatus, map[string]any{"watch": id, "wait": true})
		if err != nil {
			if ctx.Err() != nil {
				return ExitFailed
			}
			fmt.Fprintf(env.Stderr, "studio mcp watch: %v\n", err)
			return ExitFailed
		}
		var w watchView
		if err := json.Unmarshal(raw, &w); err != nil {
			fmt.Fprintf(env.Stderr, "studio mcp watch: %v\n", err)
			return ExitFailed
		}
		if w.live() {
			continue
		}
		return watchEnded(w, env)
	}
}

// watchEnded prints how a watch ended and exits accordingly.
func watchEnded(w watchView, env CLIEnv) int {
	switch w.State {
	case "fired":
		fmt.Fprintln(env.Stdout, w.Result)
		if w.Delivered != "" && w.Delivered != "wait" {
			fmt.Fprintf(env.Stderr, "studio mcp watch: watch %s fired; Studio sent its news to the %s too\n", w.ID, w.Delivered)
		}
		return ExitOK
	case "expired":
		fmt.Fprintf(env.Stderr, "studio mcp watch: watch %s ended without firing: %s (%d calls)\n", w.ID, w.Reason, w.Calls)
		return ExitExpired
	}
	fmt.Fprintf(env.Stderr, "studio mcp watch: watch %s %s: %s\n", w.ID, w.State, w.Reason)
	return ExitFailed
}

// mcpWatches is `studio mcp watches`.
func mcpWatches(ctx context.Context, c Caller, args []string, env CLIEnv) int {
	asJSON := false
	for _, a := range args {
		switch a {
		case "--json":
			asJSON = true
		case "--help", "-h", "help":
			fmt.Fprintln(env.Stdout, watchHelp)
			return ExitOK
		default:
			fmt.Fprintf(env.Stderr, "studio mcp watches: unknown argument %q\n", a)
			return ExitUsage
		}
	}
	raw, err := call(ctx, c, agentproto.MethodMCPWatches, map[string]any{})
	if err != nil {
		fmt.Fprintf(env.Stderr, "studio mcp watches: %v\n", err)
		return ExitFailed
	}
	if asJSON {
		fmt.Fprintln(env.Stdout, string(raw))
		return ExitOK
	}
	var out struct {
		Watches []watchView `json:"watches"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		fmt.Fprintf(env.Stderr, "studio mcp watches: %v\n", err)
		return ExitFailed
	}
	if len(out.Watches) == 0 {
		fmt.Fprintln(env.Stdout, "This computer has no watches. `studio mcp watch --help` explains them.")
		return ExitOK
	}
	printWatches(env.Stdout, out.Watches)
	return ExitOK
}

func printWatches(w io.Writer, list []watchView) {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tSERVER\tTOOL\tSTATE\tEVERY\tUNTIL\tCALLS\tNOTE")
	for _, v := range list {
		until := v.EndsAt.Local().Format("15:04")
		if !v.live() && !v.EndedAt.IsZero() {
			until = "ended " + v.EndedAt.Local().Format("15:04")
		}
		note := v.Note
		if !v.live() && v.Reason != "" {
			note = v.Reason
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%d\t%s\n", v.ID, v.Server, v.Tool, v.State,
			time.Duration(v.EverySeconds)*time.Second, until, v.Calls, firstLine(note))
	}
	tw.Flush()
}
