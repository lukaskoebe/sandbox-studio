package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/memory"
)

// memoryError maps memory's validation errors to 422 and everything else like apiError.
func memoryError(err error) error {
	if errors.Is(err, memory.ErrInvalid) || errors.Is(err, memory.ErrCoreBudget) {
		return huma.Error422UnprocessableEntity(err.Error())
	}
	return apiError(err)
}

type memoryPath struct {
	Env string `path:"env" doc:"Environment ID"`
	ID  string `path:"id"`
}

// registerMemory adds the memory endpoints (docs/memory.md). Everything written here comes from
// the user, so it is stored with tier user and no author teammate.
func (s *Server) registerMemory(api huma.API) {
	s.registerMemoryRemovals(api)
	tags := []string{"memory"}
	base := "/api/environments/{env}/memory"

	huma.Register(api, huma.Operation{
		OperationID: "listMemoryScopes", Method: http.MethodGet, Path: base + "/scopes", Tags: tags,
		Description: "The shared scope, always first, and every teammate scope that holds facts or pages.",
	}, func(ctx context.Context, in *envPath) (*struct{ Body []memory.Scope }, error) {
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		list, err := s.Memory.Scopes(ctx, in.Env)
		return &struct{ Body []memory.Scope }{list}, memoryError(err)
	})

	// --- facts

	type listFactsIn struct {
		Env    string `path:"env" doc:"Environment ID"`
		Scope  string `query:"scope" doc:"shared or teammate:<id>; empty lists every scope"`
		Status string `query:"status" doc:"active, superseded, disputed or retracted; empty lists every status"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "listMemoryFacts", Method: http.MethodGet, Path: base + "/facts", Tags: tags,
	}, func(ctx context.Context, in *listFactsIn) (*struct{ Body []memory.Fact }, error) {
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		list, err := s.Memory.Facts(ctx, in.Env, memory.FactFilter{Scope: in.Scope, Status: in.Status})
		return &struct{ Body []memory.Fact }{list}, memoryError(err)
	})

	type factIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		Body memory.FactInput
	}
	huma.Register(api, huma.Operation{
		OperationID: "createMemoryFact", Method: http.MethodPost, Path: base + "/facts", Tags: tags,
		DefaultStatus: http.StatusCreated,
	}, func(ctx context.Context, in *factIn) (*struct{ Body memory.Fact }, error) {
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		f, err := s.Memory.CreateFact(ctx, in.Env, in.Body, memory.UserOrigin)
		return &struct{ Body memory.Fact }{f}, memoryError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "getMemoryFact", Method: http.MethodGet, Path: base + "/facts/{id}", Tags: tags,
	}, func(ctx context.Context, in *memoryPath) (*struct{ Body memory.Fact }, error) {
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		f, err := s.Memory.Fact(ctx, in.Env, in.ID)
		return &struct{ Body memory.Fact }{f}, memoryError(err)
	})

	type updateFactIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		ID   string `path:"id"`
		Body memory.FactInput
	}
	huma.Register(api, huma.Operation{
		OperationID: "updateMemoryFact", Method: http.MethodPut, Path: base + "/facts/{id}", Tags: tags,
		Description: "The scope is fixed at creation and ignored here. An edit makes the fact tier user.",
	}, func(ctx context.Context, in *updateFactIn) (*struct{ Body memory.Fact }, error) {
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		f, err := s.Memory.UpdateFact(ctx, in.Env, in.ID, in.Body, memory.UserOrigin)
		return &struct{ Body memory.Fact }{f}, memoryError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "retractMemoryFact", Method: http.MethodPost, Path: base + "/facts/{id}/retract", Tags: tags,
		Description: "Marks the fact retracted: it stays for the record but is never recalled.",
	}, func(ctx context.Context, in *memoryPath) (*struct{ Body memory.Fact }, error) {
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		f, err := s.Memory.SetFactStatus(ctx, in.Env, in.ID, memory.StatusRetracted)
		return &struct{ Body memory.Fact }{f}, memoryError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "deleteMemoryFact", Method: http.MethodDelete, Path: base + "/facts/{id}", Tags: tags,
		DefaultStatus: http.StatusNoContent,
	}, func(ctx context.Context, in *memoryPath) (*struct{}, error) {
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		return nil, memoryError(s.Memory.DeleteFact(ctx, in.Env, in.ID))
	})

	// --- pages

	type listPagesIn struct {
		Env   string `path:"env" doc:"Environment ID"`
		Scope string `query:"scope" doc:"shared or teammate:<id>; empty lists every scope"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "listMemoryPages", Method: http.MethodGet, Path: base + "/pages", Tags: tags,
		Description: "Pages without their timelines, with how many facts each records and how many pages and facts link to it; core (always-load) pages first.",
	}, func(ctx context.Context, in *listPagesIn) (*struct{ Body []memory.Page }, error) {
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		list, err := s.Memory.Pages(ctx, in.Env, in.Scope)
		if err == nil {
			err = s.Memory.AddCounts(ctx, in.Env, in.Scope, list)
		}
		return &struct{ Body []memory.Page }{list}, memoryError(err)
	})

	type scopeIn struct {
		Env   string `path:"env" doc:"Environment ID"`
		Scope string `query:"scope" required:"true" doc:"shared or teammate:<id>"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "getMemoryIndex", Method: http.MethodGet, Path: base + "/index", Tags: tags,
		Description: "The catalog of a scope's pages as markdown, grouped by kind: one line per page with its [[slug]], title and first sentence. Generated, never stored.",
	}, func(ctx context.Context, in *scopeIn) (*struct {
		Body struct {
			Markdown string `json:"markdown"`
		}
	}, error) {
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		out := &struct {
			Body struct {
				Markdown string `json:"markdown"`
			}
		}{}
		var err error
		out.Body.Markdown, err = s.Memory.Index(ctx, in.Env, in.Scope)
		return out, memoryError(err)
	})
	huma.Register(api, huma.Operation{
		OperationID: "lintMemory", Method: http.MethodGet, Path: base + "/lint", Tags: tags,
		Description: "What in a scope wants tidying: links to pages that don't exist, pages nothing links to that are untouched for 30 days, and entities with 3 or more active facts and no page. Changes nothing.",
	}, func(ctx context.Context, in *scopeIn) (*struct{ Body []memory.LintFinding }, error) {
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		list, err := s.Memory.Lint(ctx, in.Env, in.Scope)
		return &struct{ Body []memory.LintFinding }{list}, memoryError(err)
	})

	type pageIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		Body memory.PageInput
	}
	huma.Register(api, huma.Operation{
		OperationID: "createMemoryPage", Method: http.MethodPost, Path: base + "/pages", Tags: tags,
		DefaultStatus: http.StatusCreated,
		Description:   "Always-load pages of one scope share a budget of 4000 characters; exceeding it is a 422.",
	}, func(ctx context.Context, in *pageIn) (*struct{ Body memory.Page }, error) {
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		p, err := s.Memory.CreatePage(ctx, in.Env, in.Body, memory.UserOrigin)
		return &struct{ Body memory.Page }{p}, memoryError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "getMemoryPage", Method: http.MethodGet, Path: base + "/pages/{id}", Tags: tags,
	}, func(ctx context.Context, in *memoryPath) (*struct{ Body memory.Page }, error) {
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		p, err := s.Memory.Page(ctx, in.Env, in.ID)
		return &struct{ Body memory.Page }{p}, memoryError(err)
	})

	type updatePageIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		ID   string `path:"id"`
		Body memory.PageInput
	}
	huma.Register(api, huma.Operation{
		OperationID: "updateMemoryPage", Method: http.MethodPut, Path: base + "/pages/{id}", Tags: tags,
		Description: "Rewrites the compiled truth; scope and slug are fixed at creation. The timeline is append-only.",
	}, func(ctx context.Context, in *updatePageIn) (*struct{ Body memory.Page }, error) {
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		p, err := s.Memory.UpdatePage(ctx, in.Env, in.ID, in.Body, memory.UserOrigin)
		return &struct{ Body memory.Page }{p}, memoryError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "deleteMemoryPage", Method: http.MethodDelete, Path: base + "/pages/{id}", Tags: tags,
		DefaultStatus: http.StatusNoContent,
	}, func(ctx context.Context, in *memoryPath) (*struct{}, error) {
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		return nil, memoryError(s.Memory.DeletePage(ctx, in.Env, in.ID))
	})

	type timelineIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		ID   string `path:"id" doc:"Page ID"`
		Body memory.TimelineInput
	}
	huma.Register(api, huma.Operation{
		OperationID: "appendMemoryTimeline", Method: http.MethodPost, Path: base + "/pages/{id}/timeline", Tags: tags,
		DefaultStatus: http.StatusCreated,
	}, func(ctx context.Context, in *timelineIn) (*struct{ Body memory.TimelineEntry }, error) {
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		e, err := s.Memory.AppendTimeline(ctx, in.Env, in.ID, in.Body, memory.UserOrigin)
		return &struct{ Body memory.TimelineEntry }{e}, memoryError(err)
	})

	// --- search and conflicts

	type searchIn struct {
		Env               string `path:"env" doc:"Environment ID"`
		Q                 string `query:"q" required:"true" minLength:"1" maxLength:"500"`
		Teammate          string `query:"teammate" doc:"Searches this teammate's private scope plus shared; empty searches shared only"`
		IncludeSuperseded bool   `query:"includeSuperseded" doc:"Also return superseded and expired facts, marked as such"`
		Limit             int    `query:"limit" minimum:"0" maximum:"50" doc:"Defaults to 10"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "searchMemory", Method: http.MethodGet, Path: base + "/search", Tags: tags,
		Description: "Hybrid search: BM25 and vector similarity fused by reciprocal rank, boosted by trust tier and recency. Each hit says why it ranked where it did.",
	}, func(ctx context.Context, in *searchIn) (*struct{ Body []memory.Hit }, error) {
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		hits, err := s.Memory.Search(ctx, in.Env, memory.SearchRequest{Query: in.Q, Teammate: in.Teammate, IncludeSuperseded: in.IncludeSuperseded, Limit: in.Limit})
		return &struct{ Body []memory.Hit }{hits}, memoryError(err)
	})

	type listConflictsIn struct {
		Env   string `path:"env" doc:"Environment ID"`
		Scope string `query:"scope" doc:"Conflicts touching this scope; empty lists all"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "listMemoryConflicts", Method: http.MethodGet, Path: base + "/conflicts", Tags: tags,
		Description: "Open conflicts first.",
	}, func(ctx context.Context, in *listConflictsIn) (*struct{ Body []memory.Conflict }, error) {
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		list, err := s.Memory.Conflicts(ctx, in.Env, in.Scope)
		return &struct{ Body []memory.Conflict }{list}, memoryError(err)
	})

	type resolveIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		ID   string `path:"id" doc:"Conflict ID"`
		Body memory.ConflictResolution
	}
	huma.Register(api, huma.Operation{
		OperationID: "resolveMemoryConflict", Method: http.MethodPost, Path: base + "/conflicts/{id}/resolve", Tags: tags,
		Description: "Applies the decision to both facts, which changes recall, and closes the conflict's approval.",
	}, func(ctx context.Context, in *resolveIn) (*struct{ Body memory.Conflict }, error) {
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		var c memory.Conflict
		var err error
		if s.AgentMem != nil {
			c, err = s.AgentMem.ResolveConflict(ctx, in.Env, in.ID, in.Body)
		} else {
			c, err = s.Memory.ResolveConflict(ctx, in.Env, in.ID, in.Body)
		}
		return &struct{ Body memory.Conflict }{c}, memoryError(err)
	})

	type exportIn struct {
		Env   string `path:"env" doc:"Environment ID"`
		Scope string `query:"scope" doc:"shared or teammate:<id>"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "exportMemory", Method: http.MethodGet, Path: base + "/export", Tags: tags,
		Description: "One scope as a markdown file: its pages and active facts, with front matter. Importing the file into a scope reads it back.",
	}, func(ctx context.Context, in *exportIn) (*struct{ Body MemoryExportView }, error) {
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		md, err := s.Memory.Export(ctx, in.Env, in.Scope, time.Now())
		if err != nil {
			return nil, memoryError(err)
		}
		name := "memory-" + strings.ReplaceAll(in.Scope, ":", "-") + "-" + time.Now().Format(time.DateOnly) + ".md"
		return &struct{ Body MemoryExportView }{MemoryExportView{Filename: name, Markdown: md}}, nil
	})

	type importIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		Body struct {
			Scope    string `json:"scope" doc:"shared or teammate:<id>; the file must be for this scope"`
			Markdown string `json:"markdown" maxLength:"2097152" doc:"A file made by export, at most 2 MiB"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "importMemory", Method: http.MethodPost, Path: base + "/import", Tags: tags,
		MaxBodyBytes: 4 << 20,
		Description:  "Imports a file made by export into a scope. The file is checked in full first. Pages and facts the scope has already are skipped; the rest is stored with tier document.",
	}, func(ctx context.Context, in *importIn) (*struct{ Body memory.ImportResult }, error) {
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		res, err := s.Memory.Import(ctx, in.Env, in.Body.Scope, in.Body.Markdown)
		return &struct{ Body memory.ImportResult }{res}, memoryError(err)
	})
}

// MemoryExportView is one scope exported as a markdown file.
type MemoryExportView struct {
	Filename string `json:"filename"`
	Markdown string `json:"markdown"`
}
