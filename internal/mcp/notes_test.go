package mcp

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

func TestCleanNote(t *testing.T) {
	for in, want := range map[string]string{
		"  always create tickets\n in English ": "always create tickets in English",
		"in​ English‮":                          "in English",
		"tab\tand\x00null":                      "tab and null",
		"":                                      "",
	} {
		got, err := CleanNote(in)
		if err != nil || got != want {
			t.Errorf("CleanNote(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := CleanNote(strings.Repeat("é", MaxNote)); err != nil {
		t.Errorf("a note of %d characters: %v", MaxNote, err)
	}
	if _, err := CleanNote(strings.Repeat("a", MaxNote+1)); !errors.Is(err, ErrInvalid) {
		t.Errorf("a note too long: %v", err)
	}
}

// TestNoteInToolLists: the user's note ends the tool's description in tools/list as agents get
// it and in `studio mcp`, and the pinned definition stays the server's.
func TestNoteInToolLists(t *testing.T) {
	up := newFakeUpstream(t, "new")
	f := newFixture(t, up)
	m := f.create(up)
	note, err := f.svc.SetNote(f.ctx, m, "create_issue", " always create tickets\nin English ", store.MCPNoteManual)
	if err != nil || note != "always create tickets in English" {
		t.Fatalf("SetNote: %q, %v", note, err)
	}
	res, err := f.connect("fake", "").ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	want := "Creates an issue.\n\n" + notePrefix + "always create tickets in English"
	for _, tool := range res.Tools {
		switch tool.Name {
		case "create_issue":
			if tool.Description != want {
				t.Errorf("create_issue's description: %q", tool.Description)
			}
		case "echo":
			if tool.Description != "Echoes the text." {
				t.Errorf("echo's description, which has no note: %q", tool.Description)
			}
		}
	}
	pinned, err := f.st.MCPTool(f.ctx, m.ID, "create_issue")
	if err != nil || strings.Contains(string(pinned.Def), "English") {
		t.Fatalf("the pinned definition took the note: %s, %v", pinned.Def, err)
	}

	out, err := f.svc.scriptTools(f.ctx, f.sb, json.RawMessage(`{"server":"fake"}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range out.(map[string]any)["tools"].([]ScriptTool) {
		if tool.Name == "create_issue" && (tool.Description != want || tool.Note != "always create tickets in English") {
			t.Errorf("studio mcp's create_issue: %+v", tool)
		}
	}

	if _, err := f.svc.SetNote(f.ctx, m, "create_issue", "", store.MCPNoteManual); err != nil {
		t.Fatal(err)
	}
	if res, _ = f.connect("fake", "").ListTools(t.Context(), nil); res == nil {
		t.Fatal("no list")
	}
	for _, tool := range res.Tools {
		if tool.Name == "create_issue" && tool.Description != "Creates an issue." {
			t.Errorf("a cleared note stays: %q", tool.Description)
		}
	}
}

// TestKeepDeniedNote: Deny with keepNote keeps the note as the tool's note, and the agent hears
// so; keepNote takes a note, and only with a deny.
func TestKeepDeniedNote(t *testing.T) {
	up := newFakeUpstream(t, "new")
	f := newFixture(t, up)
	m := f.create(up)
	cs := f.connect("fake", "")
	f.svc.Hold = 5 * time.Second
	kind := func() integrations.ApprovalKind {
		for _, k := range f.svc.ApprovalKinds() {
			if k.Kind == KindCall {
				return k
			}
		}
		t.Fatal("no mcp.call kind")
		return integrations.ApprovalKind{}
	}()
	done := make(chan *sdk.CallToolResult)
	go func() {
		res, _ := cs.CallTool(t.Context(), &sdk.CallToolParams{Name: "create_issue", Arguments: map[string]any{"text": "auf Deutsch"}})
		done <- res
	}()
	a := f.pending(KindCall)
	for _, d := range []Decision{
		{Action: Deny, Options: integrations.Options(CallOptions{KeepNote: true})},
		{Action: Deny, Note: strings.Repeat("x", MaxNote+1), Options: integrations.Options(CallOptions{KeepNote: true})},
		{Action: Allow, Note: "in English", Options: integrations.Options(CallOptions{KeepNote: true})},
	} {
		if err := kind.Decide(f.ctx, a, d); !errors.Is(err, ErrAction) {
			t.Fatalf("%s with %q kept: %v", d.Action, d.Note, err)
		}
	}
	f.decide(KindCall, a, Decision{Action: Deny, Note: "Always create tickets in English.", Options: integrations.Options(CallOptions{KeepNote: true})})
	res := <-done
	if !res.IsError || !strings.Contains(text(res), "Always create tickets in English.") || !strings.Contains(text(res), "kept it as the tool's note") {
		t.Fatalf("the denied call answered %q", text(res))
	}
	tool, err := f.st.MCPTool(f.ctx, m.ID, "create_issue")
	if err != nil || tool.Note != "Always create tickets in English." || tool.NoteSource != store.MCPNoteDenial {
		t.Fatalf("the tool after the denial: %+v, %v", tool, err)
	}
	decided, err := f.st.Approval(f.ctx, f.sb.EnvironmentID, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if p, err := ReadCall(decided); err != nil || !p.KeptNote {
		t.Fatalf("the card doesn't say it kept the note: %+v, %v", p, err)
	}
}
