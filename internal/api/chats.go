package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/agentchan"
	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/chat"
	"github.com/lukaskoebe/sandbox-studio/internal/harness"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/teammates"
)

type chatPath struct {
	Env  string `path:"env" doc:"Environment ID"`
	Chat string `path:"chat" doc:"Chat ID"`
}

// PromptFile is an attachment of a prompt.
type PromptFile struct {
	Name     string `json:"name" minLength:"1" maxLength:"255"`
	MimeType string `json:"mimeType,omitempty" maxLength:"255" doc:"Detected from the content when empty"`
	Data     []byte `json:"data" doc:"The file, base64-encoded"`
}

// PromptRequest is what the user sends to a chat.
type PromptRequest struct {
	Text        string         `json:"text,omitempty" maxLength:"262144"`
	Attachments []PromptFile   `json:"attachments,omitempty" maxItems:"20" doc:"At most 10 MiB in total"`
	Mentions    []chat.Mention `json:"mentions,omitempty" maxItems:"50" doc:"Files of the workspace the text names as @path, and other chats of the environment it names as @\"title\" (at most 5); the agent gets a link to each file and each chat's conversation, condensed"`
	FeedbackFor string         `json:"feedbackFor,omitempty" maxLength:"64" doc:"The approval of a git push, pull request or review in the chat's sandbox the text tells the agent about, as from POST …/approvals/{id}/feedback with preview: once it went, that push isn't told again"`
}

// NewChatRequest is a new chat's first prompt, and the model it starts on.
type NewChatRequest struct {
	PromptRequest
	Model string `json:"model,omitempty" maxLength:"128" doc:"One of the models the sandbox's teammate offers on that harness; omitted for its default"`
	// HarnessID picks one of the things the teammate also runs on (store.TeammateHarness).
	HarnessID string `json:"harnessId,omitempty" maxLength:"64" doc:"Which of the teammate's harnesses the chat runs on, whose models model picks from; omitted for its default"`
	Effort    string `json:"effort,omitempty" enum:"low,medium,high,xhigh,max" doc:"How long the agent thinks; omitted for the teammate's level"`
}

// chatOn is tm on its harness id, for a chat that picks it.
func chatOn(tm store.Teammate, id string) (store.Teammate, error) {
	on, ok := tm.On(id)
	if !ok {
		return on, huma.Error422UnprocessableEntity(fmt.Sprintf("%s doesn't run on that; pick one of its harnesses", tm.Name))
	}
	return on, nil
}

// offeredModel checks that p offers m, as a chat's model: "" for its default.
func offeredModel(p store.Teammate, m string) (string, error) {
	m = strings.TrimSpace(m)
	if m != "" && !p.Offers(m) {
		return "", huma.Error422UnprocessableEntity(fmt.Sprintf("%s doesn't offer %s; add it to the teammate's models first", p.Name, m))
	}
	if m == p.Model {
		return "", nil
	}
	return m, nil
}

func (p PromptRequest) prompt() chat.Prompt {
	out := chat.Prompt{Text: p.Text, Mentions: p.Mentions}
	for _, f := range p.Attachments {
		out.Attachments = append(out.Attachments, chat.File{Name: f.Name, MimeType: f.MimeType, Data: f.Data})
	}
	return out
}

// Prompts carry base64 attachments: 10 MiB of files is about 13.4 MiB of JSON.
const maxPromptBytes = 15 << 20

// withBackground counts each chat's running background work into it: the jobs its agent
// started and the tasks its harness reports. A count that can't be read leaves the chats as
// they are.
func (s *Server) withBackground(ctx context.Context, env string, list []store.Chat) []store.Chat {
	jobs := map[string]int{}
	if running, err := s.Store.Jobs(ctx, env, store.JobFilter{Running: true}, 500); err == nil {
		for _, j := range running {
			if j.ChatID != "" && j.Running() {
				jobs[j.ChatID]++
			}
		}
	}
	for i, c := range list {
		n := jobs[c.ID]
		if s.Chats != nil {
			n += len(s.Chats.BackgroundTasks(c.ID))
		}
		list[i].Background = n
	}
	return list
}

// registerChats adds chats (docs/design/chat-mode.md): conversations with a sandbox's
// owner teammate, whose harness runs over ACP in the sandbox.
func (s *Server) registerChats(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "listChats", Method: http.MethodGet, Path: "/api/environments/{env}/chats", Tags: []string{"chats"},
		Description: "All chats of the environment, most recently active first.",
	}, func(ctx context.Context, in *envPath) (*struct{ Body []store.Chat }, error) {
		list, err := s.Store.Chats(ctx, in.Env, "")
		return &struct{ Body []store.Chat }{s.withBackground(ctx, in.Env, list)}, apiError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "listSandboxChats", Method: http.MethodGet, Path: "/api/environments/{env}/sandboxes/{id}/chats", Tags: []string{"chats"},
	}, func(ctx context.Context, in *sandboxPath) (*struct{ Body []store.Chat }, error) {
		if _, err := s.sessionSandbox(ctx, in.Env, in.ID); err != nil {
			return nil, err
		}
		list, err := s.Store.Chats(ctx, in.Env, in.ID)
		return &struct{ Body []store.Chat }{s.withBackground(ctx, in.Env, list)}, apiError(err)
	})

	type createIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		ID   string `path:"id" doc:"Sandbox ID"`
		Body *NewChatRequest
	}
	huma.Register(api, huma.Operation{
		OperationID: "createChat", Method: http.MethodPost, Path: "/api/environments/{env}/sandboxes/{id}/chats", Tags: []string{"chats"},
		DefaultStatus: http.StatusCreated, MaxBodyBytes: maxPromptBytes,
		Description: "Starts a chat with the sandbox's owner teammate, sending the prompt if there is one. " +
			"409 for the same reasons as startSession.",
	}, func(ctx context.Context, in *createIn) (*struct{ Body store.Chat }, error) {
		chats, err := s.chats()
		if err != nil {
			return nil, err
		}
		sb, err := s.sessionSandbox(ctx, in.Env, in.ID)
		if err != nil {
			return nil, err
		}
		on := ""
		if in.Body != nil {
			on = in.Body.HarnessID
		}
		launch, plan, err := s.chatPlan(ctx, sb, on)
		if err != nil {
			return nil, err
		}
		model := ""
		if in.Body != nil {
			if model, err = offeredModel(plan.teammate, in.Body.Model); err != nil {
				return nil, err
			}
		}
		c, err := chats.CreateOn(ctx, sb, launch)
		if err == nil && model != "" {
			c, err = chats.SetModel(ctx, in.Env, c.ID, model)
		}
		if err == nil && in.Body != nil && in.Body.Effort != "" {
			c, err = chats.SetEffort(ctx, in.Env, c.ID, in.Body.Effort)
		}
		launch = chatModel(launch, plan, c)
		if err != nil || in.Body == nil || (in.Body.Text == "" && len(in.Body.Attachments) == 0) {
			return &struct{ Body store.Chat }{c}, apiError(err)
		}
		// A chat whose first prompt fails is no use to anyone.
		if _, err := chats.Send(context.WithoutCancel(ctx), in.Env, c.ID, launch, in.Body.prompt()); err != nil {
			_ = chats.Delete(context.WithoutCancel(ctx), in.Env, c.ID)
			return nil, apiError(err)
		}
		c, err = s.Store.Chat(ctx, in.Env, c.ID)
		return &struct{ Body store.Chat }{c}, apiError(err)
	})

	type getChatIn struct {
		Env    string `path:"env" doc:"Environment ID"`
		Chat   string `path:"chat" doc:"Chat ID"`
		Last   int    `query:"last" minimum:"0" maximum:"1000" doc:"Only the items of the last this many turns, and no more than 500 items unless the first of them alone has more; every turn's header comes either way. 0 for every item"`
		Before int    `query:"before" minimum:"0" doc:"With last: the turns before this turn seq, to page back from a log's from"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "getChat", Method: http.MethodGet, Path: "/api/environments/{env}/chats/{chat}", Tags: []string{"chats"},
		Description: "The chat with its turns and items, or with last a page of them. Follow it with the chat's stream from chat.rev.",
	}, func(ctx context.Context, in *getChatIn) (*struct{ Body chat.Log }, error) {
		chats, err := s.chats()
		if err != nil {
			return nil, err
		}
		log, err := chats.Page(ctx, in.Env, in.Chat, in.Last, in.Before)
		return &struct{ Body chat.Log }{log}, apiError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "deleteChat", Method: http.MethodDelete, Path: "/api/environments/{env}/chats/{chat}", Tags: []string{"chats"},
		DefaultStatus: http.StatusNoContent,
		Description:   "Stops the chat's agent and deletes the chat. The harness keeps its history in the agent user's home.",
	}, func(ctx context.Context, in *chatPath) (*struct{}, error) {
		chats, err := s.chats()
		if err != nil {
			return nil, err
		}
		return nil, apiError(chats.Delete(ctx, in.Env, in.Chat))
	})

	type titleIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		Chat string `path:"chat" doc:"Chat ID"`
		Body struct {
			Title string `json:"title" minLength:"1" maxLength:"200" doc:"The chat's new title"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "renameChat", Method: http.MethodPut, Path: "/api/environments/{env}/chats/{chat}/title", Tags: []string{"chats"},
		Description: "Renames the chat. The title stays: the agent's own titles no longer replace it.",
	}, func(ctx context.Context, in *titleIn) (*struct{ Body store.Chat }, error) {
		chats, err := s.chats()
		if err != nil {
			return nil, err
		}
		c, err := chats.Rename(ctx, in.Env, in.Chat, in.Body.Title)
		return &struct{ Body store.Chat }{c}, apiError(err)
	})

	type modelIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		Chat string `path:"chat" doc:"Chat ID"`
		Body struct {
			Model     string  `json:"model" maxLength:"128" doc:"One of the models the chat's teammate offers on that harness; empty for its default"`
			HarnessID *string `json:"harnessId,omitempty" maxLength:"64" doc:"Which of the teammate's harnesses the chat runs on, empty for its default; omitted, it stays on the one it is on"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "setChatModel", Method: http.MethodPut, Path: "/api/environments/{env}/chats/{chat}/model", Tags: []string{"chats"},
		Description: "Sets the model the chat runs on from its next message: its teammate's default or one of the models it " +
			"also offers. The agent switches its session when that message goes; an agent that can't refuses the message " +
			"with 409. harnessId moves the chat to another of its teammate's harnesses: one of another agent " +
			"gets a session of its own, and the next message tells it the conversation so far, condensed; going back resumes the old one. " +
			"409 while a turn runs, or background tasks of the agent it leaves. The terminal, check-ins and scheduled runs keep the default.",
	}, func(ctx context.Context, in *modelIn) (*struct{ Body store.Chat }, error) {
		chats, err := s.chats()
		if err != nil {
			return nil, err
		}
		c, err := s.Store.Chat(ctx, in.Env, in.Chat)
		if err != nil {
			return nil, apiError(err)
		}
		p, err := s.Store.Teammate(ctx, in.Env, c.TeammateID)
		if err != nil {
			return nil, apiError(err)
		}
		id := c.HarnessID
		if in.Body.HarnessID != nil {
			id = *in.Body.HarnessID
		} else if _, ok := p.On(id); !ok {
			id = "" // it is gone, and the default takes its chats
		}
		on, err := chatOn(p, id)
		if err != nil {
			return nil, err
		}
		m, err := offeredModel(on, in.Body.Model)
		if err != nil {
			return nil, err
		}
		if id == c.HarnessID && on.Harness == c.Harness {
			c, err = chats.SetModel(ctx, in.Env, in.Chat, m)
		} else {
			c, err = chats.SetHarness(ctx, in.Env, in.Chat, id, on.Harness, m)
		}
		return &struct{ Body store.Chat }{c}, apiError(err)
	})

	type effortIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		Chat string `path:"chat" doc:"Chat ID"`
		Body struct {
			Effort string `json:"effort" enum:",low,medium,high,xhigh,max" doc:"The thinking level; empty for the teammate's"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "setChatEffort", Method: http.MethodPut, Path: "/api/environments/{env}/chats/{chat}/effort", Tags: []string{"chats"},
		Description: "Sets how long the chat's agent thinks from its next message. A level the chat's model lacks becomes the " +
			"nearest lower one it has; a model without levels ignores it.",
	}, func(ctx context.Context, in *effortIn) (*struct{ Body store.Chat }, error) {
		chats, err := s.chats()
		if err != nil {
			return nil, err
		}
		c, err := chats.SetEffort(ctx, in.Env, in.Chat, in.Body.Effort)
		return &struct{ Body store.Chat }{c}, apiError(err)
	})

	type promptIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		Chat string `path:"chat" doc:"Chat ID"`
		Body PromptRequest
	}
	huma.Register(api, huma.Operation{
		OperationID: "sendPrompt", Method: http.MethodPost, Path: "/api/environments/{env}/chats/{chat}/prompt", Tags: []string{"chats"},
		DefaultStatus: http.StatusAccepted, MaxBodyBytes: maxPromptBytes,
		Description: "Starts a turn, starting the chat's agent first if it isn't running. The turn's items arrive on the " +
			"chat's stream. 409 while a turn runs.",
	}, func(ctx context.Context, in *promptIn) (*struct{ Body chat.Turn }, error) {
		chats, err := s.chats()
		if err != nil {
			return nil, err
		}
		launch, err := s.chatLaunchFor(ctx, in.Env, in.Chat)
		if err != nil {
			return nil, err
		}
		review, told, err := s.feedbackTold(ctx, in.Env, in.Chat, in.Body.FeedbackFor)
		if err != nil {
			return nil, err
		}
		p := in.Body.prompt()
		p.Review = review
		t, err := chats.Send(context.WithoutCancel(ctx), in.Env, in.Chat, launch, p)
		if err == nil && told != nil {
			told()
		}
		return &struct{ Body chat.Turn }{chat.TurnView(t)}, apiError(err)
	})

	type queueIn struct {
		Env   string `path:"env" doc:"Environment ID"`
		Chat  string `path:"chat" doc:"Chat ID"`
		After bool   `query:"after" doc:"Wait for the running turn to end rather than go into it"`
		Body  PromptRequest
	}
	type queueOut struct {
		Queued  bool               `json:"queued" doc:"The prompt waits for the running turn; otherwise it started a turn, or went into the running one"`
		Steered bool               `json:"steered,omitempty" doc:"The prompt went into the running turn"`
		Prompt  *chat.QueuedPrompt `json:"prompt,omitempty" doc:"The waiting prompt, when it waits"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "queuePrompt", Method: http.MethodPost, Path: "/api/environments/{env}/chats/{chat}/queue", Tags: []string{"chats"},
		DefaultStatus: http.StatusAccepted, MaxBodyBytes: maxPromptBytes,
		Description: "Sends the prompt like sendPrompt. While a turn runs, it goes into that turn where the chat's agent " +
			"takes messages mid-turn, and shows there as the user's; otherwise, or with after, it is queued to go once " +
			"the turn ends, after the prompts already waiting. The chat's stream shows the queue. It lives in memory: " +
			"prompts still waiting when Studio stops are not sent.",
	}, func(ctx context.Context, in *queueIn) (*struct{ Body queueOut }, error) {
		chats, err := s.chats()
		if err != nil {
			return nil, err
		}
		launch, err := s.chatLaunchFor(ctx, in.Env, in.Chat)
		if err != nil {
			return nil, err
		}
		review, told, err := s.feedbackTold(ctx, in.Env, in.Chat, in.Body.FeedbackFor)
		if err != nil {
			return nil, err
		}
		p := in.Body.prompt()
		p.Review = review
		var d chat.Delivery
		if in.After {
			var q chat.QueuedPrompt
			var queued bool
			if q, queued, err = chats.Enqueue(context.WithoutCancel(ctx), in.Env, in.Chat, launch, p, told); queued {
				d.Queued = &q
			}
		} else {
			d, err = chats.Steer(context.WithoutCancel(ctx), in.Env, in.Chat, launch, p, told)
		}
		if err != nil {
			return nil, apiError(err)
		}
		return &struct{ Body queueOut }{queueOut{Queued: d.Queued != nil, Steered: d.Steered, Prompt: d.Queued}}, nil
	})

	type queuedPath struct {
		Env  string `path:"env" doc:"Environment ID"`
		Chat string `path:"chat" doc:"Chat ID"`
		ID   string `path:"id" doc:"Queued prompt ID"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "unqueuePrompt", Method: http.MethodDelete, Path: "/api/environments/{env}/chats/{chat}/queue/{id}", Tags: []string{"chats"},
		DefaultStatus: http.StatusNoContent,
		Description:   "Takes a waiting prompt off the chat's queue, so it never goes. 404 once it went.",
	}, func(ctx context.Context, in *queuedPath) (*struct{}, error) {
		chats, err := s.chats()
		if err != nil {
			return nil, err
		}
		if _, err := s.Store.Chat(ctx, in.Env, in.Chat); err != nil {
			return nil, apiError(err)
		}
		return nil, apiError(chats.Unqueue(in.Env, in.Chat, in.ID))
	})
	huma.Register(api, huma.Operation{
		OperationID: "steerQueuedPrompt", Method: http.MethodPost, Path: "/api/environments/{env}/chats/{chat}/queue/{id}/steer", Tags: []string{"chats"},
		DefaultStatus: http.StatusNoContent,
		Description: "Sends a waiting prompt into the running turn now, where the chat's agent takes messages mid-turn. 409 " +
			"when the turn can't take it, and it keeps its place in the queue; 404 once it went.",
	}, func(ctx context.Context, in *queuedPath) (*struct{}, error) {
		chats, err := s.chats()
		if err != nil {
			return nil, err
		}
		return nil, apiError(chats.SteerQueued(context.WithoutCancel(ctx), in.Env, in.Chat, in.ID))
	})

	huma.Register(api, huma.Operation{
		OperationID: "cancelChat", Method: http.MethodPost, Path: "/api/environments/{env}/chats/{chat}/cancel", Tags: []string{"chats"},
		DefaultStatus: http.StatusNoContent,
		Description:   "Stops the running turn, if any. The turn ends on the stream.",
	}, func(ctx context.Context, in *chatPath) (*struct{}, error) {
		chats, err := s.chats()
		if err != nil {
			return nil, err
		}
		return nil, apiError(chats.Cancel(ctx, in.Env, in.Chat))
	})

	huma.Register(api, huma.Operation{
		OperationID: "openChatInTerminal", Method: http.MethodPost, Path: "/api/environments/{env}/chats/{chat}/terminal", Tags: []string{"chats"},
		Description: "Hands the chat's agent session to its harness's TUI in a tmux session tagged with the chat. The chat " +
			"is read-only in state terminal until returnToChat. Calling it again restarts the TUI if it exited. " +
			"409 while a turn runs, and before the chat's first prompt.",
	}, func(ctx context.Context, in *chatPath) (*struct{ Body ChatTerminal }, error) {
		chats, err := s.chats()
		if err != nil {
			return nil, err
		}
		launch, err := s.chatLaunchFor(ctx, in.Env, in.Chat)
		if err != nil {
			return nil, err
		}
		name, err := chats.OpenInTerminal(context.WithoutCancel(ctx), in.Env, in.Chat, launch)
		var he agentchan.HarnessError
		if errors.As(err, &he) {
			return nil, huma.Error409Conflict(he.Error())
		}
		if err == nil {
			s.dropReminders(ctx, in.Env, in.Chat) // Studio can't write into a chat in the terminal
		}
		return &struct{ Body ChatTerminal }{ChatTerminal{Session: name}}, apiError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "returnToChat", Method: http.MethodPost, Path: "/api/environments/{env}/chats/{chat}/return", Tags: []string{"chats"},
		DefaultStatus: http.StatusNoContent,
		Description: "Ends the chat's TUI and reattaches the agent; turns made in the terminal arrive on the stream with " +
			"origin terminal. Does nothing for a chat that isn't in the terminal.",
	}, func(ctx context.Context, in *chatPath) (*struct{}, error) {
		chats, err := s.chats()
		if err != nil {
			return nil, err
		}
		launch, err := s.chatLaunchFor(ctx, in.Env, in.Chat)
		if err != nil {
			return nil, err
		}
		return nil, apiError(chats.ReturnToChat(context.WithoutCancel(ctx), in.Env, in.Chat, launch))
	})

	type answerIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		Chat string `path:"chat" doc:"Chat ID"`
		Item string `path:"item" doc:"Question item ID"`
		Body QuestionAnswer
	}
	huma.Register(api, huma.Operation{
		OperationID: "answerQuestion", Method: http.MethodPost, Path: "/api/environments/{env}/chats/{chat}/items/{item}/answer", Tags: []string{"chats"},
		DefaultStatus: http.StatusNoContent,
		Description:   "Answers a question item the agent waits on. 409 once the agent no longer waits.",
	}, func(ctx context.Context, in *answerIn) (*struct{}, error) {
		chats, err := s.chats()
		if err != nil {
			return nil, err
		}
		return nil, apiError(chats.Answer(ctx, in.Env, in.Chat, in.Item, in.Body.Action, in.Body.Content))
	})

	type turnPath struct {
		Env  string `path:"env" doc:"Environment ID"`
		Chat string `path:"chat" doc:"Chat ID"`
		Turn string `path:"turn" doc:"Turn ID"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "undoTurn", Method: http.MethodPost, Path: "/api/environments/{env}/chats/{chat}/turns/{turn}/undo", Tags: []string{"chats"},
		DefaultStatus: http.StatusNoContent,
		Description: "Puts the sandbox's workspace back as it was before the turn, undoing it and every later turn " +
			"(.git and ignored files stay). The turns get undoneAt and the next prompt tells the agent. " +
			"409 while a turn runs, in the terminal, and for turns that aren't undoable.",
	}, func(ctx context.Context, in *turnPath) (*struct{}, error) {
		chats, err := s.chats()
		if err != nil {
			return nil, err
		}
		return nil, apiError(chats.Undo(context.WithoutCancel(ctx), in.Env, in.Chat, in.Turn))
	})

	huma.Register(api, huma.Operation{
		OperationID: "getTurnChanges", Method: http.MethodGet, Path: "/api/environments/{env}/chats/{chat}/turns/{turn}/changes", Tags: []string{"chats"},
		Description: "The files the turn changed, with unified diffs of text files (at most 128 KiB each and 512 KiB in all; " +
			"truncated marks the rest). Without diffs once the turn's snapshots are gone.",
	}, func(ctx context.Context, in *turnPath) (*struct{ Body chat.TurnChanges }, error) {
		chats, err := s.chats()
		if err != nil {
			return nil, err
		}
		out, err := chats.Changes(ctx, in.Env, in.Chat, in.Turn)
		return &struct{ Body chat.TurnChanges }{out}, apiError(err)
	})

	type filesIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		ID   string `path:"id" doc:"Sandbox ID"`
		Path string `query:"path" maxLength:"4096" doc:"Relative to the root; empty for the root itself"`
		Root string `query:"root" enum:"workspace,tmp,fs" doc:"The folder path is relative to: /workspace (the default), /tmp, or / (fs, the whole computer)"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "listFiles", Method: http.MethodGet, Path: "/api/environments/{env}/sandboxes/{id}/files", Tags: []string{"chats"},
		Description: "Lists a directory of the sandbox's workspace, its /tmp or any folder of the computer, directories first, at most 1,000 entries. " +
			"Symlinks are listed, never followed; a folder the sandbox's user can't read isn't.",
	}, func(ctx context.Context, in *filesIn) (*struct{ Body FileList }, error) {
		reply, err := s.workspaceFiles(ctx, in.Env, in.ID, agentproto.FilesRequest{Op: agentproto.FilesList, Path: in.Path, Root: filesRoot(in.Root)})
		if err != nil {
			return nil, err
		}
		return &struct{ Body FileList }{FileList{Entries: orEmpty(reply.Entries), Truncated: reply.Truncated}}, nil
	})

	type spaceIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		ID   string `path:"id" doc:"Sandbox ID"`
		Path string `query:"path" maxLength:"4096" doc:"A folder of /workspace; empty for /workspace itself"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "fileSpace", Method: http.MethodGet, Path: "/api/environments/{env}/sandboxes/{id}/files/space", Tags: []string{"chats"},
		Description: "The free space on the disk of a folder of the sandbox's workspace: how large a file an upload there can be. " +
			"A sandbox whose agent is from an older Studio answers 409: it takes uploads of at most 100 MiB until it restarts.",
	}, func(ctx context.Context, in *spaceIn) (*struct{ Body FileSpace }, error) {
		free, err := s.workspaceSpace(ctx, in.Env, in.ID, in.Path)
		if err != nil {
			return nil, err
		}
		return &struct{ Body FileSpace }{FileSpace{Free: free}}, nil
	})

	type indexIn struct {
		Env string `path:"env" doc:"Environment ID"`
		ID  string `path:"id" doc:"Sandbox ID"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "indexFiles", Method: http.MethodGet, Path: "/api/environments/{env}/sandboxes/{id}/files/index", Tags: []string{"chats"},
		Description: "The files of the sandbox's workspace that a chat message can mention: in a git repository the files git " +
			"knows, tracked or untracked but not ignored, and the ones it reports changed; elsewhere every file, past the " +
			"folders of dependencies and caches. At most 20,000 paths.",
	}, func(ctx context.Context, in *indexIn) (*struct{ Body FileIndex }, error) {
		r, err := s.workspaceFiles(ctx, in.Env, in.ID, agentproto.FilesRequest{Op: agentproto.FilesIndex})
		if err != nil {
			return nil, olderGuest(err, "mention its files")
		}
		return &struct{ Body FileIndex }{FileIndex{Paths: orEmpty(r.Paths), Changed: orEmpty(r.Changed), Truncated: r.Truncated}}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "gitStatus", Method: http.MethodGet, Path: "/api/environments/{env}/sandboxes/{id}/git", Tags: []string{"chats"},
		Description: "The git repositories of the sandbox's workspace as git sees them: each one's branch, how far it is ahead " +
			"of and behind its upstream, and what is staged, not staged and untracked in it with the lines added and removed. " +
			"Read-only. At most 50 repositories and 1,000 changes each.",
	}, func(ctx context.Context, in *indexIn) (*struct{ Body GitStatus }, error) {
		r, err := s.workspaceFiles(ctx, in.Env, in.ID, agentproto.FilesRequest{Op: agentproto.FilesGit})
		if err != nil {
			return nil, olderGuest(err, "see its git changes")
		}
		return &struct{ Body GitStatus }{GitStatus{Repos: orEmpty(r.Repos), Truncated: r.Truncated}}, nil
	})

	type gitDiffIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		ID   string `path:"id" doc:"Sandbox ID"`
		Repo string `query:"repo" maxLength:"4096" doc:"The repository, relative to /workspace; empty for /workspace itself"`
		Path string `query:"path" required:"true" maxLength:"4096" doc:"The file, relative to the repository"`
		From string `query:"from" maxLength:"4096" doc:"The old path of a renamed file"`
		Area string `query:"area" required:"true" enum:"staged,unstaged,untracked"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "gitDiff", Method: http.MethodGet, Path: "/api/environments/{env}/sandboxes/{id}/git/diff", Tags: []string{"chats"},
		Description: "One change's unified diff in a repository of the sandbox's workspace: what is staged (git diff --cached), " +
			"not staged (git diff) or a file git doesn't track. At most 512 KiB.",
	}, func(ctx context.Context, in *gitDiffIn) (*struct{ Body GitDiff }, error) {
		r, err := s.workspaceFiles(ctx, in.Env, in.ID, agentproto.FilesRequest{Op: agentproto.FilesGitDiff, Path: in.Repo, File: in.Path, From: in.From, Area: in.Area})
		if err != nil {
			return nil, olderGuest(err, "see its git changes")
		}
		return &struct{ Body GitDiff }{GitDiff{Diff: r.Diff, Truncated: r.Truncated}}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "readFile", Method: http.MethodGet, Path: "/api/environments/{env}/sandboxes/{id}/files/content", Tags: []string{"chats"},
		Description: "Reads a file of the sandbox's workspace, its /tmp or anywhere on the computer: text and PNG, JPEG, GIF and WebP images of at most 1 MiB come " +
			"with their data; otherwise tooLarge, binary or unreadable (the agent user can't read it) says why not.",
	}, func(ctx context.Context, in *filesIn) (*struct{ Body FileContent }, error) {
		if in.Path == "" {
			return nil, huma.Error422UnprocessableEntity("path is required")
		}
		r, err := s.workspaceFiles(ctx, in.Env, in.ID, agentproto.FilesRequest{Op: agentproto.FilesRead, Path: in.Path, Root: filesRoot(in.Root)})
		if err != nil {
			return nil, err
		}
		return &struct{ Body FileContent }{FileContent{Size: r.Size, MimeType: r.MimeType, Data: r.Data, TooLarge: r.TooLarge, Binary: r.Binary, Unreadable: r.Unreadable}}, nil
	})
}

// QuestionAnswer answers an agent's question.
type QuestionAnswer struct {
	Action  string          `json:"action" enum:"accept,decline,cancel"`
	Content json.RawMessage `json:"content,omitempty" doc:"The form's values, for accept: a JSON object matching the question's schema"`
}

func (s *Server) chats() (*chat.Service, error) {
	if s.Chats == nil {
		return nil, huma.Error503ServiceUnavailable("chats are not available")
	}
	return s.Chats, nil
}

// ChatLaunch plans a chat's agent in a sandbox on model ("" for the teammate's default), as
// sending a chat prompt does. Check-ins and scheduled runs use it.
func (s *Server) ChatLaunch(ctx context.Context, sb store.Sandbox, model string) (chat.Launch, error) {
	launch, plan, err := s.chatPlan(ctx, sb, "")
	if err != nil {
		return launch, err
	}
	launch = chatModel(launch, plan, store.Chat{Model: model})
	launch.Asked = model
	return launch, nil
}

// HarnessLaunch plans the agent of a chat on harness name in a sandbox: the teammate's default when
// that is it, else the first of what it also runs on that can start. Updates of the harness try it
// this way (internal/harnessupdates).
func (s *Server) HarnessLaunch(ctx context.Context, sb store.Sandbox, name string) (chat.Launch, error) {
	tm, err := s.sessionTeammate(ctx, sb)
	if err != nil {
		return chat.Launch{}, err
	}
	var ids []string
	if tm.Harness == name {
		ids = append(ids, "")
	}
	for _, h := range tm.Harnesses {
		if h.Harness == name {
			ids = append(ids, h.ID)
		}
	}
	err = huma.Error409Conflict(fmt.Sprintf("no chat of teammate %s runs %s now", tm.Name, name))
	for _, id := range ids {
		launch, _, lerr := s.chatPlan(ctx, sb, id)
		if lerr == nil && launch.Harness.Name() == name { // the default's fallback may run another
			return launch, nil
		}
		if lerr != nil {
			err = lerr
		}
	}
	return chat.Launch{}, err
}

// chatLaunch plans a chat's agent like an agent session. The command depends on the provider:
// a Claude subscription's agent runs Claude Code itself (harness.Claude.ACPCommand).
// A new chat runs on the teammate's default model.
func (s *Server) chatLaunch(ctx context.Context, sb store.Sandbox) (chat.Launch, error) {
	launch, _, err := s.chatPlan(ctx, sb, "")
	return launch, err
}

// chatPlan plans a chat's agent in sb on its teammate's harness on (store.TeammateHarness), "" for
// the default.
func (s *Server) chatPlan(ctx context.Context, sb store.Sandbox, on string) (chat.Launch, sessionPlan, error) {
	tm, err := s.sessionTeammate(ctx, sb)
	if err != nil {
		return chat.Launch{}, sessionPlan{}, err
	}
	run, err := chatOn(tm, on)
	if err != nil {
		return chat.Launch{}, sessionPlan{}, err
	}
	plan, err := s.planSessionOf(ctx, sb, run)
	if err != nil {
		return chat.Launch{}, plan, err
	}
	if teammates.TerminalOnly(plan.provider.Kind) {
		// Its sign-in lives in the computer's own Claude Code, which only the terminal runs.
		return chat.Launch{}, plan, huma.Error409Conflict(terminalOnlyMessage(plan.teammate.Name), terminalOnlyDetail())
	}
	if err := s.claudeCode(ctx, sb, plan.harness.Name()); err != nil {
		return chat.Launch{}, plan, err
	}
	launch := launchOf(plan)
	launch.Provider, launch.HarnessID = plan.teammate.ProviderID, on
	// Two of one agent share its config in the computer, though their providers or models differ.
	launch.Alone = sharesHarness(tm, run.Harness)
	if on != "" { // the fallback stands in for the default
		return launch, plan, nil
	}
	f, err := s.Store.TeammateFallback(ctx, sb.EnvironmentID, sb.TeammateID)
	if err != nil {
		return launch, plan, apiError(err)
	}
	launch.Alone = launch.Alone || f.ProviderID != ""
	if f.Active(time.Now()) && s.checkFallback(ctx, plan.teammate, f) == nil {
		// One that can't run now leaves the chat on its own model.
		if on, err := s.fallbackLaunch(ctx, sb, plan.teammate, f); err == nil {
			return on, plan, nil
		}
	}
	return launch, plan, nil
}

// sharesHarness says whether tm runs harness in more than one way.
func sharesHarness(tm store.Teammate, harness string) bool {
	n := 0
	if tm.Harness == harness {
		n++
	}
	for _, h := range tm.Harnesses {
		if h.Harness == harness {
			n++
		}
	}
	return n > 1
}

// launchOf is how a chat's agent starts as plan says, on the teammate's default model.
func launchOf(plan sessionPlan) chat.Launch {
	def := harness.DefaultModel(harness.Teammate{Model: plan.teammate.Model}, plan.provider)
	return chat.Launch{Harness: plan.harness, Files: plan.files, Command: plan.harness.ACPCommand(plan.provider),
		Env: harness.ACPEnvironment(plan.harness, plan.provider), TUIEnv: plan.env, NoImages: !plan.provider.Images,
		DefaultModel: harness.ChatModel(plan.harness, plan.provider, def), ModelName: def, Effort: plan.teammate.Effort}
}

// terminalOnlyMessage refuses a turn Studio would start for a terminal-only teammate.
func terminalOnlyMessage(name string) string {
	return fmt.Sprintf("%s is terminal only: its Claude subscription signs in inside its computer, so Studio can't start chats, check-ins or scheduled runs for it. Work with it in its terminal, or give it an API-key provider", name)
}

// terminalOnlyDetail marks a 409 as the terminal-only refusal, so the web app can say so.
func terminalOnlyDetail() error {
	return &huma.ErrorDetail{Location: "terminalOnly", Value: true}
}

// chatModel puts launch on the chat's thinking level and model. A model the teammate no longer offers falls back
// to its default. On the teammate's fallback every chat runs on that.
func chatModel(launch chat.Launch, plan sessionPlan, c store.Chat) chat.Launch {
	launch.Effort = cmp.Or(c.Effort, launch.Effort)
	if !launch.Fallback && c.Model != "" && c.Model != launch.ModelName && plan.teammate.Offers(c.Model) {
		launch.Model = harness.ChatModel(plan.harness, plan.provider, c.Model)
		launch.ModelName = c.Model
	}
	return launch
}

// chatLaunchFor plans the agent of an existing chat.
func (s *Server) chatLaunchFor(ctx context.Context, envID, chatID string) (chat.Launch, error) {
	return s.ChatRelaunch(ctx, envID, chatID, "")
}

// ChatRelaunch is chat.Service.Relaunch: it plans the agent of an existing chat, on the model
// asked when there is one, else on the chat's.
func (s *Server) ChatRelaunch(ctx context.Context, envID, chatID, asked string) (chat.Launch, error) {
	c, err := s.Store.Chat(ctx, envID, chatID)
	if err != nil {
		return chat.Launch{}, apiError(err)
	}
	sb, err := s.sessionSandbox(ctx, envID, c.SandboxID)
	if err != nil {
		return chat.Launch{}, err
	}
	on, err := s.chatHarness(ctx, c)
	if err != nil {
		return chat.Launch{}, err
	}
	launch, plan, err := s.chatPlan(ctx, sb, on)
	if err != nil {
		return launch, err
	}
	if asked != "" {
		c.Model = asked
	}
	launch = chatModel(launch, plan, c)
	launch.Asked = asked
	return launch, nil
}

// chatHarness is which of its teammate's harnesses an existing chat runs on now
// (store.Teammate.ForChat). One the teammate no longer runs is refused.
func (s *Server) chatHarness(ctx context.Context, c store.Chat) (string, error) {
	tm, err := s.Store.Teammate(ctx, c.EnvironmentID, c.TeammateID)
	if err != nil {
		return "", apiError(err)
	}
	if _, ok := tm.ForChat(c); !ok {
		return "", apiError(chat.ErrOtherHarness(c.Harness))
	}
	if _, ok := tm.On(c.HarnessID); !ok {
		return "", nil
	}
	return c.HarnessID, nil
}

// FileList is a directory of a sandbox's workspace.
type FileList struct {
	Entries   []agentproto.FileEntry `json:"entries"`
	Truncated bool                   `json:"truncated,omitempty" doc:"More than 1,000 entries"`
}

// FileIndex is the files of a sandbox's workspace, for mentions.
type FileIndex struct {
	Paths     []string `json:"paths" doc:"Relative to /workspace"`
	Changed   []string `json:"changed" doc:"Those git reports changed or untracked"`
	Truncated bool     `json:"truncated,omitempty" doc:"More than 20,000 paths"`
}

// GitStatus is the git repositories of a sandbox's workspace.
type GitStatus struct {
	Repos     []agentproto.GitRepo `json:"repos"`
	Truncated bool                 `json:"truncated,omitempty" doc:"More than 50 repositories"`
}

// GitDiff is one change's diff.
type GitDiff struct {
	Diff      string `json:"diff" doc:"A unified diff; empty when there is no change"`
	Truncated bool   `json:"truncated,omitempty" doc:"Cut at 512 KiB"`
}

// olderGuest says what a guest from before an op it doesn't know needs, so that the user can
// do what: a restart, which brings this Studio's agent.
func olderGuest(err error, what string) error {
	if msg := err.Error(); strings.Contains(msg, "unknown files op") || strings.Contains(msg, "unknown files root") {
		return huma.Error409Conflict("restart the sandbox to " + what + ": its agent is from an older Studio")
	}
	return err
}

// FileSpace is the free space on the disk of a folder of the workspace.
type FileSpace struct {
	Free int64 `json:"free" doc:"Bytes the sandbox's user may still write there"`
}

// FileContent is a file of a sandbox's workspace.
type FileContent struct {
	Size       int64  `json:"size"`
	MimeType   string `json:"mimeType,omitempty"`
	Data       []byte `json:"data,omitempty" doc:"The file, base64-encoded"`
	TooLarge   bool   `json:"tooLarge,omitempty" doc:"Larger than 1 MiB"`
	Binary     bool   `json:"binary,omitempty" doc:"Neither text nor a shown image type"`
	Unreadable bool   `json:"unreadable,omitempty" doc:"The sandbox's agent user can't read it"`
}

// workspaceFiles asks the guest for a directory or file. Its refusals (a missing path, a
// symlink, an invalid path) are the caller's mistakes.
func (s *Server) workspaceFiles(ctx context.Context, envID, id string, req agentproto.FilesRequest) (agentproto.FilesReply, error) {
	chats, err := s.chats()
	if err != nil {
		return agentproto.FilesReply{}, err
	}
	if _, err := s.sessionSandbox(ctx, envID, id); err != nil {
		return agentproto.FilesReply{}, err
	}
	reply, err := chats.Files(ctx, id, req)
	switch {
	case err == nil && reply.Root != req.Root && req.Op != agentproto.FilesIndex:
		// A guest from before roots answers for /workspace whatever was asked.
		return agentproto.FilesReply{}, huma.Error409Conflict("restart the sandbox to browse outside /workspace: its agent is from an older Studio")
	case err == nil:
		return reply, nil
	case errors.Is(err, agentchan.ErrNotConnected), ctx.Err() != nil:
		return reply, apiError(err)
	case strings.Contains(err.Error(), "unknown files root"):
		// A guest from before the whole computer's root knows /workspace and /tmp only.
		return reply, olderGuest(err, "browse outside /workspace")
	}
	return reply, huma.Error422UnprocessableEntity(err.Error())
}

// filesRoot is the agentproto root of the root query parameter.
func filesRoot(root string) string {
	switch root {
	case "tmp":
		return agentproto.FilesRootTmp
	case "fs":
		return agentproto.FilesRootFS
	}
	return ""
}

func orEmpty[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// ChatTerminal is the tmux session a chat continues in.
type ChatTerminal struct {
	Session string `json:"session" doc:"The tmux session's name; attach to it like any agent session"`
}

// --- streaming ------------------------------------------------------------------------

// chatImage serves a picture an agent's message shows (?src= as the message writes it), copied
// out of its sandbox, or one attached to the user's message (?src=attachment:<index>), kept as
// it was sent (chat/images.go). One that can't be shown is a 404 whose text says why.
func (s *Server) chatImage(w http.ResponseWriter, r *http.Request) {
	chats, err := s.chats()
	if err != nil {
		http.Error(w, "chats are not available", http.StatusServiceUnavailable)
		return
	}
	file, mimeType, err := chats.Image(r.Context(), r.PathValue("env"), r.PathValue("chat"), r.PathValue("item"), r.URL.Query().Get("src"))
	// Why a picture can't be shown changes, as when its computer starts.
	w.Header().Set("Cache-Control", "no-store")
	switch {
	case chat.IsImageError(err):
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	case errors.Is(err, store.ErrNotFound):
		http.Error(w, "the message shows no such picture", http.StatusNotFound)
		return
	case err != nil:
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	f, err := os.Open(file)
	if err != nil {
		http.Error(w, "the picture is gone", http.StatusNotFound)
		return
	}
	defer f.Close()
	h := w.Header()
	h.Set("Content-Type", mimeType)
	h.Set("Cache-Control", "private, max-age=86400")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'")
	http.ServeContent(w, r, "", time.Time{}, f)
}

// streamChat sends a chat's changes as server-sent events: every turn and item changed
// after the rev in ?after= or Last-Event-ID, then live changes. Events are `chat`
// (store.Chat, first and whenever its state, title or session changes), `turn`
// (chat.Turn), `item` (chat.Item) and `queue` ([]chat.QueuedPrompt, first and whenever the
// prompts waiting for the running turn change); each carries a rev as the event ID, so a
// reconnect resumes where it left off. The stream ends when the chat is deleted. The web UI
// follows its chats over its socket instead (live.go), with the same events.
func (s *Server) streamChat(w http.ResponseWriter, r *http.Request) {
	chats, err := s.chats()
	if err != nil {
		http.Error(w, "chats are not available", http.StatusServiceUnavailable)
		return
	}
	var after int64
	if v := r.URL.Query().Get("after"); v != "" {
		after, err = strconv.ParseInt(v, 10, 64)
	} else if v := r.Header.Get("Last-Event-ID"); v != "" {
		after, err = strconv.ParseInt(v, 10, 64)
	}
	if err != nil || after < 0 {
		http.Error(w, "after must be a rev", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	feed, err := s.openChatFeed(ctx, chats, r.PathValue("env"), r.PathValue("chat"), after)
	if errors.Is(err, store.ErrNotFound) {
		http.Error(w, "no such chat", http.StatusNotFound)
		return
	} else if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer feed.close()
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	rc := http.NewResponseController(w)
	fmt.Fprint(w, "retry: 2000\n\n")
	ping := time.NewTicker(20 * time.Second)
	defer ping.Stop()
	for {
		feed.emit(func(event string, rev int64, v any) { writeEvent(w, event, rev, v) })
		if rc.Flush() != nil {
			return
		}
	wait:
		for {
			select {
			case <-ctx.Done():
				return
			case <-ping.C:
				fmt.Fprint(w, ": ping\n\n")
				if rc.Flush() != nil {
					return
				}
			case <-feed.wake:
				break wait
			}
		}
		if feed.read(ctx) != nil {
			return
		}
	}
}

// chatFeed reads a chat's changes for a stream of its events: everything after a rev, then
// what each change of the chat brings. streamChat sends them as SSE, and the UI's socket
// beside the other chats its tab follows (live.go).
type chatFeed struct {
	store   *store.Store
	chats   *chat.Service
	env, id string
	// wake receives after each change of the chat; stop ends the watch.
	wake <-chan struct{}
	stop func()
	// after is the rev the next read starts after.
	after int64
	// What the last read found, until emit hands it over.
	c     store.Chat
	turns []store.ChatTurn
	items []store.ChatItem
	sent  *store.Chat // a copy: c is overwritten by each read
	queue []chat.QueuedPrompt
}

// openChatFeed watches the chat, then reads what changed after after, so that no change falls
// between the two. A chat that doesn't exist is store.ErrNotFound.
func (s *Server) openChatFeed(ctx context.Context, chats *chat.Service, envID, chatID string, after int64) (*chatFeed, error) {
	wake, stop := chats.Watch(chatID)
	f := &chatFeed{store: s.Store, chats: chats, env: envID, id: chatID, wake: wake, stop: stop, after: after}
	if err := f.read(ctx); err != nil {
		stop()
		return nil, err
	}
	return f, nil
}

func (f *chatFeed) close() { f.stop() }

// read reads what changed since the last read; a deleted chat is store.ErrNotFound.
func (f *chatFeed) read(ctx context.Context) error {
	var err error
	f.c, f.turns, f.items, err = f.store.ChatChanges(ctx, f.env, f.id, f.after)
	return err
}

// emit hands what the last read found to send: turns and items in rev order, so the last rev
// sent is a safe place to resume; then the chat, when it is new to the stream or its state,
// title or session changed, since its rev covers everything read with it; then the waiting
// prompts, which aren't part of the log, when they changed.
func (f *chatFeed) emit(send func(event string, rev int64, v any)) {
	for len(f.turns) > 0 || len(f.items) > 0 {
		if len(f.items) == 0 || (len(f.turns) > 0 && f.turns[0].Rev <= f.items[0].Rev) {
			send("turn", f.turns[0].Rev, chat.TurnView(f.turns[0]))
			f.turns = f.turns[1:]
		} else {
			send("item", f.items[0].Rev, chat.ItemView(f.items[0]))
			f.items = f.items[1:]
		}
	}
	c := f.c
	if f.sent == nil || c.State != f.sent.State || c.Title != f.sent.Title || c.Harness != f.sent.Harness || c.HarnessID != f.sent.HarnessID || c.ACPSessionID != f.sent.ACPSessionID {
		send("chat", c.Rev, c)
		f.sent = &c
	}
	f.after = max(f.after, c.Rev)
	if q := f.chats.Queued(f.id); f.queue == nil || !slices.EqualFunc(q, f.queue, sameQueued) {
		send("queue", f.after, q)
		f.queue = q
	}
}

// sameQueued reports whether a waiting prompt shows as it did: the reason it couldn't go is
// set and cleared while its ID stays.
func sameQueued(a, b chat.QueuedPrompt) bool {
	return a.ID == b.ID && a.Text == b.Text && a.Error == b.Error && a.QueuedAt.Equal(b.QueuedAt) &&
		slices.Equal(a.Attachments, b.Attachments)
}

func writeEvent(w http.ResponseWriter, event string, rev int64, v any) {
	data, _ := json.Marshal(v)
	fmt.Fprintf(w, "event: %s\nid: %d\ndata: %s\n\n", event, rev, data)
}
