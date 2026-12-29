package connected

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

func (f *farStudio) waits(summary string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.summary = summary
}

// What waits there comes with the Studio, as the other computer says it, and goes when that is
// gone; one from before summaries is connected without.
func TestSummaryOfAnotherStudio(t *testing.T) {
	f, n := newFar(t), newNear(t)
	id := n.add(f).ID
	view := func() Studio {
		list, err := n.List(t.Context())
		if err != nil || len(list) != 1 {
			t.Fatalf("%v, %v", list, err)
		}
		return list[0]
	}
	until := func(what string, ok func(Studio) bool) {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			v := view()
			if ok(v) {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: %+v", what, v)
			}
			// As the next look would: it waits for its turn otherwise.
			if k, err := n.conn(id); err == nil {
				k.poke()
			}
		}
	}
	if v := view(); v.State != StateConnected || v.Summary != nil {
		t.Fatalf("an older Studio = %+v", v)
	}
	f.waits(`{"environments":[{"id":"main","name":"Home\u0007 lab","waiting":2,"newest":"2026-12-23T10:00:00Z","working":1},
		{"id":"../x","name":"no ID","waiting":7},{"id":"b","name":"` + strings.Repeat("long ", 40) + `","waiting":-1,"working":0}]}`)
	until("two wait", func(v Studio) bool { return v.Summary != nil })
	envs := view().Summary.Environments
	if len(envs) != 2 || envs[0].Name != "Home lab" || envs[0].Waiting != 2 || envs[0].Working != 1 || envs[0].Newest == nil {
		t.Fatalf("summary = %+v", envs)
	}
	if envs[1].Waiting != 0 || len(envs[1].Name) > maxName {
		t.Fatalf("not cleaned: %+v", envs[1])
	}
	// Once too busy to say, what it last said stays.
	k, err := n.conn(id)
	if err != nil {
		t.Fatal(err)
	}
	f.waits("busy")
	k.poke()
	time.Sleep(200 * time.Millisecond)
	if v := view(); v.State != StateConnected || v.Summary == nil {
		t.Fatalf("while it is busy: %+v", v)
	}
	// Its login ended: the next look gets another, and the count goes on.
	f.endLogins()
	f.waits(`{"environments":[{"id":"main","name":"Home lab","waiting":0,"working":0}]}`)
	until("none waits", func(v Studio) bool {
		return v.State == StateConnected && v.Summary != nil && v.Summary.Environments[0].Waiting == 0
	})
	f.CloseClientConnections()
	f.Close()
	until("gone", func(v Studio) bool { return v.State != StateConnected && v.Summary == nil })
}

// What another Studio says about its teammates, requests and threads is only shown once it is
// cleaned: IDs and pages go into addresses, and the rest is text of any length.
func TestSummaryListsAreCleaned(t *testing.T) {
	many := make([]ThreadSummary, MaxThreads+5)
	for i := range many {
		many[i] = ThreadSummary{ID: "t", Title: "a", Teammate: "../x"}
	}
	in := Summary{Environments: []EnvironmentSummary{{
		ID: "main", Name: "Home lab",
		Teammates: []TeammateSummary{{ID: "iris", Name: "Iris\u202e", Avatar: "👩‍🌾", Waiting: -2, Working: 1}, {ID: "a/b", Name: "Bad"}, {ID: "none"}},
		Requests: []RequestSummary{
			{ID: "r1", Text: "Iris wants\n to\u0007 reach " + strings.Repeat("x", 400), Path: "/e/main/git/reviews/r1", Once: true},
			{ID: "r2", Text: "elsewhere", Path: "//evil.example/x"},
			{ID: "r3", Text: "up", Path: "/e/main/../../api"},
			{ID: "r4", Text: " \u0007 ", Path: "/e/main"},
		},
		Threads: many,
	}}}
	e := in.clean().Environments[0]
	if len(e.Teammates) != 1 || e.Teammates[0] != (TeammateSummary{ID: "iris", Name: "Iris", Avatar: "👩‍🌾", Working: 1}) {
		t.Errorf("teammates = %+v", e.Teammates)
	}
	if len(e.Requests) != 3 || e.Requests[0].Path != "/e/main/git/reviews/r1" || e.Requests[1].Path != "/e/main" || e.Requests[2].Path != "/e/main" {
		t.Errorf("requests = %+v", e.Requests)
	}
	if text := e.Requests[0].Text; !strings.HasPrefix(text, "Iris wants to reach xxx") || len([]rune(text)) != maxText {
		t.Errorf("text = %q", text)
	}
	if len(e.Threads) != MaxThreads || e.Threads[0].Teammate != "" {
		t.Errorf("%d threads, %+v", len(e.Threads), e.Threads[0])
	}
}

// An answer from here is for this one time, goes out with the login there, also when that one
// has ended, and what the other Studio refuses comes back in its words.
func TestAnswerAnotherStudiosRequest(t *testing.T) {
	f, n := newFar(t), newNear(t)
	id := n.add(f).ID
	k, err := n.conn(id)
	if err != nil {
		t.Fatal(err)
	}
	answerable := func(ids ...string) {
		var reqs []RequestSummary
		for _, r := range ids {
			reqs = append(reqs, RequestSummary{ID: r, Text: "x", Once: true})
		}
		reqs = append(reqs, RequestSummary{ID: "push", Text: "Iris wants to push"})
		n.setSummary(k, &Summary{Environments: []EnvironmentSummary{{ID: "main", Requests: reqs}}})
	}
	answerable("r1")
	f.endLogins()
	if err := n.Answer(t.Context(), id, "main", "r1", true); err != nil {
		t.Fatal(err)
	}
	answerable("r2")
	if err := n.Answer(t.Context(), id, "main", "r2", false); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	decided := slices.Clone(f.decided)
	f.mu.Unlock()
	if want := []string{`main/r1 {"action":"allow","lifetime":"once"}`, `main/r2 {"action":"deny","lifetime":"once"}`}; !slices.Equal(decided, want) {
		t.Errorf("decided = %q", decided)
	}
	var r *Refused
	answerable("gone")
	if err := n.Answer(t.Context(), id, "main", "gone", true); !errors.As(err, &r) || r.Status != http.StatusConflict || r.Text != "nothing waits for this any more" {
		t.Errorf("refused = %v", err)
	}
	// What takes more than a line to judge is decided there.
	answerable()
	if err := n.Answer(t.Context(), id, "main", "push", true); !errors.As(err, &r) || r.Status != http.StatusConflict {
		t.Errorf("a push = %v", err)
	}
	for _, bad := range [][3]string{{id, "main", "../x"}, {id, "a/b", "r1"}, {"nobody", "main", "r1"}} {
		if err := n.Answer(t.Context(), bad[0], bad[1], bad[2], true); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("%q = %v", bad, err)
		}
	}
}
