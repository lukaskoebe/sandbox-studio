package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/budget"
	"github.com/lukaskoebe/sandbox-studio/internal/chat"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/jobs"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// JobMessenger writes the news of a job that exited into the chat that started it, as an MCP
// watch's news goes: after the turn that runs, starting the computer if it is off.
func (s *Server) JobMessenger() jobs.Messenger { return jobMessenger{leadMessenger{s}} }

type jobMessenger struct{ lead leadMessenger }

func (m jobMessenger) SendJobNews(ctx context.Context, env, chatID, text string, from chat.FromJob, steer bool) error {
	chats, err := m.lead.s.chats()
	if err != nil {
		return err
	}
	c, err := m.lead.s.Store.Chat(ctx, env, chatID)
	if err != nil {
		return err
	}
	if c.State == store.ChatTerminal {
		return errors.New("the thread runs in a terminal, so Studio can't write in it")
	}
	p := chat.Prompt{Text: text, Job: &from}
	if steer {
		// Into the turn that runs, which it neither starts nor counts as one. Where none runs
		// that takes it, it goes as any news does.
		ok, err := chats.SteerRunning(ctx, env, chatID, p)
		if ok {
			return nil
		}
		if err != nil {
			m.lead.s.Log.Warn("jobs: steering a job's news into its chat", "chat", chatID, "err", err)
		}
	}
	// The news starts a turn without the user: it counts toward the teammate's turns of the
	// day, and past them goes to Home instead, as a watch's does.
	if err := m.lead.s.spend(ctx, env, c.SandboxID, c.ID, budget.Job); err != nil {
		return err
	}
	if err := m.lead.ready(ctx, env, c.SandboxID); err != nil {
		return err
	}
	launch, err := m.lead.s.chatLaunchFor(ctx, env, chatID)
	if err != nil {
		return err
	}
	_, _, err = chats.Enqueue(ctx, env, chatID, launch, p, nil)
	return err
}

func (s *Server) jobService() (*jobs.Service, error) {
	if s.Jobs == nil {
		return nil, huma.Error503ServiceUnavailable("jobs are not available")
	}
	return s.Jobs, nil
}

// jobError is an error of the jobs service as the API answers it: what the agent would read
// is a conflict with the computer's state.
func jobError(err error) error {
	if integrations.IsToolError(err) {
		return huma.Error409Conflict(err.Error())
	}
	return apiError(err)
}

// JobView is a job with the chat that started it.
type JobView struct {
	store.Job
	ChatTitle string `json:"chatTitle,omitempty" doc:"The title of the chat that started it"`
	Log       string `json:"log" doc:"Its log file in the computer"`
}

// ChatBackground is a chat's background work.
type ChatBackground struct {
	Jobs  []JobView          `json:"jobs" doc:"The chat's jobs: running ones, oldest first, then the ones that ended in the last hour"`
	Tasks []chat.HarnessTask `json:"tasks" doc:"The background tasks the chat's harness reports itself, while its agent runs; they end with it"`
	// Running counts the running jobs and the tasks: the strip above the composer.
	Running int `json:"running"`
}

// JobLogView is a piece of a job's output.
type JobLogView struct {
	agentproto.JobLog
	Job JobView `json:"job"`
}

func (s *Server) jobViews(ctx context.Context, env string, list []store.Job) []JobView {
	titles := map[string]string{}
	out := make([]JobView, 0, len(list))
	for _, j := range list {
		v := JobView{Job: j, Log: agentproto.JobLogFile(j.Name)}
		if j.ChatID != "" {
			t, ok := titles[j.ChatID]
			if !ok {
				if c, err := s.Store.Chat(ctx, env, j.ChatID); err == nil {
					t = c.Title
				}
				titles[j.ChatID] = t
			}
			v.ChatTitle = t
		}
		out = append(out, v)
	}
	return out
}

// registerJobs adds jobs (docs/agent-cli.md#jobs) and a chat's background work: the strip
// above a chat's composer, the list on a computer's Details, a job's log and its Stop.
func (s *Server) registerJobs(api huma.API) {
	tags := []string{"jobs"}
	huma.Register(api, huma.Operation{
		OperationID: "getChatBackground", Method: http.MethodGet, Path: "/api/environments/{env}/chats/{chat}/background", Tags: tags,
		Description: "The chat's background work: the jobs its agent started with `studio job start`, and the background tasks its " +
			"harness reports, such as Claude Code's background commands. Jobs events name the chat when it changes.",
	}, func(ctx context.Context, in *chatPath) (*struct{ Body ChatBackground }, error) {
		svc, err := s.jobService()
		if err != nil {
			return nil, err
		}
		c, err := s.Store.Chat(ctx, in.Env, in.Chat)
		if err != nil {
			return nil, apiError(err)
		}
		var tasks jobs.Tasks
		if s.Chats != nil {
			tasks = s.Chats
		}
		w, err := svc.ChatWork(ctx, c, tasks)
		if err != nil {
			return nil, apiError(err)
		}
		out := ChatBackground{Jobs: s.jobViews(ctx, in.Env, w.Jobs), Tasks: w.Tasks, Running: len(w.Tasks)}
		for _, j := range w.Jobs {
			if j.Running() || j.Waits == store.JobWaitsRetry {
				out.Running++
			}
		}
		return &struct{ Body ChatBackground }{out}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "endChatBackground", Method: http.MethodPost, Path: "/api/environments/{env}/chats/{chat}/background/end", Tags: tags,
		DefaultStatus: http.StatusNoContent,
		Description: "Ends the background work of the chat's harness: shuts its agent down, which no turn may be running on, so its " +
			"background tasks end with it and its slot on the computer is free. The next message starts it again. The chat's " +
			"jobs run on: they have a Stop of their own. 409 while a turn runs.",
	}, func(ctx context.Context, in *chatPath) (*struct{}, error) {
		chats, err := s.chats()
		if err != nil {
			return nil, err
		}
		return nil, apiError(chats.EndBackground(ctx, in.Env, in.Chat))
	})

	type taskIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		Chat string `path:"chat" doc:"Chat ID"`
		Task string `path:"task" doc:"The background task's ID, as the harness names it"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "getChatTaskOutput", Method: http.MethodGet, Path: "/api/environments/{env}/chats/{chat}/background/{task}/output", Tags: tags,
		Description: "The output so far of a background task the chat's harness reports, from its computer: what a command wrote, or a " +
			"subagent's messages and the tools it ran. A note says why there is none. 404 once the agent that ran it stopped.",
	}, func(ctx context.Context, in *taskIn) (*struct{ Body chat.TaskOutput }, error) {
		chats, err := s.chats()
		if err != nil {
			return nil, err
		}
		out, err := chats.TaskOutput(ctx, in.Env, in.Chat, in.Task)
		if err != nil {
			return nil, apiError(err)
		}
		return &struct{ Body chat.TaskOutput }{out}, nil
	})

	type listIn struct {
		Env       string `path:"env" doc:"Environment ID"`
		SandboxID string `query:"sandboxId" doc:"Only this computer's"`
		ChatID    string `query:"chatId" doc:"Only this chat's"`
		Running   bool   `query:"running" doc:"Only the ones that run"`
		Limit     int    `query:"limit" minimum:"1" maximum:"500" default:"100"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "listJobs", Method: http.MethodGet, Path: "/api/environments/{env}/jobs", Tags: tags,
		Description: "Jobs agents started with `studio job start`: running ones first, then the ones that ended in the last week, newest first.",
	}, func(ctx context.Context, in *listIn) (*struct{ Body []JobView }, error) {
		if _, err := s.jobService(); err != nil {
			return nil, err
		}
		if err := s.checkEnvironment(ctx, in.Env); err != nil {
			return nil, err
		}
		list, err := s.Store.Jobs(ctx, in.Env, store.JobFilter{SandboxID: in.SandboxID, ChatID: in.ChatID, Running: in.Running}, in.Limit)
		if err != nil {
			return nil, apiError(err)
		}
		return &struct{ Body []JobView }{s.jobViews(ctx, in.Env, list)}, nil
	})

	type logIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		ID   string `path:"id" doc:"Job ID"`
		From int64  `query:"from" default:"-1" doc:"The byte offset to read from; negative reads the tail"`
		Max  int    `query:"max" minimum:"1" maximum:"65536" default:"65536"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "getJobLog", Method: http.MethodGet, Path: "/api/environments/{env}/jobs/{id}/log", Tags: tags,
		Description: "A piece of a job's output, as plain text, from its computer, which keeps the last 256 KB of each job's output " +
			"while it runs and for its last 32 ended jobs. 409 when the computer doesn't run.",
	}, func(ctx context.Context, in *logIn) (*struct{ Body JobLogView }, error) {
		svc, err := s.jobService()
		if err != nil {
			return nil, err
		}
		j, err := s.Store.Job(ctx, in.Env, in.ID)
		if err != nil {
			return nil, apiError(err)
		}
		l, err := svc.Output(ctx, j, in.From, in.Max)
		if err != nil {
			return nil, jobError(err)
		}
		return &struct{ Body JobLogView }{JobLogView{JobLog: l, Job: s.jobViews(ctx, in.Env, []store.Job{j})[0]}}, nil
	})

	type jobIn struct {
		Env string `path:"env" doc:"Environment ID"`
		ID  string `path:"id" doc:"Job ID"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "stopJob", Method: http.MethodPost, Path: "/api/environments/{env}/jobs/{id}/stop", Tags: tags,
		Description: "Stops a job: SIGTERM to its process group, SIGKILL 5 s later. Its chat gets a line, not a message. " +
			"One that ended and was to start again no longer does.",
	}, func(ctx context.Context, in *jobIn) (*struct{ Body JobView }, error) {
		svc, err := s.jobService()
		if err != nil {
			return nil, err
		}
		j, err := s.Store.Job(ctx, in.Env, in.ID)
		if err != nil {
			return nil, apiError(err)
		}
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		j, err = svc.Stop(ctx, j, store.JobByUser)
		if err != nil {
			return nil, jobError(err)
		}
		return &struct{ Body JobView }{s.jobViews(ctx, in.Env, []store.Job{j})[0]}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "restartJob", Method: http.MethodPost, Path: "/api/environments/{env}/jobs/{id}/restart", Tags: tags,
		Description: "Stops a job if it runs and starts it again with the same command, as a new job of the same chat.",
	}, func(ctx context.Context, in *jobIn) (*struct{ Body JobView }, error) {
		svc, err := s.jobService()
		if err != nil {
			return nil, err
		}
		j, err := s.Store.Job(ctx, in.Env, in.ID)
		if err != nil {
			return nil, apiError(err)
		}
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		j, err = svc.Restart(ctx, j, store.JobByUser, "")
		if err != nil {
			return nil, jobError(err)
		}
		return &struct{ Body JobView }{s.jobViews(ctx, in.Env, []store.Job{j})[0]}, nil
	})
}
