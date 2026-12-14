package api

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/tasks"
	"github.com/lukaskoebe/sandbox-studio/internal/teammates"
)

// tasks is the task service the API uses. It holds no state of its own, so each request gets one.
func (s *Server) tasks() *tasks.Service {
	t := &tasks.Service{Store: s.Store, Bus: s.Bus, Log: s.Log}
	if s.SettingsRepo != nil {
		t.Repo = s.SettingsRepo
	}
	return t
}

// TaskRunner starts runs of scheduled tasks: the heartbeat service.
type TaskRunner interface {
	RunNow(ctx context.Context, envID, teammateID, taskID string) (store.TaskRun, error)
}

// registerTasks adds a teammate's task list, its tasks' schedules and runs, and its heartbeat
// schedule and log (docs/teammates.md).
func (s *Server) registerTasks(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "listTeammateTasks", Method: http.MethodGet, Path: "/api/environments/{env}/teammates/{id}/tasks", Tags: []string{"teammates"},
		Description: "The teammate's tasks: the ones not done first, then oldest first.",
	}, func(ctx context.Context, in *teammatePath) (*struct{ Body []store.Task }, error) {
		if _, err := s.Store.Teammate(ctx, in.Env, in.ID); err != nil {
			return nil, apiError(err)
		}
		list, err := s.tasks().List(ctx, in.Env, in.ID)
		return &struct{ Body []store.Task }{list}, apiError(err)
	})

	type createTaskIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		ID   string `path:"id" doc:"Teammate ID"`
		Body tasks.TaskInput
	}
	huma.Register(api, huma.Operation{
		OperationID: "createTeammateTask", Method: http.MethodPost, Path: "/api/environments/{env}/teammates/{id}/tasks", Tags: []string{"teammates"},
		DefaultStatus: http.StatusCreated,
		Description: "Adds a task to the teammate's list, created by the user. A new task is open; its status is not read. " +
			"A schedule runs it at its times in the task's thread (runChatId), or a chat each for thread new, in the sandbox sandboxId or the teammate's latest.",
	}, func(ctx context.Context, in *createTaskIn) (*struct{ Body store.Task }, error) {
		if _, err := s.Store.Teammate(ctx, in.Env, in.ID); err != nil {
			return nil, apiError(err)
		}
		t, err := s.tasks().Create(ctx, in.Env, in.ID, store.TaskByUser, in.Body)
		return &struct{ Body store.Task }{t}, apiError(err)
	})

	type updateTaskIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		ID   string `path:"id" doc:"Teammate ID"`
		Task string `path:"task" doc:"Task ID"`
		Body tasks.TaskInput
		// RawBody tells the fields the request sent from the ones it left out.
		RawBody []byte
	}
	huma.Register(api, huma.Operation{
		OperationID: "updateTeammateTask", Method: http.MethodPut, Path: "/api/environments/{env}/teammates/{id}/tasks/{task}", Tags: []string{"teammates"},
		Description: "Changes the task's title, details, due day, status, schedule and sandbox. A field the request leaves out stays as it is, " +
			"and so do a schedule's until, runs and quiet; removeSchedule takes the schedule away. " +
			"Status done marks the task finished, and ends a repeating schedule.",
	}, func(ctx context.Context, in *updateTaskIn) (*struct{ Body store.Task }, error) {
		old, err := s.Store.Task(ctx, in.Env, in.Task)
		if err == nil && old.TeammateID != in.ID {
			err = store.ErrNotFound
		}
		if err != nil {
			return nil, apiError(err)
		}
		var sent map[string]json.RawMessage
		if err := json.Unmarshal(in.RawBody, &sent); err != nil {
			return nil, huma.Error400BadRequest("the body is not a JSON object")
		}
		t, err := s.tasks().Update(ctx, in.Env, in.ID, in.Task, tasks.Merge(old, in.Body, sent))
		return &struct{ Body store.Task }{t}, apiError(err)
	})

	type taskPath struct {
		Env  string `path:"env" doc:"Environment ID"`
		ID   string `path:"id" doc:"Teammate ID"`
		Task string `path:"task" doc:"Task ID"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "runTeammateTask", Method: http.MethodPost, Path: "/api/environments/{env}/teammates/{id}/tasks/{task}/run", Tags: []string{"teammates"},
		DefaultStatus: http.StatusCreated,
		Description: "Starts a run of the task now, in its thread, as its schedule would. It makes the same checks but doesn't wait: " +
			"a run that can't start now, such as while a turn runs in the sandbox, is a 409 that says why. The schedule's next run stays.",
	}, func(ctx context.Context, in *taskPath) (*struct{ Body store.TaskRun }, error) {
		if s.TaskRuns == nil {
			return nil, huma.Error503ServiceUnavailable("scheduled runs are not available")
		}
		// The run goes on if the request ends while its sandbox starts.
		run, err := s.TaskRuns.RunNow(context.WithoutCancel(ctx), in.Env, in.ID, in.Task)
		return &struct{ Body store.TaskRun }{run}, apiError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "listTaskRuns", Method: http.MethodGet, Path: "/api/environments/{env}/teammates/{id}/tasks/{task}/runs", Tags: []string{"teammates"},
		Description: "The task's logged runs, newest first, at most 100: started or done with their chat, skipped with why, or missed.",
	}, func(ctx context.Context, in *taskPath) (*struct{ Body []store.TaskRun }, error) {
		t, err := s.Store.Task(ctx, in.Env, in.Task)
		if err == nil && t.TeammateID != in.ID {
			err = store.ErrNotFound
		}
		if err != nil {
			return nil, apiError(err)
		}
		list, err := s.Store.TaskRuns(ctx, in.Env, in.Task, 100)
		return &struct{ Body []store.TaskRun }{list}, apiError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "listTeammateTaskRuns", Method: http.MethodGet, Path: "/api/environments/{env}/teammates/{id}/task-runs", Tags: []string{"teammates"},
		Description: "The logged runs of all the teammate's scheduled tasks, newest first, at most 20, for its activity.",
	}, func(ctx context.Context, in *teammatePath) (*struct{ Body []store.TaskRun }, error) {
		list, err := s.Store.TeammateTaskRuns(ctx, in.Env, in.ID, 20)
		return &struct{ Body []store.TaskRun }{list}, apiError(err)
	})

	type heartbeatIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		ID   string `path:"id" doc:"Teammate ID"`
		Body store.Heartbeat
	}
	huma.Register(api, huma.Operation{
		OperationID: "setTeammateHeartbeat", Method: http.MethodPut, Path: "/api/environments/{env}/teammates/{id}/heartbeat", Tags: []string{"teammates"},
		Description: "Turns the teammate's check-ins on, or changes their schedule: every everyHours hours while the local hour is in " +
			"[fromHour, toHour). A check-in gives the teammate a chat turn in its latest sandbox when it has open tasks: in its check-in " +
			"thread (thread same, the default) or a chat of its own (thread new); quiet check-ins are news only when they changed something.",
	}, func(ctx context.Context, in *heartbeatIn) (*struct{ Body store.Teammate }, error) {
		if err := teammates.CheckHeartbeat(in.Body); err != nil {
			return nil, apiError(err)
		}
		tm, err := s.Store.Teammate(ctx, in.Env, in.ID)
		if err != nil {
			return nil, apiError(err)
		}
		if err := teammates.CheckRunModel(tm, in.Body.Model); err != nil {
			return nil, apiError(err)
		}
		var p store.Teammate
		if err := s.settingsEdit(ctx, in.Env, []string{in.ID}, func(ctx context.Context) error {
			var err error
			p, err = s.Store.SetHeartbeat(ctx, in.Env, in.ID, &in.Body)
			return err
		}); err != nil {
			return nil, apiError(err)
		}
		s.publishTeammates(in.Env)
		return &struct{ Body store.Teammate }{p}, nil
	})

	type alwaysApproveIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		ID   string `path:"id" doc:"Teammate ID"`
		Body struct {
			On bool `json:"on" doc:"The teammate's changes to the title and brief of your tasks land without asking you"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "setTeammateAlwaysApproveTasks", Method: http.MethodPut, Path: "/api/environments/{env}/teammates/{id}/tasks/always-approve", Tags: []string{"teammates"},
		Description: "Sets whether, where its settings live in its Studio repository, the teammate's pushes that change the title or brief of a task you made " +
			"land on main without a proposal (docs/design/studio-repository.md#the-users-tasks). Each such change is still recorded, as an approved " +
			"proposal in the activity. Off, the default: each is a proposal you approve. teammate.yaml carries it, as tasks: always-approve:, " +
			"a gated setting the teammate can't change itself.",
	}, func(ctx context.Context, in *alwaysApproveIn) (*struct{ Body store.Teammate }, error) {
		t, err := s.setAlwaysApproveTasks(ctx, in.Env, in.ID, in.Body.On)
		if err != nil {
			return nil, apiError(err)
		}
		return &struct{ Body store.Teammate }{t}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "clearTeammateHeartbeat", Method: http.MethodDelete, Path: "/api/environments/{env}/teammates/{id}/heartbeat", Tags: []string{"teammates"},
		DefaultStatus: http.StatusNoContent,
		Description:   "Turns the teammate's check-ins off. The schedule's window is kept for the next time.",
	}, func(ctx context.Context, in *teammatePath) (*struct{}, error) {
		if err := s.settingsEdit(ctx, in.Env, []string{in.ID}, func(ctx context.Context) error {
			_, err := s.Store.SetHeartbeat(ctx, in.Env, in.ID, nil)
			return err
		}); err != nil {
			return nil, apiError(err)
		}
		s.publishTeammates(in.Env)
		return nil, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "listHeartbeats", Method: http.MethodGet, Path: "/api/environments/{env}/teammates/{id}/heartbeats", Tags: []string{"teammates"},
		Description: "The teammate's logged check-ins, newest first: the ones that went into a chat (started or queued), and the ones skipped with why.",
	}, func(ctx context.Context, in *teammatePath) (*struct{ Body []store.Beat }, error) {
		list, err := s.Store.Beats(ctx, in.Env, in.ID, 20)
		return &struct{ Body []store.Beat }{list}, apiError(err)
	})
}

// setAlwaysApproveTasks turns the teammate's Always approve for changes to the user's tasks on
// or off, as the user: into teammate.yaml where its settings live in its repository.
func (s *Server) setAlwaysApproveTasks(ctx context.Context, env, id string, on bool) (store.Teammate, error) {
	if err := s.checkEnvironment(ctx, env); err != nil {
		return store.Teammate{}, err
	}
	var t store.Teammate
	if err := s.settingsEdit(ctx, env, []string{id}, func(ctx context.Context) error {
		var err error
		t, err = s.Store.SetTeammateAlwaysApproveTasks(ctx, env, id, on)
		return err
	}); err != nil {
		return store.Teammate{}, err
	}
	s.publishTeammates(env)
	return t, nil
}
