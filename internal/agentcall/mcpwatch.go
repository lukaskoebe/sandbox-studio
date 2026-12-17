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
		"condition holds; then Studio writes the answer into this chat. Needs the server's CLI usage on.",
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
when its answer changes. Its calls count toward the server's limits; it needs CLI usage allowed.

  studio mcp watch <server> <tool> [--tool-flags] [--every 2m] [--for 1h]
                   [--select JQ] [--until JQ] [--note TEXT] [--wait]
  studio mcp watches                     this computer's watches
  studio mcp watch stop <id>             stop one

  --every D       how often Studio calls the tool: 30s at the least, 2m by default
  --for D         how long it watches: 1h by default, 24h at the most. D is 90s, 2m, 1h30m
                  or whole seconds
  --select JQ     compare only what this jq expression picks of the answer (default: all of
                  it), so a timestamp that changes on every call doesn't fire it:
                  '.messages[0].id'. Several outputs compare as one array of them
  --until JQ      fire once this jq expression yields anything but false or null, instead of
                  on a change; it reads what --select picked: '.status == "done"'
  --note TEXT     what the watch is for; the news repeats it
  --wait          wait here for it to fire and print what it fired with
  --args '{...}'  the tool's arguments as JSON, - reads them from stdin; its flags win

These flags also go before the server (studio mcp watch --every 1m <server> <tool> ...);
after the tool, a tool's argument of the same name wins. -h and --help show the help.

jq reads the tool's structuredContent, else its text as JSON where it is JSON, else the text
as a string. Only read tools (the server marks them readOnlyHint) can be watched. A tool at
Review asks the user once for the whole watch, and its --for starts when they allow it.
Without --wait, Studio writes the news into the chat that started the watch, after its turn,
and starts the computer if it is off; a watch started from a terminal, not from a chat,
reports on the user's Home. At most 5 live watches per computer and 20 per environment, and
30 started per computer an hour.

A watch ends when it fires; when its --for runs out; when you or the user stop it; after 3
errors in a row; or when the user takes the server from this computer, turns the server or
its CLI usage off, or turns the tool off or to Review, or the tool changes, goes, or no longer
says it only reads.

Exit codes: 0 started (or with --wait, fired), 1 refused, stopped or failed, 2 a usage mistake
(a bad jq expression), 9 too many watches started in the last hour, 75 waiting for the user,
124 with --wait: it ran out of time.`

// watchOwnFlags are the watch's own flags, for a tool's help.
var watchOwnFlags = []ownFlag{
	{[]string{"every"}, "--every D", "how often Studio calls the tool: 30s at the least, 2m by default"},
	{[]string{"for"}, "--for D", "how long it watches: 1h by default, 24h at the most"},
	{[]string{"select"}, "--select JQ", "compare only what this jq expression picks of the answer"},
	{[]string{"until"}, "--until JQ", "fire once this jq expression yields anything but false or null"},
	{[]string{"note"}, "--note TEXT", "what the watch is for; the news repeats it"},
	{[]string{"wait"}, "--wait", "wait here for it to fire and print what it fired with"},
	{[]string{"args"}, "--args '{...}'", "the tool's arguments as JSON, - reads them from stdin; its flags win"},
}

// watchOpts are a watch command's own flags.
type watchOpts struct {
	every, dur          time.Duration
	sel, until, note    string
	wait                bool
	everySet, forSet    bool
	selectSet, untilSet bool
	tool                mcpOpts // --args
}

// set reads one of the watch's own flags, as mcpOpts.set does a call's.
func (o *watchOpts) set(name, value string, hasValue bool, next func() (string, error)) (bool, error) {
	if name == "wait" {
		var err error
		o.wait, err = boolFlag(name, value, hasValue)
		return true, err
	}
	if name == "args" {
		return o.tool.set(name, value, hasValue, next)
	}
	switch name {
	case "every", "for", "select", "until", "note":
	default:
		return false, nil
	}
	v, err := next()
	if err != nil {
		return true, err
	}
	switch name {
	case "every":
		o.every, err = watchDuration(name, v)
		o.everySet = true
	case "for":
		o.dur, err = watchDuration(name, v)
		o.forSet = true
	case "select":
		o.sel, o.selectSet = v, true
	case "until":
		o.until, o.untilSet = v, true
	case "note":
		o.note = v
	}
	return true, err
}

// splitWatchArgs takes the watch's own flags out of what follows the tool, leaving the tool's:
// a flag the tool has is the tool's, with its value, and so is a value that looks like a flag.
func splitWatchArgs(schema map[string]any, args []string, o *watchOpts) ([]string, error) {
	var rest []string
	props, _ := schema["properties"].(map[string]any)
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "-") || a == "-" || a == "--" {
			rest = append(rest, a)
			continue
		}
		name, value, hasValue := strings.Cut(strings.TrimLeft(a, "-"), "=")
		if key, fromFile, ok := toolFlag(props, name); ok || name == "h" || name == "help" {
			rest = append(rest, a)
			if ok && !hasValue && takesValue(props, key, fromFile) && i+1 < len(args) {
				i++
				rest = append(rest, args[i])
			}
			continue
		}
		next := func() (string, error) {
			if hasValue {
				return value, nil
			}
			if i+1 >= len(args) {
				return "", fmt.Errorf("--%s needs a value", name)
			}
			i++
			return args[i], nil
		}
		own, err := o.set(name, value, hasValue, next)
		if err != nil {
			return nil, err
		}
		if !own {
			rest = append(rest, a) // parseToolArgs says it is unknown
		}
	}
	return rest, nil
}

// watchDuration reads --every or --for: a Go duration (90s, 2m, 1h30m) or whole seconds,
// from 30 s to 24 h.
func watchDuration(flag, v string) (time.Duration, error) {
	d := time.Duration(0)
	if n, err := strconv.Atoi(v); err == nil {
		d = time.Duration(n) * time.Second
	} else if d, err = time.ParseDuration(v); err != nil {
		return 0, fmt.Errorf("--%s takes a duration such as 90s, 2m or 1h, or whole seconds", flag)
	}
	switch {
	case d%time.Second != 0:
		return 0, fmt.Errorf("--%s takes whole seconds, not %s", flag, v)
	case d < 30*time.Second:
		return 0, fmt.Errorf("--%s is 30s at the least, not %s", flag, v)
	case d > 24*time.Hour:
		return 0, fmt.Errorf("--%s is 24h at the most, not %s", flag, v)
	}
	return d, nil
}

// runWatchCmd is `studio mcp watch ...`.
func runWatchCmd(ctx context.Context, c Caller, args []string, env CLIEnv) int {
	if len(args) == 0 || args[0] == "help" {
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
	var o watchOpts
	server := ""
	// The watch's own flags before the server, where no tool's argument takes them.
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
			fmt.Fprintln(env.Stdout, watchHelp)
			return ExitOK
		case "server":
			if server, err = next(); err == nil && server == "" {
				err = errors.New("--server needs a server's name")
			}
		default:
			var ok bool
			if ok, err = o.set(name, value, hasValue, next); !ok && err == nil {
				err = fmt.Errorf("unknown flag --%s; `studio mcp watch --help` explains the command", name)
			}
		}
		if err != nil {
			fmt.Fprintf(env.Stderr, "studio mcp watch: %v\n", err)
			return ExitUsage
		}
	}
	if server == "" && len(args) > 0 {
		server, args = args[0], args[1:]
	}
	if server == "" || strings.HasPrefix(server, "-") || len(args) < 1 || strings.HasPrefix(args[0], "-") {
		fmt.Fprintln(env.Stderr, "studio mcp watch: give a server and a read tool: studio mcp watch <server> <tool> [--flags]; --help explains it")
		return ExitUsage
	}
	tool := args[0]
	t, code := mcpTool(ctx, c, server, tool, env)
	if code != ExitOK {
		return code
	}
	rest, err := splitWatchArgs(t.InputSchema, args[1:], &o)
	if err == nil {
		var params map[string]any
		params, err = parseToolArgs(t.InputSchema, rest, env, []string{"args"}, &o.tool)
		if errors.Is(err, errHelp) {
			printMCPToolHelp(env.Stdout, "mcp watch "+server+" "+t.Name, t, watchOwnFlags, "studio mcp watch --every 1m "+server+" "+t.Name)
			fmt.Fprintln(env.Stdout, "\n`studio mcp watch --help` explains watches.")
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
		case "limited":
			fmt.Fprintf(env.Stderr, "studio mcp watch: %s\n", ans.Message)
			return ExitLimited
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
				continue // CLI usage is on now: ask for the watch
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
	now := time.Now()
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tSERVER\tTOOL\tSTATE\tEVERY\tENDS\tCALLS\tNOTE")
	for _, v := range list {
		ends := ClockAt(v.EndsAt, now)
		switch {
		case v.State == "pending":
			ends = "once allowed"
		case !v.live() && !v.EndedAt.IsZero():
			ends = "ended " + ClockAt(v.EndedAt, now)
		}
		note := v.Note
		if !v.live() && v.Reason != "" {
			note = v.Reason
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%d\t%s\n", v.ID, v.Server, v.Tool, v.State,
			Spell(time.Duration(v.EverySeconds)*time.Second), ends, v.Calls, firstLine(note))
	}
	tw.Flush()
}

// ClockAt is a time as a table or a message shows it: its clock time today, with its date on
// another day.
func ClockAt(t, now time.Time) string {
	t, now = t.Local(), now.Local()
	if t.Year() == now.Year() && t.YearDay() == now.YearDay() {
		return t.Format("15:04")
	}
	if t.Year() == now.Year() {
		return t.Format("Jan 2 15:04")
	}
	return t.Format("Jan 2 2006 15:04")
}

// Spell is a duration as people write it: 30 s, 2 min, 1 h 30 min.
func Spell(d time.Duration) string {
	d = d.Round(time.Second)
	switch {
	case d >= time.Hour && d%time.Hour == 0:
		return fmt.Sprintf("%d h", d/time.Hour)
	case d >= time.Hour:
		return fmt.Sprintf("%d h %d min", d/time.Hour, (d%time.Hour)/time.Minute)
	case d >= time.Minute && d%time.Minute == 0:
		return fmt.Sprintf("%d min", d/time.Minute)
	case d >= time.Minute:
		return fmt.Sprintf("%d min %d s", d/time.Minute, (d%time.Minute)/time.Second)
	}
	return fmt.Sprintf("%d s", d/time.Second)
}
