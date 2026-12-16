package api

import (
	"context"
	"net/http"
	"slices"

	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/memory"
	"github.com/lukaskoebe/sandbox-studio/internal/memrepo"
)

// registerMemoryRemovals adds the warning about a teammate that removed much of its memory
// (docs/memory.md#many-memories-removed).
func (s *Server) registerMemoryRemovals(api huma.API) {
	tags := []string{"memory"}
	const base = "/api/environments/{env}/memory/removals"

	huma.Register(api, huma.Operation{
		OperationID: "listMemoryRemovals", Method: http.MethodGet, Path: base, Tags: tags,
		Summary: "Teammates that removed many memories",
		Description: "The teammates that took 10 or more facts and pages out of their own memory within a day, or 5 or more when that is a quarter " +
			"of it, and what is still gone, until the user answers. Facts reworded, what Studio tidies and what the user removes don't count.",
	}, func(ctx context.Context, in *envPath) (*struct{ Body []memory.RemovalWarning }, error) {
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		list, err := s.Memory.RemovalWarnings(ctx, in.Env)
		return &struct{ Body []memory.RemovalWarning }{list}, memoryError(err)
	})

	type answerIn struct {
		Env      string `path:"env" doc:"Environment ID"`
		Teammate string `path:"teammate" doc:"Teammate ID"`
		Body     struct {
			Action string  `json:"action" enum:"restore,keep" doc:"restore brings them back, a page as its file was with its facts; keep leaves them removed"`
			IDs    []int64 `json:"ids" minItems:"1" maxItems:"10000" doc:"The removals this answers, as listed"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "answerMemoryRemovals", Method: http.MethodPost, Path: base + "/{teammate}", Tags: tags,
		Summary:       "Bring back what a teammate removed, or leave it removed",
		DefaultStatus: http.StatusNoContent,
	}, func(ctx context.Context, in *answerIn) (*struct{}, error) {
		tm, err := s.Store.Teammate(ctx, in.Env, in.Teammate)
		if err != nil {
			return nil, apiError(err)
		}
		if in.Body.Action == "keep" {
			return nil, memoryError(s.Memory.SettleRemovals(ctx, in.Env, tm.ID, in.Body.IDs))
		}
		w, err := s.Memory.RemovalWarning(ctx, in.Env, tm.ID)
		if err != nil {
			return nil, memoryError(err)
		}
		repo := s.MemRepo
		if repo == nil {
			repo = &memrepo.Service{Store: s.Store, Mem: s.Memory}
		}
		return nil, memoryError(repo.Restore(ctx, tm, slices.DeleteFunc(w.Removed, func(r memory.Removal) bool {
			return !slices.Contains(in.Body.IDs, r.ID)
		})))
	})
}
