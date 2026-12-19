//go:build e2e

package e2e

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/acp/acptest"
	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// The scripted agent's texts, which the Playwright suite looks for.
const (
	ACPGreeting = "Hello from the scripted agent. I need to run the tests first."
	ACPTool     = "Run make test"
	// ACPCommand is what the tool call would run, which its permission card shows.
	ACPCommand = "make test 2>&1 | tee test.log"
	ACPDone    = "The tests passed."
	// ACPTable follows ACPDone in the same message: a markdown table, with a pipe in a code span.
	ACPTable = "\n\n| Package | Result |\n| --- | :---: |\n| `./... | tee` | ok |\n"
	// ACPPreview ends the message with a link to a server in the sandbox, as agents write them.
	ACPPreview = "\nThe app runs at http://localhost:5173/login."
	// ACPNotes names Markdown files as agents do: by a path from where the agent is, in a code
	// span or not.
	ACPNotes = " The plan is in `launch-plan.md`, next to README.md."
	// ACPLinks points at places in Studio as `studio links` lists them, and at one it doesn't know.
	ACPLinks = " Its registry is allowed by [this](studio:network/rule?host=registry.npmjs.org); [the rest](studio:settings/nowhere) is elsewhere."
	// ACPPicture shows a screenshot from the computer, as a reviewer does.
	ACPPicture = "\n\n![The checkout page after the change](/home/agent/shots/checkout.png)"
	// ACPQuiet is the whole answer of an agent of a quiet guest (PUT /api/e2e/sandboxes/{id}/quiet).
	ACPQuiet = "Nothing new since the last run."
	// ACPContextUsed is how many tokens each turn adds to the agent's context of ACPContextSize.
	ACPContextUsed = 52_000
	ACPContextSize = 200_000
)

// acpTurns is the script of every prompt: the agent thinks a moment, answers, asks to run a
// command, runs it once it gets an answer, and says so. Each turn has its own tool call ID.
func acpTurns(n int) []acptest.Turn {
	raw := func(v any) json.RawMessage {
		b, err := json.Marshal(v)
		if err != nil {
			panic(err)
		}
		return b
	}
	text := func(s string) json.RawMessage {
		return raw(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": s}})
	}
	turns := make([]acptest.Turn, n)
	for i := range turns {
		id := fmt.Sprintf("e2e-call-%d", i+1)
		turns[i] = acptest.Turn{Steps: []acptest.Step{
			// Long enough for the chat to show the agent starting.
			{Pause: 300 * time.Millisecond},
			{Update: text(ACPGreeting)},
			{Update: raw(map[string]any{"sessionUpdate": "tool_call", "toolCallId": id, "title": ACPTool, "kind": "execute", "status": "pending"})},
			{Permission: raw(map[string]any{
				"toolCall": map[string]any{"toolCallId": id, "title": ACPTool, "kind": "execute", "rawInput": map[string]any{"command": ACPCommand}},
				"options": []map[string]string{
					{"optionId": "allow", "name": "Allow", "kind": "allow_once"},
					{"optionId": "reject", "name": "Reject", "kind": "reject_once"},
				},
			})},
			{Update: raw(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": id, "status": "completed"})},
			{Update: text(ACPDone)},
			{Update: text(ACPTable)},
			{Update: text(ACPPreview)},
			{Update: text(ACPNotes)},
			{Update: text(ACPLinks)},
			{Update: text(ACPPicture)},
			// How full the context is: ACPContextUsed more each turn.
			{Update: raw(map[string]any{"sessionUpdate": "usage_update", "used": ACPContextUsed * (i + 1), "size": ACPContextSize})},
		}}
	}
	return turns
}

// acpQuietTurns is the script of a quiet guest's agents: each prompt gets one line, and the
// agent runs nothing. With context, each answer says that many tokens are in use; with pause, each
// turn runs at least that long before its line.
func acpQuietTurns(n int, context int64, pause time.Duration) []acptest.Turn {
	b, err := json.Marshal(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": ACPQuiet}})
	if err != nil {
		panic(err)
	}
	usage, err := json.Marshal(map[string]any{"sessionUpdate": "usage_update", "used": context, "size": ACPContextSize})
	if err != nil {
		panic(err)
	}
	turns := make([]acptest.Turn, n)
	for i := range turns {
		turns[i] = acptest.Turn{Steps: []acptest.Step{{Pause: max(pause, 300*time.Millisecond)}, {Update: b}}}
		if context > 0 {
			turns[i].Steps = append(turns[i].Steps, acptest.Step{Update: usage})
		}
	}
	return turns
}

// The question of an asking guest's agents (PUT /api/e2e/sandboxes/{id}/asks), which the
// Playwright suite answers, and what they say after it.
const (
	ACPQuestion = "Which database should the app use?"
	ACPAsked    = "Thanks, I'll set it up that way."
)

// acpAskingTurns is the script of an asking guest's agents: each prompt first asks a question
// whose schema Studio refuses, which the chat marks, then one with labelled options, the way
// OpenCode's ACP layer writes them (oneOf for one, anyOf for several), and says it got the answer.
func acpAskingTurns(n int) []acptest.Turn {
	invalid := json.RawMessage(`{"mode":"form","message":"Pick a branch","requestedSchema":{"type":"object","properties":{"branch":{"$ref":"#/branches"}}}}`)
	question := json.RawMessage(`{"mode":"form","message":"` + ACPQuestion + `","requestedSchema":{"type":"object","properties":{` +
		`"db":{"type":"string","title":"Database","oneOf":[{"const":"sqlite","title":"SQLite","description":"One file, no server"},{"const":"pg","title":"PostgreSQL","description":"A server of its own"}]},` +
		`"extras":{"type":"array","title":"Extras","items":{"anyOf":[{"const":"cache","title":"A cache"},{"const":"queue","title":"A job queue"}]}}},"required":["db"]}}`)
	done, err := json.Marshal(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": ACPAsked}})
	if err != nil {
		panic(err)
	}
	turns := make([]acptest.Turn, n)
	for i := range turns {
		turns[i] = acptest.Turn{Steps: []acptest.Step{{Pause: 300 * time.Millisecond}, {Elicit: invalid}, {Elicit: question}, {Update: done}}}
	}
	return turns
}

// ACPAgent is what the control API reports about one chat's scripted agent.
type ACPAgent struct {
	Chat     string            `json:"chat"`
	Harness  string            `json:"harness"`
	Prompts  []json.RawMessage `json:"prompts"`
	Outcomes []json.RawMessage `json:"outcomes"`
	Answers  []json.RawMessage `json:"answers" doc:"The answers to its questions (elicitation/create), in order"`
	Steers   []json.RawMessage `json:"steers" doc:"Messages steered or joined into a running turn"`
	Models   []string          `json:"models" doc:"The models session/set_config_option switched to, in order"`
	Efforts  []string          `json:"efforts" doc:"The thinking levels session/set_config_option set, in order"`
}

// acpInitWithoutImages is acptest.DefaultInit for an adapter that takes no images.
var acpInitWithoutImages = json.RawMessage(strings.Replace(string(acptest.DefaultInit), `"image":true`, `"image":false`, 1))

type acpProcess struct {
	start agentproto.StartACP
	agent *acptest.Agent
}

// serveACP answers an acp stream with a scripted ACP agent (acptest) in place of the
// harness's adapter: it acks the start like studio-agent does, then speaks ACP on the
// stream until the host closes it.
func (g *Guest) serveACP(st net.Conn, br *bufio.Reader) error {
	var req agentproto.StartACP
	if err := agentproto.ReadJSONLine(br, &req); err != nil {
		return err
	}
	// Like the adapters, every one takes _session/steering (OpenCode since 2.x).
	// A model named "refused" is one the agent doesn't list, as Codex refuses one.
	a := &acptest.Agent{SessionID: "e2e-session-" + req.Chat, Turns: acpTurns(20), Steering: true,
		RefuseModel: []string{"refused", "studio/refused", "anthropic/refused", "openai/refused"}}
	g.mu.Lock()
	if g.noImages {
		a.Init = acpInitWithoutImages
	}
	if g.quiet {
		a.Turns = acpQuietTurns(20, g.quietContext, g.quietPause)
		if g.quietFail != "" {
			a.Turns = append([]acptest.Turn{{Fail: g.quietFail}}, a.Turns...)
		}
	}
	if g.asks {
		a.Turns = acpAskingTurns(20)
	}
	g.acp = append(g.acp, &acpProcess{start: req, agent: a})
	g.mu.Unlock()
	if err := agentproto.WriteJSONLine(st, struct{}{}); err != nil {
		return err
	}
	a.Serve(&bufferedConn{Conn: st, r: br})
	return nil
}

// bufferedConn reads through the reader that held the start line.
type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) { return c.r.Read(p) }

// acpState reports the scripted agents of the guest, oldest first.
func (g *Guest) acpState() []ACPAgent {
	g.mu.Lock()
	procs := append([]*acpProcess(nil), g.acp...)
	g.mu.Unlock()
	out := []ACPAgent{}
	for _, p := range procs {
		prompts, outcomes, answers := p.agent.Snapshot()
		out = append(out, ACPAgent{Chat: p.start.Chat, Harness: p.start.Harness, Prompts: orEmpty(prompts), Outcomes: orEmpty(outcomes), Answers: orEmpty(answers), Steers: orEmpty(p.agent.Steered()), Models: append([]string{}, p.agent.SwitchedModels()...), Efforts: append([]string{}, p.agent.SetEfforts()...)})
	}
	return out
}

func orEmpty(v []json.RawMessage) []json.RawMessage {
	if v == nil {
		return []json.RawMessage{}
	}
	return v
}
