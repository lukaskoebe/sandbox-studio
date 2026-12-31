package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/memory"
	"github.com/lukaskoebe/sandbox-studio/internal/memrepo"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
)

// Where a teammate's memory lives (docs/memory.md, "Memory in the repository"): in the
// database, or in its Studio repository's memory/ files. The move runs a check first, the
// retrieval eval on both, and happens only when recall holds; the way back flips the switch.

// MemoryStorage is where a teammate's memory lives, and the latest check of a move.
type MemoryStorage struct {
	Storage    string               `json:"storage" enum:"database,repository" doc:"Where the memory lives"`
	StudioRepo bool                 `json:"studioRepo" doc:"The teammate's Studio repository is on, which a move needs"`
	LastCheck  *memrepo.CheckResult `json:"lastCheck,omitempty" doc:"The latest check of a move, if any"`
	Stayed     string               `json:"stayed,omitempty" doc:"Why the memory stayed in the database when Studio moved everything into git"`
}

type memoryStorageIn struct {
	Env  string `path:"env" doc:"Environment ID"`
	ID   string `path:"id" doc:"Teammate ID"`
	Body struct {
		Storage string `json:"storage" enum:"database,repository" doc:"repository moves the memory into the repository when the check holds; database is the way back"`
	}
}

// storageError maps memrepo's errors.
func storageError(err error) error {
	var refused *studiorepo.Refused
	switch {
	case errors.Is(err, memrepo.ErrStale), errors.Is(err, memory.ErrExists), errors.Is(err, studiorepo.ErrMoved):
		return huma.Error409Conflict(err.Error())
	case errors.As(err, &refused):
		return huma.Error422UnprocessableEntity(err.Error())
	case errors.Is(err, memrepo.ErrCheckTooLong):
		return huma.Error503ServiceUnavailable(err.Error())
	}
	return memoryError(err)
}

func (s *Server) memoryStorage(ctx context.Context, tm store.Teammate) (MemoryStorage, error) {
	out := MemoryStorage{Storage: tm.MemoryStorage, StudioRepo: tm.StudioRepo}
	if s.MemRepo == nil {
		return out, nil
	}
	if tm.MemoryStorage == store.MemoryInDatabase {
		out.Stayed = s.GitDefault.Stayed(ctx, tm.EnvironmentID, tm.ID)
	}
	last, err := s.MemRepo.LastCheck(ctx, tm)
	out.LastCheck = last
	return out, err
}

func (s *Server) storageTeammate(ctx context.Context, env, id string) (store.Teammate, error) {
	if err := s.checkEnvironment(ctx, env); err != nil {
		return store.Teammate{}, err
	}
	if s.MemRepo == nil || s.Git == nil {
		return store.Teammate{}, huma.Error503ServiceUnavailable("this Studio keeps no Studio repositories")
	}
	tm, err := s.Store.Teammate(ctx, env, id)
	return tm, apiError(err)
}

func (s *Server) registerMemoryStorage(api huma.API) {
	tags := []string{"teammates"}
	base := "/api/environments/{env}/teammates/{id}/memory/storage"

	huma.Register(api, huma.Operation{
		OperationID: "getTeammateMemoryStorage", Method: http.MethodGet, Path: base, Tags: tags,
		Summary:     "Where a teammate's memory lives",
		Description: "In the database or in the teammate's Studio repository, and the latest check of a move into the repository.",
	}, func(ctx context.Context, in *teammatePath) (*struct{ Body MemoryStorage }, error) {
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		tm, err := s.Store.Teammate(ctx, in.Env, in.ID)
		if err != nil {
			return nil, apiError(err)
		}
		out, err := s.memoryStorage(ctx, tm)
		return &struct{ Body MemoryStorage }{out}, apiError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "checkTeammateMemoryStorage", Method: http.MethodPost, Path: base + "/check", Tags: tags,
		Summary: "Check a move of a teammate's memory into its repository",
		Description: "Writes the teammate's memory as the files of its repository's memory/ in a scratch index, without committing, and runs " +
			"the retrieval eval on the database and on the files: queries made from its own facts and pages. Recall holds when the files' " +
			"recall@5 is at most 1 point and their MRR at most 2 points under the database's, and nothing else is in the way. 503 when it runs " +
			"for more than 5 minutes, as with the embedding model on a busy host.",
	}, func(ctx context.Context, in *teammatePath) (*struct{ Body memrepo.CheckResult }, error) {
		tm, err := s.storageTeammate(ctx, in.Env, in.ID)
		if err != nil {
			return nil, err
		}
		res, err := s.MemRepo.Check(ctx, tm)
		if err != nil {
			return nil, storageError(err)
		}
		return &struct{ Body memrepo.CheckResult }{res}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "setTeammateMemoryStorage", Method: http.MethodPut, Path: base, Tags: tags,
		Summary: "Move a teammate's memory into its repository, or back",
		Description: "repository runs the check again and, when recall holds, commits the memory as files (by Studio), sets the database rows " +
			"aside as they are and reads the files into the index; 409 when it doesn't hold. database is the way back: the rows set aside " +
			"are the memory again, as they were at the move, and the files stay in the repository. Asking for where it is already changes nothing.",
	}, func(ctx context.Context, in *memoryStorageIn) (*struct{ Body MemoryStorage }, error) {
		tm, err := s.storageTeammate(ctx, in.Env, in.ID)
		if err != nil {
			return nil, err
		}
		switch in.Body.Storage {
		case store.MemoryInRepository:
			res, err := s.MemRepo.Move(ctx, tm)
			if errors.Is(err, memrepo.ErrDoesNotHold) {
				msg := fmt.Sprintf("%s: recall@5 %.3f in the files against %.3f in the database, MRR %.3f against %.3f",
					err, res.InFiles.RecallAt5, res.Database.RecallAt5, res.InFiles.MRR, res.Database.MRR)
				if len(res.Problems) > 0 {
					msg = err.Error() + ": " + res.Problems[0]
				}
				return nil, huma.Error409Conflict(msg)
			}
			if err != nil {
				return nil, storageError(err)
			}
		case store.MemoryInDatabase:
			if err := s.MemRepo.MoveBack(ctx, tm); err != nil {
				return nil, storageError(err)
			}
		}
		if tm, err = s.Store.Teammate(ctx, in.Env, in.ID); err != nil {
			return nil, apiError(err)
		}
		s.publishTeammates(in.Env)
		out, err := s.memoryStorage(ctx, tm)
		return &struct{ Body MemoryStorage }{out}, apiError(err)
	})
}
