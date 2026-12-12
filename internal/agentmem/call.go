package agentmem

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// ErrOverBudget means a call would go past the day's budget of the utility model.
var ErrOverBudget = errors.New("over the utility model's daily budget")

// Call makes one call to the utility model of an environment's shared work (EnvironmentUtility)
// for something other than memory, such as the sentence of an MCP tool's calls
// (docs/mcp.md#a-sentence-per-call). It is held to the same daily budget as extraction and
// consolidation, and counted there. utility makes the client; s.Utility, else DefaultUtility,
// when nil. It returns ErrNoUtility when no teammate's provider has a utility model, and an
// error wrapping ErrOverBudget past the day's budget; neither makes a call.
func (s *Service) Call(ctx context.Context, env string, utility func(store.Provider, string) (LLM, UtilityModel, error), r Request) (Response, UtilityModel, error) {
	p, ok, err := EnvironmentUtility(ctx, s.Store, env)
	if err != nil {
		return Response{}, UtilityModel{}, err
	}
	if !ok {
		return Response{}, UtilityModel{}, ErrNoUtility
	}
	m, _ := UtilityFor(p)
	m = Priced(ctx, s.Store, env, m)
	estIn := (len(r.System) + len(r.User)) / 3
	if reason, err := s.overBudget(ctx, env, m, estIn); err != nil {
		return Response{}, m, err
	} else if reason != "" {
		s.countSkip(ctx, env)
		return Response{}, m, fmt.Errorf("%w: %s", ErrOverBudget, reason)
	}
	key := ""
	if p.SecretID != "" {
		if key, err = s.Keys.Value(ctx, env, p.SecretID); err != nil {
			return Response{}, m, errors.New("reading the provider key failed") // never the key or its error text
		}
	}
	if utility == nil {
		utility = s.Utility
	}
	if utility == nil {
		utility = DefaultUtility
	}
	llm, m, err := utility(p, key)
	if err != nil {
		return Response{}, m, err
	}
	m = Priced(ctx, s.Store, env, m)
	resp, err := llm.Complete(ctx, r)
	if errors.Is(err, ErrLowMemory) {
		return resp, m, err // no call was made
	}
	in, out := resp.InputTokens, resp.OutputTokens
	if in == 0 && out == 0 { // no usage reported: charge the estimate
		in, out = estIn, len(resp.Text)/3
	}
	if uerr := s.spend(context.WithoutCancel(ctx), env, in, out, m.cost(in, out)); uerr != nil {
		s.Log.Warn("recording a utility call's usage failed", "err", uerr)
	}
	if err != nil {
		if key != "" {
			err = errors.New(strings.ReplaceAll(err.Error(), key, "[key]"))
		}
		return resp, m, err
	}
	return resp, m, nil
}
