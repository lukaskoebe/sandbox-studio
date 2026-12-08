package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/budget"
)

// registerTurns adds a teammate's turn budget: the turns a day its agent may start without the
// user, and today's (docs/teammates.md#turns-of-the-day).
func (s *Server) registerTurns(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "getTeammateTurns", Method: http.MethodGet, Path: "/api/environments/{env}/teammates/{id}/turns", Tags: []string{"teammates"},
		Description: "The teammate's turn budget and its turns of today: the ones its agent started without the user, from schedules, " +
			"reminders, watches, jobs and its own background work, by kind, and the card that asks the user for more while one does.",
	}, func(ctx context.Context, in *teammatePath) (*struct{ Body budget.TurnBudget }, error) {
		if s.Budget == nil {
			return nil, huma.Error503ServiceUnavailable("turn budgets are not available")
		}
		u, err := s.Budget.Usage(ctx, in.Env, in.ID)
		return &struct{ Body budget.TurnBudget }{u}, apiError(err)
	})

	type setTurnsIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		ID   string `path:"id" doc:"Teammate ID"`
		Body struct {
			PerDay int `json:"perDay" minimum:"0" maximum:"1000" doc:"Turns a day the teammate's agent may start without you; 0 for no limit"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "setTeammateTurns", Method: http.MethodPut, Path: "/api/environments/{env}/teammates/{id}/turns", Tags: []string{"teammates"},
		Description: "Sets the teammate's turn budget: the turns a day its agent may start without the user, 0 for no limit. Past it, " +
			"a turn waits for a card that asks for more. A waiting card the new budget covers closes.",
	}, func(ctx context.Context, in *setTurnsIn) (*struct{ Body budget.TurnBudget }, error) {
		if s.Budget == nil {
			return nil, huma.Error503ServiceUnavailable("turn budgets are not available")
		}
		u, err := s.Budget.SetPerDay(ctx, in.Env, in.ID, in.Body.PerDay)
		if errors.Is(err, budget.ErrInvalid) {
			return nil, huma.Error422UnprocessableEntity(err.Error())
		}
		return &struct{ Body budget.TurnBudget }{u}, apiError(err)
	})
}

// spend counts a turn of kind that a computer's agent is about to start without the user
// against its teammate's budget (internal/budget). Past it, the error says why the turn
// doesn't start: it waits for a card, or the user said not today.
func (s *Server) spend(ctx context.Context, envID, sandboxID, kind string) error {
	if s.Budget == nil {
		return nil
	}
	sb, err := s.Store.Sandbox(ctx, envID, sandboxID)
	if err != nil {
		return err
	}
	v, err := s.Budget.Spend(ctx, sb, kind)
	if err != nil {
		return err
	}
	if !v.OK {
		return errors.New(v.Reason)
	}
	return nil
}
