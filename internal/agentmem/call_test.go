package agentmem

import (
	"errors"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

func TestCall(t *testing.T) {
	f := newFixture(t)
	f.llm.reply = `{"sentence":"Send {text}"}`
	r := Request{System: "write a view", User: "<tool>{}</tool>", MaxTokens: 100}

	resp, m, err := f.svc.Call(f.ctx, f.env, nil, r)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Text != f.llm.reply || m.Model != "claude-haiku-4-5" || f.llm.n() != 1 {
		t.Fatalf("answer %q from %q after %d calls", resp.Text, m.Model, f.llm.n())
	}
	// It counts with memory's usage of the day.
	u, err := f.svc.usage(f.ctx, f.env)
	if err != nil {
		t.Fatal(err)
	}
	if u.Calls != 1 || u.InputTokens != 1000 || u.CostMicros != m.Cost(1000, 200) {
		t.Fatalf("usage %+v", u)
	}

	// A utility given in place of the service's is the one called.
	other := &fakeLLM{reply: "other"}
	resp, _, err = f.svc.Call(f.ctx, f.env, func(p store.Provider, _ string) (LLM, UtilityModel, error) {
		m, _ := UtilityFor(p)
		return other, m, nil
	}, r)
	if err != nil || resp.Text != "other" || f.llm.n() != 1 {
		t.Fatalf("given utility: %q, %v", resp.Text, err)
	}

	// Past the day's budget, nothing is called.
	f.svc.Budget.MaxCostMicros = 1
	if _, _, err := f.svc.Call(f.ctx, f.env, nil, r); !errors.Is(err, ErrOverBudget) || f.llm.n() != 1 {
		t.Fatalf("over budget: %v after %d calls", err, f.llm.n())
	}
	if u, _ := f.svc.usage(f.ctx, f.env); u.Skipped != 1 {
		t.Fatalf("skipped %d", u.Skipped)
	}

	// An environment without a teammate whose provider has a utility model has none to call.
	env, err := f.st.CreateEnvironment(f.ctx, "empty")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.svc.Call(f.ctx, env.ID, nil, r); !errors.Is(err, ErrNoUtility) {
		t.Fatalf("no utility: %v", err)
	}
}
