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

// The environment's price for a model takes the place of Studio's own in what a call costs, and
// in the usage view; a subscription's model stays capped by calls whatever it says.
func TestCallEnvironmentPrice(t *testing.T) {
	f := newFixture(t)
	f.llm.reply = "ok"
	if err := f.st.SetModelPrices(f.ctx, f.env, []store.ModelPrice{{Model: "claude-haiku-4-5", Input: 2, Output: 10}, {Model: "haiku", Input: 1, Output: 1}}, nil); err != nil {
		t.Fatal(err)
	}
	_, m, err := f.svc.Call(f.ctx, f.env, nil, Request{System: "s", User: "u", MaxTokens: 10})
	if err != nil {
		t.Fatal(err)
	}
	if !m.Priced || m.PriceInPerM != 2 || m.PriceOutPerM != 10 {
		t.Fatalf("model %+v", m)
	}
	u, err := f.svc.usage(f.ctx, f.env)
	if err != nil {
		t.Fatal(err)
	}
	if want := int64(1000*2 + 200*10); u.CostMicros != want {
		t.Fatalf("cost %d, want %d", u.CostMicros, want)
	}
	v, err := f.svc.UsageReport(f.ctx, f.env)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range v.Models {
		switch m.Kind {
		case "anthropic_api":
			if m.PriceInPerM != 2 {
				t.Errorf("the API's model in the usage view: %+v", m)
			}
		case "claude_subscription":
			if m.Priced {
				t.Errorf("a subscription took a price: %+v", m)
			}
		}
	}
	// Another environment's prices are its own.
	other, err := f.st.CreateEnvironment(f.ctx, "other")
	if err != nil {
		t.Fatal(err)
	}
	if m := Priced(f.ctx, f.st, other.ID, UtilityModel{Kind: "anthropic_api", Model: "claude-haiku-4-5", PriceInPerM: 1, Priced: true}); m.PriceInPerM != 1 {
		t.Errorf("another environment's price: %+v", m)
	}
}

// A price far too low (a typo) neither makes calls free nor lifts the day's cap: a call with
// tokens costs at least one micro-dollar, and a priced model is still capped by number.
func TestTinyPriceStillCapped(t *testing.T) {
	m := UtilityModel{Kind: "anthropic_api", Model: "m", PriceInPerM: 0.01, PriceOutPerM: 0.01, Priced: true}
	if c := m.Cost(1, 0); c != 1 {
		t.Errorf("one token at $0.01/M costs %d micro-dollars, want 1", c)
	}
	if c := m.Cost(0, 0); c != 0 {
		t.Errorf("no tokens cost %d", c)
	}
	f := newFixture(t)
	f.svc.Budget = Budget{MaxCostMicros: 1_000_000, MaxCalls: 2}
	for range 2 * pricedCallsFactor {
		if err := f.svc.spend(f.ctx, f.env, 1, 1, 1); err != nil {
			t.Fatal(err)
		}
	}
	if why, _ := f.svc.overBudget(f.ctx, f.env, m, 10); why == "" {
		t.Fatal("a priced model's calls are not capped")
	}
}
