package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/harnessupdates"
	"github.com/lukaskoebe/sandbox-studio/internal/sandboxes"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// toolsOnly is a computer that only lists its tools.
type toolsOnly struct{ harnessupdates.Computers }

func (toolsOnly) Tools(context.Context, string, string) (sandboxes.Tools, error) {
	return sandboxes.Tools{Harnesses: []agentproto.HarnessVersion{{Harness: "codex", Version: "0.162.1"}}}, nil
}

func TestHarnessUpdates(t *testing.T) {
	h, s := newTestServer(t)
	const url = "http://localhost:7878/api/system/harness-updates"
	if rec := do(h, "GET", url, ""); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("without the service: %d %s", rec.Code, rec.Body)
	}
	s.HarnessUpdates = &harnessupdates.Service{Store: s.Store, Computers: toolsOnly{}, Log: s.Log}
	s.Sandboxes = &sandboxes.Manager{Store: s.Store}

	var st HarnessUpdates
	rec := do(h, "GET", url, "")
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &st) != nil || st.Mode != harnessupdates.ModeTell {
		t.Fatalf("default: %d %s", rec.Code, rec.Body)
	}
	rec = do(h, "PUT", url, `{"mode":"install"}`)
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &st) != nil || st.Mode != harnessupdates.ModeInstall {
		t.Fatalf("install: %d %s", rec.Code, rec.Body)
	}
	if rec = do(h, "PUT", url, `{"mode":"always"}`); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("another mode: %d %s", rec.Code, rec.Body)
	}

	ctx := context.Background()
	env, err := s.Store.CreateEnvironment(ctx, "work")
	if err != nil {
		t.Fatal(err)
	}
	sb, err := s.Store.CreateSandbox(ctx, store.Sandbox{EnvironmentID: env.ID, Name: "dev", CPUs: 1})
	if err != nil {
		t.Fatal(err)
	}
	base := "http://localhost:7878/api/environments/" + env.ID + "/sandboxes/"
	var tools SandboxTools
	rec = do(h, "PUT", base+sb.ID+"/harnesses/codex/keep", `{"keep":true}`)
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &tools) != nil || len(tools.Harnesses) != 1 || !tools.Harnesses[0].Keep {
		t.Fatalf("keep: %d %s", rec.Code, rec.Body)
	}
	if rec = do(h, "PUT", base+sb.ID+"/harnesses/claude/keep", `{"keep":true}`); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("keep what it hasn't: %d %s", rec.Code, rec.Body)
	}
	if rec = do(h, "PUT", base+"nope/harnesses/codex/keep", `{"keep":true}`); rec.Code != http.StatusNotFound {
		t.Fatalf("no such computer: %d %s", rec.Code, rec.Body)
	}
}
