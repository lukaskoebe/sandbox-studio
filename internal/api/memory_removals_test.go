package api

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/memory"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

func TestMemoryRemovals(t *testing.T) {
	h, s := newMemoryServer(t)
	env := newEnvironment(t, s, "work")
	base := testOrigin + "/api/environments/" + env.ID + "/memory/removals"
	prov, err := s.Store.CreateProvider(t.Context(), store.Provider{ID: store.NewID(), EnvironmentID: env.ID, Name: "claude", Kind: "claude_subscription"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	dev, err := s.Store.CreateTeammate(t.Context(), store.Teammate{EnvironmentID: env.ID, Name: "dev", Harness: "claude", ProviderID: prov.ID, GitName: "Dev", GitEmail: "dev@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	for i := range 6 {
		f, err := s.Memory.CreateFact(t.Context(), env.ID, memory.FactInput{Scope: memory.TeammateScope(dev.ID), Kind: "fact", Text: fmt.Sprintf("Shelf %d holds tea", i)}, memory.UserOrigin)
		if err != nil {
			t.Fatal(err)
		}
		if f, err = s.Memory.SetFactStatus(t.Context(), env.ID, f.ID, memory.StatusRetracted); err != nil {
			t.Fatal(err)
		}
		if err := s.Memory.Forgot(t.Context(), env.ID, dev.ID, f); err != nil {
			t.Fatal(err)
		}
	}
	list := func() []memory.RemovalWarning {
		t.Helper()
		rec := do(h, "GET", base, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("list: %d %s", rec.Code, rec.Body)
		}
		return decode[[]memory.RemovalWarning](t, rec)
	}
	got := list()
	if len(got) != 1 || got[0].TeammateID != dev.ID || len(got[0].Removed) != 6 {
		t.Fatalf("list: %+v", got)
	}
	one := got[0].Removed[0]
	if rec := do(h, "POST", base+"/"+dev.ID, fmt.Sprintf(`{"action":"restore","ids":[%d]}`, one.ID)); rec.Code != http.StatusNoContent {
		t.Fatalf("restore: %d %s", rec.Code, rec.Body)
	}
	if f, err := s.Memory.Fact(t.Context(), env.ID, one.Item); err != nil || f.Status != memory.StatusActive {
		t.Fatalf("restored: %+v %v", f, err)
	}
	if got = list(); len(got) != 1 || len(got[0].Removed) != 5 || got[0].Left != 1 {
		t.Fatalf("after one came back: %+v", got)
	}
	var ids string
	for i, r := range got[0].Removed {
		if i > 0 {
			ids += ","
		}
		ids += fmt.Sprint(r.ID)
	}
	if rec := do(h, "POST", base+"/"+dev.ID, `{"action":"keep","ids":[`+ids+`]}`); rec.Code != http.StatusNoContent {
		t.Fatalf("keep: %d %s", rec.Code, rec.Body)
	}
	if got = list(); len(got) != 0 {
		t.Fatalf("after keeping: %+v", got)
	}
}
