package mcp

import (
	"bytes"
	"encoding/json"
	"path"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

func (f *fixture) put(sb store.Sandbox, params json.RawMessage) (any, error) {
	return f.svc.putFile(f.ctx, sb, params)
}

// TestPutFile copies a computer's file to a local server's VM: a call that names the copy shows
// it on its card, and the user opens the copy, not the computer's file, which may have changed.
// A name that reads as another is refused, as is a server at its provider.
func TestPutFile(t *testing.T) {
	f := newFixture(t, newFakeUpstream(t, "new"))
	brokers, guest := f.brokered()
	p, err := ParseCustom([]byte(trackerEntry))
	if err != nil {
		t.Fatal(err)
	}
	m, err := f.svc.Create(f.ctx, f.vault, Setup{EnvironmentID: f.sb.EnvironmentID, Parsed: p, AssignAll: true,
		Placeholders: map[string][]string{"TRACKER_KEY": {"api.tracker.example"}}})
	if err != nil {
		t.Fatal(err)
	}
	m = f.waitInstall(m.ID)
	file := f.sb.ID + ":/workspace/report.pdf"
	guest.set(func(g *fakeGuest) {
		g.files = map[string][]byte{file: []byte("the report, in several parts"), f.sb.ID + ":/workspace/fdp.\u202eexe": []byte("x")}
	})
	put := func(server, p string) (CallFile, string) {
		t.Helper()
		var out CallFile
		msg := f.agentCall(f.put, map[string]any{"server": server, "path": p}, &out)
		return out, msg
	}
	got, msg := put("tracker", "/workspace/../workspace/report.pdf")
	if msg != "" || got.Name != "report.pdf" || got.Size != 28 || got.Source != "/workspace/report.pdf" ||
		!strings.HasPrefix(got.Path, agentproto.MCPFilesDir+"/") || path.Base(got.Path) != "report.pdf" || !brokers.runs(m.ID) {
		t.Fatalf("copied %+v, %q", got, msg)
	}
	if again, msg := put("tracker", "/workspace/report.pdf"); msg != "" || again != got {
		t.Fatalf("copied again as %+v, %q", again, msg)
	}
	// The file changes: its copy goes elsewhere, and the first stays.
	guest.set(func(g *fakeGuest) { g.files[file] = []byte("another") })
	if other, msg := put("tracker", "/workspace/report.pdf"); msg != "" || other.Path == got.Path {
		t.Fatalf("the changed file went to %+v, %q", other, msg)
	}
	for _, c := range [][3]string{
		{"tracker", "report.pdf", "absolute path"},
		{"tracker", "/workspace/gone.pdf", "couldn't be read"},
		{"tracker", "/workspace/fdp.\u202eexe", "rename it"},
		{"nothere", "/workspace/report.pdf", "no MCP server"},
	} {
		if _, msg := put(c[0], c[1]); !strings.Contains(msg, c[2]) {
			t.Errorf("%s to %s: %q", c[1], c[0], msg)
		}
	}

	args, _ := json.Marshal(map[string]any{"title": "x", "attachments": []string{got.Path, "/etc/hosts"}})
	if _, _, g, err := f.svc.gateCall(f.ctx, f.sb, m, "file_issue", args, true); err != nil || g == nil {
		t.Fatalf("the call: %+v, %v", g, err)
	}
	a := f.pending(KindCall)
	var card CallPayload
	if err := json.Unmarshal(a.Payload, &card); err != nil || len(card.Files) != 1 || card.Files[0] != got {
		t.Fatalf("the card shows %+v, %v", card.Files, err)
	}
	shown, read, err := f.svc.CallFileReader(f.ctx, a.EnvironmentID, a.ID, 0)
	if err != nil || shown != got {
		t.Fatalf("opened %+v, %v", shown, err)
	}
	var data []byte
	for {
		r, err := read(int64(len(data)))
		if err != nil {
			t.Fatal(err)
		}
		data = append(data, r.Data...)
		if int64(len(data)) == r.Size {
			break
		}
	}
	if !bytes.Equal(data, []byte("the report, in several parts")) {
		t.Fatalf("the copy holds %q", data)
	}
	if _, _, err := f.svc.CallFileReader(f.ctx, a.EnvironmentID, a.ID, 1); err != ErrNoCallFile {
		t.Fatalf("a file the card doesn't name: %v", err)
	}
}

// A server at its provider takes no files this way.
func TestPutFileRemote(t *testing.T) {
	up := newFakeUpstream(t, "new")
	f := newFixture(t, up)
	f.brokered()
	m := f.create(up)
	var out CallFile
	if msg := f.agentCall(f.put, map[string]any{"server": m.Slug, "path": "/workspace/report.pdf"}, &out); !strings.Contains(msg, "at its provider") {
		t.Fatalf("answered %q", msg)
	}
	if s := f.svc.agentInstructions(f.sb, m.Slug); s != "" {
		t.Fatalf("tells agents %q", s)
	}
}
