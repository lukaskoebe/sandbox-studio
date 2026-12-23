package connected

import (
	"strings"
	"testing"
	"time"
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
