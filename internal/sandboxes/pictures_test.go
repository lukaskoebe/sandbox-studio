package sandboxes

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// A hook's pictures are recorded for its terminal, and the hook still reaches the memory.
func TestRoutePictures(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	env, err := st.CreateEnvironment(ctx, "shop")
	if err != nil {
		t.Fatal(err)
	}
	sb, err := st.CreateSandbox(ctx, store.Sandbox{EnvironmentID: env.ID, Name: "web"})
	if err != nil {
		t.Fatal(err)
	}
	m := &Manager{Store: st}
	asked := 0
	route := m.RoutePictures(func(context.Context, string, string, json.RawMessage) (any, error) { asked++; return "answer", nil })
	call := func(method, params string) {
		t.Helper()
		if v, err := route(ctx, sb.ID, method, json.RawMessage(params)); err != nil || v != "answer" {
			t.Fatal(v, err)
		}
	}
	m.NotePastedPicture(ctx, sb.ID, "main", agentproto.PasteDir+"/paste-1.png")
	m.NotePastedPicture(ctx, sb.ID, "main", agentproto.PasteDir+"/notes.txt") // no picture
	call(agentproto.MethodHook, `{"harness":"claude","event":"user-prompt","terminal":"main","pictures":[{"how":"pasted","n":1}]}`)
	call(agentproto.MethodHook, `{"harness":"claude","event":"tool-end","terminal":"main","pictures":[{"path":"/workspace/../workspace/a.png","how":"made"},{"path":"rel.png","how":"made"},{"path":"/etc/shadow","how":"read"}]}`)
	call(agentproto.MethodHook, `{"harness":"claude","event":"tool-end","terminal":"../x","pictures":[{"path":"/b.png","how":"read"}]}`)
	call("other", `{"terminal":"main","pictures":[{"path":"/c.png","how":"read"}]}`)
	if asked != 4 {
		t.Errorf("%d calls passed on", asked)
	}
	list, err := m.TerminalPictures(ctx, env.ID, sb.ID, "main")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].Path != "/workspace/a.png" || list[0].How != "made" || list[1].Path != agentproto.PasteDir+"/paste-1.png" || list[1].N != 1 {
		t.Fatalf("%+v", list)
	}
	// The terminal was closed and opened again under its name.
	m.terminals.last = map[string]watchedTerminals{sb.ID: {list: []Terminal{{Session: agentproto.Session{Name: "main", Created: time.Now().Add(time.Minute).Unix()}}}}}
	if list, err = m.TerminalPictures(ctx, env.ID, sb.ID, "main"); err != nil || len(list) != 0 {
		t.Fatalf("%+v %v", list, err)
	}
}
