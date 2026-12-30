package agentcall

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// `studio job` (docs/agent-cli.md#jobs): long-running programs, such as a dev server or a
// watcher, that Studio's guest agent runs apart from the agent's own process. The chat and the
// computer's page list them; one that exits tells the chat that started it.

// The job tools, which only `studio job` and `studio call` make.
var (
	JobStartCall = Tool{agentproto.MethodJobStart,
		"Start a long-running program, such as a dev server, as a job Studio's guest agent runs apart from this agent, with its output kept.",
		obj([]string{"command"}, map[string]any{
			"command": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "minItems": 1,
				"description": "One shell command line, or a program and its arguments"},
			"name":      str("The job's name: letters, digits, dot, dash and underscore; default the program's name", "maxLength", agentproto.MaxJobName),
			"dir":       str("The absolute directory it starts in; default the home directory", "maxLength", 4096),
			"port":      map[string]any{"type": "integer", "minimum": 1, "maximum": 65535, "description": "The port it serves on"},
			"quiet":     map[string]any{"type": "boolean", "description": "Don't tell the chat when it exits"},
			"afterTurn": map[string]any{"type": "boolean", "description": "Tell the chat after the turn that runs when it exits, instead of in it"},
			"restart": map[string]any{"type": "string", "enum": []string{"never", "on-failure", "always"},
				"description": "Start it again when it fails, or after any exit, and with the computer, until it is stopped; default never"},
			"retries": map[string]any{"type": "integer", "minimum": 0, "maximum": 20, "description": "How often in a row it starts again after it exits; default 5"},
		})}
	JobListCall = Tool{agentproto.MethodJobList,
		"List this computer's jobs: running ones, and the ones that ended in the last day.", obj(nil, map[string]any{})}
	JobLogsCall = Tool{agentproto.MethodJobLogs,
		"A job's output, from a byte offset, or its tail.",
		obj([]string{"name"}, map[string]any{
			"name": str("The job's name or ID", "maxLength", 64),
			"from": map[string]any{"type": "integer", "description": "The byte offset to read from; negative reads the tail"},
			"max":  map[string]any{"type": "integer", "minimum": 1, "maximum": agentproto.MaxJobLog},
		})}
	JobStopCall = Tool{agentproto.MethodJobStop,
		"Stop a job: SIGTERM to its process group, SIGKILL 5 s later.",
		obj([]string{"name"}, map[string]any{"name": str("The job's name or ID", "maxLength", 64), "force": map[string]any{"type": "boolean", "description": "Also when another chat started it"}})}
	JobRestartCall = Tool{agentproto.MethodJobRestart,
		"Stop a job if it runs and start it again with the same command.",
		obj([]string{"name"}, map[string]any{"name": str("The job's name or ID", "maxLength", 64), "force": map[string]any{"type": "boolean", "description": "Also when another chat started it"}})}
)

func jobTools() []Tool {
	return []Tool{JobStartCall, JobListCall, JobLogsCall, JobStopCall, JobRestartCall}
}

// jobHelpLines are `studio job`'s commands, for the help.
var jobHelpLines = [][2]string{
	{"job start [--name N] [--port P] [--after-turn] [--restart on-failure] -- <command...>", "Run a dev server, a build or a watcher as a job, apart from you, with its output kept. You hear of its exit at once, also mid-turn; --after-turn: once your turn ends. --restart on-failure or always: it starts again when it ends, and with the computer."},
	{"job list", "This computer's jobs, your other chats' too: running ones and the ones that ended today."},
	{"job logs <name> [-f]", "A job's output; -f follows it."},
	{"job stop <name> / job restart <name>", "Stop a job, or start it again with the same command; --force for one another chat of yours started."},
}

const jobHelp = `studio job: long-running programs, such as a dev server, a watcher or a build in watch mode,
which Studio's guest agent runs apart from you. They keep running when your turn ends and when
your harness stops, the chat and the computer's page list them, and the user can stop them.

  studio job start [--name N] [--port P] [--quiet | --after-turn]
                   [--restart never|on-failure|always [--retries N]] -- <command...>
  studio job list [--json]               this computer's jobs, and which chat started each
  studio job logs <name> [-f] [--all]    its output: the last 200 lines, -f follows, --all all Studio keeps
  studio job stop <name> [--force]       SIGTERM to its process group, SIGKILL 5 s later
  studio job restart <name> [--force]    stop it if it runs, and start it again the same way

  --name N    its name: letters, digits, dot, dash and underscore (default: the program's name,
              with -2, -3 for a second and third). A running job's name is its own
  --port P    the port it serves on: start waits up to 60 s for it to answer, and Studio shows it
  --quiet     don't tell the chat when it exits
  --after-turn  tell the chat once the turn that runs ends, instead of in it
  --restart P  start it again when it ends: on-failure after an exit code other than 0 or a signal,
              always after any exit, both also each time the computer starts (default: never)
  --retries N  how often in a row it starts again after it exits, 0 to 20 (default 5), 1 s after
              the first exit, then 2, 4 … at most 60 s; a run of a minute starts the count over
  --dir D     where it starts (default: here)
  --force     stop or restart a job that another chat of yours started, which is refused otherwise

One word after -- is a shell command line (studio job start -- 'npm run dev > dev.log'), more are
a program and its arguments (studio job start -- npm run dev). It runs as you, through a login
shell, in a process group of its own, with stdin from /dev/null. Its output goes to
/var/log/studio/jobs/<name>.log as well, which starts over at 8 MB.

When a job exits by itself, Studio writes into the chat that started it, into the turn that runs
where you take messages mid-turn, with the exit code and its last lines; --quiet jobs don't. Stopping it tells
nobody. Jobs that ended with the computer are told once it runs again. A job ends with its process group: what it started goes with it. A job
with --restart tells you only once its last retry ended, or when it won't start. Stopping it ends
its restarts; studio job restart starts it again with a new count. Nothing starts the computer
for it. At most 16 run at once.

Exit codes: 0 done, 1 refused or failed (start: the job exited at once, or its port never
answered), 2 a usage mistake.`

// jobView is a job as job_list and job_start return it.
type jobView = agentproto.JobInfo

// runJob is `studio job ...`.
func runJob(ctx context.Context, c Caller, args []string, env CLIEnv) int {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" || args[0] == "help" {
		w := env.Stdout
		if len(args) == 0 {
			w = env.Stderr
		}
		fmt.Fprintln(w, jobHelp)
		if len(args) == 0 {
			return ExitUsage
		}
		return ExitOK
	}
	verb, rest := args[0], args[1:]
	for _, a := range rest {
		if a == "--" {
			break
		}
		if a == "--help" || a == "-h" {
			fmt.Fprintln(env.Stdout, jobHelp)
			return ExitOK
		}
	}
	switch verb {
	case "start":
		return jobStart(ctx, c, rest, env)
	case "list", "ls":
		return jobList(ctx, c, rest, env)
	case "logs", "log":
		return jobLogs(ctx, c, rest, env)
	case "stop", "restart":
		names := slices.DeleteFunc(slices.Clone(rest), func(a string) bool { return a == "--force" })
		force := len(names) < len(rest)
		if len(names) != 1 || strings.HasPrefix(names[0], "-") {
			fmt.Fprintf(env.Stderr, "usage: studio job %s <name> [--force]\n", verb)
			return ExitUsage
		}
		tool := agentproto.MethodJobStop
		if verb == "restart" {
			tool = agentproto.MethodJobRestart
		}
		in := map[string]any{"name": names[0]}
		if force {
			in["force"] = true
		}
		raw, err := call(ctx, c, tool, in)
		if err != nil {
			fmt.Fprintf(env.Stderr, "studio job %s: %v\n", verb, err)
			return ExitFailed
		}
		var j jobView
		if err := json.Unmarshal(raw, &j); err != nil {
			fmt.Fprintf(env.Stderr, "studio job %s: %v\n", verb, err)
			return ExitFailed
		}
		if verb == "restart" {
			return jobStarted(ctx, c, j, env)
		}
		fmt.Fprintf(env.Stdout, "%s %s.\n", j.Name, jobEnd(j))
		return ExitOK
	}
	fmt.Fprintf(env.Stderr, "studio job: unknown command %q; studio job --help lists them\n", verb)
	return ExitUsage
}

// jobStart is `studio job start`.
func jobStart(ctx context.Context, c Caller, args []string, env CLIEnv) int {
	params := map[string]any{}
	var command []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			command = args[i+1:]
			break
		}
		if !strings.HasPrefix(a, "-") {
			// The command starts at the first word that is no flag; -- is only needed for a
			// command whose first word starts with a dash.
			command = args[i:]
			break
		}
		name, value, hasValue := strings.Cut(strings.TrimLeft(a, "-"), "=")
		switch name {
		case "quiet":
			params["quiet"] = true
			continue
		case "after-turn":
			params["afterTurn"] = true
			continue
		case "steer": // the default; accepted since v0.47's agents learned it
			continue
		case "keep": // what --restart on-failure was called before
			params["restart"] = "on-failure"
			continue
		case "name", "port", "dir", "restart", "retries":
		default:
			fmt.Fprintf(env.Stderr, "studio job start: unknown flag %s; studio job --help lists them\n", a)
			return ExitUsage
		}
		if !hasValue {
			if i+1 >= len(args) {
				fmt.Fprintf(env.Stderr, "studio job start: --%s needs a value\n", name)
				return ExitUsage
			}
			i++
			value = args[i]
		}
		switch name {
		case "port":
			p, err := strconv.Atoi(value)
			if err != nil || p < 1 || p > 65535 {
				fmt.Fprintf(env.Stderr, "studio job start: --port takes a port, not %q\n", value)
				return ExitUsage
			}
			params["port"] = p
		case "retries":
			n, err := strconv.Atoi(value)
			if err != nil || n < 0 || n > 20 {
				fmt.Fprintf(env.Stderr, "studio job start: --retries takes 0 to 20, not %q\n", value)
				return ExitUsage
			}
			params["retries"] = n
		case "restart":
			if value != "never" && value != "on-failure" && value != "always" {
				fmt.Fprintf(env.Stderr, "studio job start: --restart takes never, on-failure or always, not %q\n", value)
				return ExitUsage
			}
			params["restart"] = value
		case "dir":
			params["dir"] = fromHere(env, value)
		default:
			params[name] = value
		}
	}
	if len(command) == 0 {
		fmt.Fprintln(env.Stderr, "usage: studio job start [--name N] [--port P] [--quiet] [--restart on-failure] -- <command...>")
		return ExitUsage
	}
	params["command"] = command
	if _, ok := params["dir"]; !ok && env.Getwd != nil {
		if wd, err := env.Getwd(); err == nil {
			params["dir"] = wd
		}
	}
	raw, err := call(ctx, c, agentproto.MethodJobStart, params)
	if err != nil {
		fmt.Fprintf(env.Stderr, "studio job start: %v\n", err)
		return ExitFailed
	}
	var j jobView
	if err := json.Unmarshal(raw, &j); err != nil {
		fmt.Fprintf(env.Stderr, "studio job start: %v\n", err)
		return ExitFailed
	}
	if port, ok := params["port"].(int); ok {
		// The preview's name until the agent gives one; without it the port alone does.
		_ = changePortNames(env.Home, func(n *agentproto.PortNames) { n.Jobs[port] = j.Name })
	}
	return jobStarted(ctx, c, j, env)
}

// jobPortWait is how long a start waits for the job's port to answer.
var jobPortWait = 60 * time.Second

// jobStarted reports a job that was just started: running, with its port answering if it has
// one, or ended at once with its last lines.
func jobStarted(ctx context.Context, c Caller, j jobView, env CLIEnv) int {
	if j.State != "running" {
		fmt.Fprintf(env.Stderr, "studio job: %s %s at once.\n", j.Name, jobEnd(j))
		printJobTail(ctx, c, j.Name, env.Stderr)
		return ExitFailed
	}
	fmt.Fprintf(env.Stdout, "%s runs: %s\n", j.Name, agentproto.JobCommandLine(j.Command))
	if env.Chat == "" {
		fmt.Fprintln(env.Stdout, "No chat started it, so nothing tells you when it ends: studio job list shows it.")
	}
	if j.Port == 0 {
		fmt.Fprintf(env.Stdout, "Output: studio job logs %s, or %s\n", j.Name, j.Log)
		return ExitOK
	}
	deadline := time.Now().Add(jobPortWait)
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(j.Port))
	for i := 0; ; i++ {
		if conn, err := net.DialTimeout("tcp", addr, time.Second); err == nil {
			conn.Close()
			fmt.Fprintf(env.Stdout, "It answers on port %d. Output: studio job logs %s\n", j.Port, j.Name)
			return ExitOK
		}
		if time.Now().After(deadline) {
			fmt.Fprintf(env.Stderr, "studio job: %s runs, but nothing answers on port %d after %s. Its last lines:\n", j.Name, j.Port, Spell(jobPortWait))
			printJobTail(ctx, c, j.Name, env.Stderr)
			return ExitFailed
		}
		if i%4 == 3 {
			// Every second or so: did it exit meanwhile?
			if now, ok := findJob(ctx, c, j.ID); ok && now.State != "running" {
				fmt.Fprintf(env.Stderr, "studio job: %s %s before it answered on port %d. Its last lines:\n", j.Name, jobEnd(now), j.Port)
				printJobTail(ctx, c, j.ID, env.Stderr)
				return ExitFailed
			}
		}
		if !sleep(ctx, 250*time.Millisecond) {
			return ExitFailed
		}
	}
}

func findJob(ctx context.Context, c Caller, id string) (jobView, bool) {
	raw, err := call(ctx, c, agentproto.MethodJobList, map[string]any{})
	if err != nil {
		return jobView{}, false
	}
	var out struct {
		Jobs []jobView `json:"jobs"`
	}
	if json.Unmarshal(raw, &out) != nil {
		return jobView{}, false
	}
	for _, j := range out.Jobs {
		if j.ID == id {
			return j, true
		}
	}
	return jobView{}, false
}

// printJobTail prints a job's last lines.
func printJobTail(ctx context.Context, c Caller, name string, w io.Writer) {
	raw, err := call(ctx, c, agentproto.MethodJobLogs, map[string]any{"name": name, "from": -1, "max": 4096})
	if err != nil {
		return
	}
	var l agentproto.JobLogs
	if json.Unmarshal(raw, &l) != nil {
		return
	}
	text := lastLines(l.Output, 20)
	if text == "" {
		fmt.Fprintln(w, "  (no output)")
		return
	}
	for line := range strings.SplitSeq(text, "\n") {
		fmt.Fprintln(w, "  "+line)
	}
}

// lastLines is the last n lines of s, without its final newline.
func lastLines(s string, n int) string {
	s = strings.TrimRight(s, "\n")
	lines := strings.Split(s, "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// jobEnd says how a job stands, for a sentence: "runs", "exited with code 1; it starts again".
func jobEnd(j jobView) string {
	switch j.Waits {
	case "computer":
		return jobEnded(j) + "; it starts again with the computer"
	case "retry":
		return fmt.Sprintf("%s; it starts again at %s, %d of %d", jobEnded(j), time.Unix(j.RetryAt, 0).Format(time.TimeOnly), j.Attempt+1, j.Retries)
	}
	return jobEnded(j)
}

func jobEnded(j jobView) string {
	switch j.State {
	case "running":
		return "runs"
	case "exited":
		if j.Code != nil && *j.Code >= 0 {
			return fmt.Sprintf("exited with code %d", *j.Code)
		}
		return "was ended by a signal"
	case "stopped":
		if j.StoppedBy == "user" {
			return "was stopped by the user"
		}
		if j.StoppedBy == "idle" {
			return "was stopped, as nobody used its app"
		}
		return "was stopped"
	}
	end := "ended: the computer's agent no longer knew it"
	switch j.EndReason {
	case "computer":
		end = "ended as the computer stopped"
	case "unexpected":
		end = "ended because the computer stopped unexpectedly"
	case "memory":
		end = "ended because the machine Studio runs on ran out of memory and ended this computer"
	}
	return end
}

// jobList is `studio job list`.
func jobList(ctx context.Context, c Caller, args []string, env CLIEnv) int {
	asJSON := false
	for _, a := range args {
		if a != "--json" {
			fmt.Fprintf(env.Stderr, "studio job list: unknown argument %q\n", a)
			return ExitUsage
		}
		asJSON = true
	}
	raw, err := call(ctx, c, agentproto.MethodJobList, map[string]any{})
	if err != nil {
		fmt.Fprintf(env.Stderr, "studio job list: %v\n", err)
		return ExitFailed
	}
	if asJSON {
		fmt.Fprintln(env.Stdout, string(raw))
		return ExitOK
	}
	var out struct {
		Jobs []jobView `json:"jobs"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		fmt.Fprintf(env.Stderr, "studio job list: %v\n", err)
		return ExitFailed
	}
	if len(out.Jobs) == 0 {
		fmt.Fprintln(env.Stdout, "This computer runs no jobs. `studio job --help` explains them.")
		return ExitOK
	}
	now := time.Now()
	tw := tabwriter.NewWriter(env.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tSTATE\tSINCE\tPORT\tSTARTED BY\tCOMMAND")
	for _, j := range out.Jobs {
		since := ClockAt(time.Unix(j.Started, 0), now)
		state := "running"
		if j.State != "running" {
			state = jobEnd(j)
			since = ClockAt(time.Unix(j.Ended, 0), now)
		}
		port := ""
		if j.Port != 0 {
			port = strconv.Itoa(j.Port)
		}
		cmd := agentproto.JobCommandLine(j.Command)
		if len(cmd) > 60 {
			cmd = cmd[:57] + "..."
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", j.Name, state, since, port, clipOwner(j.Owner), cmd)
	}
	tw.Flush()
	return ExitOK
}

// clipOwner keeps a long chat title from pushing the commands out of a list.
func clipOwner(s string) string {
	if r := []rune(s); len(r) > 36 {
		return string(r[:35]) + "…"
	}
	return s
}

// jobFollow is how often logs -f asks for more.
var jobFollow = time.Second

// jobLogs is `studio job logs`.
func jobLogs(ctx context.Context, c Caller, args []string, env CLIEnv) int {
	name, follow, all := "", false, false
	for _, a := range args {
		switch a {
		case "-f", "--follow":
			follow = true
		case "--all":
			all = true
		default:
			if strings.HasPrefix(a, "-") || name != "" {
				fmt.Fprintln(env.Stderr, "usage: studio job logs <name> [-f] [--all]")
				return ExitUsage
			}
			name = a
		}
	}
	if name == "" {
		fmt.Fprintln(env.Stderr, "usage: studio job logs <name> [-f] [--all]")
		return ExitUsage
	}
	from := int64(-1)
	max := 64 << 10
	if all {
		from = 0
	}
	first := true
	for {
		raw, err := call(ctx, c, agentproto.MethodJobLogs, map[string]any{"name": name, "from": from, "max": max})
		if err != nil {
			if ctx.Err() != nil {
				return ExitOK
			}
			fmt.Fprintf(env.Stderr, "studio job logs: %v\n", err)
			return ExitFailed
		}
		var l agentproto.JobLogs
		if err := json.Unmarshal(raw, &l); err != nil {
			fmt.Fprintf(env.Stderr, "studio job logs: %v\n", err)
			return ExitFailed
		}
		out := l.Output
		if first && !all {
			out = lastLines(out, 200)
			if out != "" {
				out += "\n"
			}
		}
		first = false
		fmt.Fprint(env.Stdout, out)
		from = l.To
		if l.To-l.From >= int64(max) && (all || follow) {
			continue // more is there already
		}
		if !follow || !l.Running {
			if follow {
				fmt.Fprintf(env.Stderr, "[%s %s]\n", l.Job.Name, jobEnd(l.Job))
			}
			return ExitOK
		}
		if !sleep(ctx, jobFollow) {
			return ExitOK
		}
	}
}
