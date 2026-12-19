package agentcall

import (
	"strings"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// `studio app` (docs/agent-cli.md#apps): the small tools a teammate keeps for the user, which
// internal/apps serves. They are the command's only: an agent builds an app now and then.

// The app tools.
var (
	AppProposeCall = Tool{agentproto.MethodAppPropose,
		"Propose an app: a small tool you build for the user and keep up to date, which they open from Studio's Apps page, such as a " +
			"dashboard or a form. Nothing is added until the user approves the card.\n\n" +
			"An app is one of two. A page: an HTML, markdown, SVG, picture, table or JSON file on main of your Studio repository " +
			"(--page projects/price-watch/index.html). It opens at once, also on the user's phone, without your computer; it has no " +
			"network, so keep its data in a file beside it and push that to update it. Or a server in this computer (--command 'python3 serve.py' " +
			"--dir ~/studio/projects/price-watch --port 8000): opening the app starts the computer and the command, as a job with the app's name, and " +
			"it stops when nobody used it for --idle-stop. Listen on 127.0.0.1, ask for no sign-in (only the user reaches it), and keep what must last in files. " +
			"The user may open it on their phone too: there scripts have no document.cookie and no service worker, so use localStorage, and give pages a viewport meta tag.\n\n" +
			"Use the command again with the same name to change an app: what you leave out stays. A new title, icon, page or start asks " +
			"the user again; a new command, dir, port or restart doesn't, nor does changing the app's own files.\n\n" +
			"Example: studio app propose price-watch --title 'Price watch' --icon chart --page projects/price-watch/index.html --reason 'The prices you asked me to follow, updated each morning.'",
		obj([]string{"name"}, map[string]any{
			"name":    str("The app's name: letters, digits, dots, dashes and underscores", "maxLength", agentproto.MaxJobName),
			"title":   str("What the user sees, a word or three", "maxLength", 60),
			"icon":    str("One of "+strings.Join(agentproto.AppIcons, ", "), "enum", agentproto.AppIcons),
			"page":    str("The file of your Studio repository it shows, such as projects/<name>/index.html", "maxLength", 1024),
			"command": str("The command that serves it, one shell command line", "maxLength", agentproto.MaxJobCommand),
			"dir":     str("The directory the command starts in, absolute or from ~/; default the home directory", "maxLength", 1024),
			"port":    map[string]any{"type": "integer", "minimum": 1, "maximum": 65535, "description": "The port it serves on"},
			"start": str("on-open (the default): opening the app starts it; keep: it runs for as long as this computer does", "enum",
				[]string{"on-open", "keep"}),
			"idle_stop": str("on-open: it stops after this long without use, 1m to 24h; default 30m", "maxLength", 16),
			"restart":   str("When Studio starts it again after it ends by itself; default on-failure", "enum", []string{"never", "on-failure", "always"}),
			"retries":   map[string]any{"type": "integer", "minimum": 0, "maximum": 20, "description": "How often in a row; default 5"},
			"reason":    str("One or two sentences for the user: what the app is for", "maxLength", 500),
		})}
	AppListCall = Tool{agentproto.MethodAppList,
		"Your apps: what each shows or runs, and whether it runs now, sleeps or failed, and why. `studio job logs <job>` has what a server printed.",
		obj(nil, map[string]any{})}
	AppStartCall = Tool{agentproto.MethodAppStart,
		"Start your app's server, or start it again if it runs, such as after you changed its code, and wait until its port answers. The answer says whether it did.",
		obj([]string{"name"}, map[string]any{"name": str("The app's name", "maxLength", agentproto.MaxJobName)})}
	AppStopCall = Tool{agentproto.MethodAppStop, "Stop your app's server. Opening the app starts it again.",
		obj([]string{"name"}, map[string]any{"name": str("The app's name", "maxLength", agentproto.MaxJobName)})}
	AppRemoveCall = Tool{agentproto.MethodAppRemove,
		"Take one of your apps out of Studio. Its code and data stay. Where your settings live in your Studio repository, the user approves it first.",
		obj([]string{"name"}, map[string]any{"name": str("The app's name", "maxLength", agentproto.MaxJobName)})}
)

func init() {
	CLITools = append(CLITools, AppProposeCall, AppListCall, AppStartCall, AppStopCall, AppRemoveCall)
	for _, t := range []Tool{AppProposeCall, AppStartCall, AppStopCall, AppRemoveCall} {
		commandNames[t.Name] = struct {
			words string
			args  []string
		}{"app " + strings.TrimPrefix(t.Name, "app_"), []string{"name"}}
	}
}
