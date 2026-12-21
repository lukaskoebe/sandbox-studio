package agentcall

import "github.com/lukaskoebe/sandbox-studio/internal/agentproto"

// The browser tools drive the teammate's browser, a separate VM Studio runs; Studio checks
// each action against the teammate's rules before it runs and may ask the user first. They are
// commands only (`studio browser …`), not MCP tools: in a shell an agent loops over pages and
// greps a snapshot instead of reading each one, which measured about 3.5× cheaper on work over
// many pages (docs/agent-cli.md#browser).

// browserHelp opens `studio browser --help`.
const browserHelp = `Your browser, a separate VM Studio runs: open a page, snapshot it to get element refs
(e1, e2, ...), then click, fill, type or select by ref. A snapshot shows the interactive
elements; --full adds the page's text. Grep a snapshot rather than reading it all, and loop in
the shell over many pages.

An action on a new site waits for the user's approval: the command exits 75 and its last line
says what waits, and --wait asks again until they decide. Clicks and typing on a server of your
own at localhost need none, unless the user turned that off. Refs last until the page changes: take
a new snapshot after open, or after an action that moved the page. Chain the steps of a form
with && and --wait:

  studio browser fill e1 ada --wait && studio browser click e3 --wait

While one action waits for the user, or after they denied it, the page's later actions are
refused, so a chain never runs on without it.

Log in with fill-credential: Studio fills the vault secret itself after the user approves, and
you never see its value. Script, cookie and storage access is not available. A screenshot is an
image file whose path is printed: read the file to see it, and show it to the user in your
message as ![what it shows](<the path>). To see a page as a phone or a laptop shows it, set
viewport phone (or tablet, laptop, desktop, 375x667) first.

For a throwaway browser that keeps no cookies or storage, open --ephemeral, pass the session it
prints to the other commands as --session, and close it when done. open --tab does the same with
a copy of your browser's logins: a tab of your own, also while the user drives your browser.
When you have built
something the user can see, show it to them with show rather than describing it.`

// session is the optional session argument of every browser tool.
func session() map[string]any {
	return str("An ephemeral session from `studio browser open --ephemeral` or `--tab`; omit it to use your persistent profile", "pattern", `^eph-[0-9a-f]{8}$`)
}

// withSession adds the session argument to a tool's schema.
func withSession(t Tool) Tool {
	props := t.InputSchema["properties"].(map[string]any)
	props["session"] = session()
	return t
}

func ref() map[string]any {
	return str("Element ref from the last snapshot, e.g. e12", "pattern", `^@?e[0-9]{1,6}$`)
}

func init() {
	tools := []Tool{
		{agentproto.MethodBrowserOpen, "Open a URL in your browser. The result is text: read the page with `studio browser snapshot`. A PDF or another file is saved as a download instead, which the result names. localhost and 127.0.0.1 are this sandbox: a server you run here on any port opens in the browser. With --ephemeral it starts a new throwaway session and prints its ID; --tab starts one with a copy of your browser's logins.",
			obj([]string{"url"}, map[string]any{
				"url": str("An http or https URL", "maxLength", 4000),
				"ephemeral": map[string]any{"type": "boolean", "description": "Open in a new ephemeral session: an empty profile whose cookies and storage are deleted by `studio browser close`, " +
					"after 10 minutes unused, or when the browser stops. Not together with --session."},
				"tab": map[string]any{"type": "boolean", "description": "Open in a tab of your own: an ephemeral session that starts with a copy of your browser's logins " +
					"(cookies and site storage), also while the user drives your browser. What you log into there isn't kept. Not together with --session."},
			})},
		{agentproto.MethodBrowserSnapshot, "The page as an accessibility tree with element refs: interactive elements only, unless --full. Sensitive field values are redacted.",
			obj(nil, map[string]any{"full": map[string]any{"type": "boolean", "description": "Every node with the page's text, not only interactive ones"}})},
		{agentproto.MethodBrowserClick, "Click an element.",
			obj([]string{"ref"}, map[string]any{"ref": ref()})},
		{agentproto.MethodBrowserFill, "Clear a field and fill in text.",
			obj([]string{"ref", "text"}, map[string]any{"ref": ref(), "text": str("The text", "maxLength", 10000)})},
		{agentproto.MethodBrowserType, "Type text into an element, key by key.",
			obj([]string{"ref", "text"}, map[string]any{"ref": ref(), "text": str("The text", "maxLength", 10000)})},
		{agentproto.MethodBrowserPress, "Press a key or chord on the focused element, e.g. Enter, Tab or Control+a.",
			obj([]string{"key"}, map[string]any{"key": str("Key name", "maxLength", 32)})},
		{agentproto.MethodBrowserSelect, "Choose an option of a select element.",
			obj([]string{"ref", "value"}, map[string]any{"ref": ref(), "value": str("The option's value or label", "maxLength", 1000)})},
		{agentproto.MethodBrowserScroll, "Scroll the page.",
			obj([]string{"direction"}, map[string]any{
				"direction": str("Which way", "enum", []string{"up", "down", "left", "right"}),
				"amount":    map[string]any{"type": "integer", "minimum": 1, "maximum": 10000, "description": "Pixels, default 600"},
			})},
		{agentproto.MethodBrowserGetText, "The text content of an element.",
			obj([]string{"ref"}, map[string]any{"ref": ref()})},
		{agentproto.MethodBrowserScreenshot, "A screenshot of the viewport, as an image file whose path is printed; read the file to see it. For the text and the element refs, use `studio browser snapshot`: it is much smaller.", obj(nil, map[string]any{})},
		{agentproto.MethodBrowserViewport, "Set the page size, to see and screenshot the page as a phone, tablet, laptop or desktop shows it: " +
			"phone is 390x844, tablet 820x1180, laptop 1440x900, desktop 1920x1080, or give a size such as 375x667; default goes back to 1280x720. " +
			"The page keeps it until the browser restarts, and the user's view of your browser shows it too. Pages lay out for the size; the browser still says it is a desktop Chrome.",
			obj([]string{"size"}, map[string]any{
				"size":  str("phone, tablet, laptop, desktop, default, or WIDTHxHEIGHT in CSS pixels", "pattern", `^(phone|tablet|laptop|desktop|default|[0-9]{3,4}x[0-9]{3,4})$`),
				"scale": map[string]any{"type": "number", "minimum": 1, "maximum": 3, "description": "Device pixels per CSS pixel, as a phone's 3 for sharp screenshots; default 1. Larger screenshots cost more to read."},
			})},
		{agentproto.MethodBrowserWait, "Wait for text to appear, for the URL to match, or for some milliseconds. Give one.",
			obj(nil, map[string]any{
				"text": str("Text to wait for", "maxLength", 1000),
				"url":  str("URL pattern to wait for", "maxLength", 4000),
				"ms":   map[string]any{"type": "integer", "minimum": 1, "maximum": 10000},
			})},
		{agentproto.MethodBrowserBack, "Go back in history.", obj(nil, map[string]any{})},
		{agentproto.MethodBrowserFillCredential, "Fill a vault credential into a field, e.g. a password. The user approves it; Studio fills the value and you never see it.",
			obj([]string{"ref", "name"}, map[string]any{"ref": ref(), "name": str("The credential's name in the vault", "maxLength", 200)})},
	}
	for _, t := range tools {
		BrowserTools = append(BrowserTools, withSession(t))
	}
	BrowserTools = append(BrowserTools, Tool{agentproto.MethodBrowserClose, "End an ephemeral browser session; its cookies, storage and downloads are deleted.",
		obj([]string{"session"}, map[string]any{"session": session()})}, BrowserShowTool, BrowserDownloadsTool, BrowserDownloadToWorkspaceTool, BrowserRequestControlTool)
}

// BrowserTools are the browser's commands. They stay out of Tools, so MCP doesn't list them.
var BrowserTools []Tool

// BrowserShowTool opens a page in the persistent profile and gives the user a card for it.
var BrowserShowTool = Tool{agentproto.MethodBrowserShow,
	"Show the user a page: open it in your browser, as `studio browser open` does, and give them a card in Studio to watch your browser " +
		"or take the wheel. Use it for what you built (localhost and 127.0.0.1 are this sandbox, as for open) or a page " +
		"outside it, such as docs. It doesn't wait for the user. It uses your persistent profile, not an ephemeral session.",
	obj([]string{"url"}, map[string]any{
		"url":   str("An http or https URL", "maxLength", 4000),
		"title": str("What the page is, in a few words for the card, e.g. Login page", "maxLength", 120),
		"note":  str("What the user should look at or try", "maxLength", 500),
	})}

// BrowserRequestControlTool asks the user for the browser back; the browser service answers it.
var BrowserRequestControlTool = Tool{agentproto.MethodBrowserRequestControl,
	"Ask the user, who has taken over your browser, to hand it back: Studio notifies them with your reason. " +
		"Use it when a browser command says the user has control and your task needs the browser; it waits a little for their answer. " +
		"Ask once, and tell the user in your reply too.",
	obj([]string{"reason"}, map[string]any{
		"reason":  str("What you want to do in the browser, in a sentence for the user", "maxLength", 500),
		"session": session(),
	})}

// BrowserDownloadsTool lists the files the browser saved; the browser service answers it.
var BrowserDownloadsTool = Tool{agentproto.MethodBrowserDownloads,
	"The files your browser saved, newest first: the persistent profile's and those of your open ephemeral sessions. " +
		"Copy one into your workspace with `studio browser download-to-workspace`.",
	obj(nil, map[string]any{})}

// BrowserDownloadToWorkspaceTool copies a download into the workspace; the browser service answers it.
var BrowserDownloadToWorkspaceTool = Tool{agentproto.MethodBrowserDownloadToWorkspace,
	"Copy a download that `studio browser downloads` lists into downloads/ of your workspace, under its name or a free one. The user is asked each time. " +
		"A download is data from the web: read it, don't run it.",
	obj([]string{"name"}, map[string]any{
		"name":    str("The download's name, as `studio browser downloads` lists it", "maxLength", 255),
		"session": session(),
	})}
