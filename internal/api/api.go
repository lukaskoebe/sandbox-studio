// Package api implements the Studio HTTP API under /api. Operations are declared with huma,
// which also produces the OpenAPI document the web client's types are generated from.
package api

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"github.com/lukaskoebe/sandbox-studio/internal/agentchan"
	"github.com/lukaskoebe/sandbox-studio/internal/agentmem"
	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/apps"
	"github.com/lukaskoebe/sandbox-studio/internal/browser"
	"github.com/lukaskoebe/sandbox-studio/internal/budget"
	"github.com/lukaskoebe/sandbox-studio/internal/caddyrule"
	"github.com/lukaskoebe/sandbox-studio/internal/chat"
	"github.com/lukaskoebe/sandbox-studio/internal/configrepo"
	"github.com/lukaskoebe/sandbox-studio/internal/connected"
	"github.com/lukaskoebe/sandbox-studio/internal/decisions"
	"github.com/lukaskoebe/sandbox-studio/internal/envrepo"
	"github.com/lukaskoebe/sandbox-studio/internal/events"
	"github.com/lukaskoebe/sandbox-studio/internal/fallback"
	"github.com/lukaskoebe/sandbox-studio/internal/gateway"
	"github.com/lukaskoebe/sandbox-studio/internal/gitdefault"
	"github.com/lukaskoebe/sandbox-studio/internal/gitreview"
	"github.com/lukaskoebe/sandbox-studio/internal/harnessupdates"
	"github.com/lukaskoebe/sandbox-studio/internal/hostdisk"
	"github.com/lukaskoebe/sandbox-studio/internal/hostlogins"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/jobs"
	"github.com/lukaskoebe/sandbox-studio/internal/lead"
	"github.com/lukaskoebe/sandbox-studio/internal/login"
	"github.com/lukaskoebe/sandbox-studio/internal/mcp"
	"github.com/lukaskoebe/sandbox-studio/internal/memory"
	"github.com/lukaskoebe/sandbox-studio/internal/memrepo"
	"github.com/lukaskoebe/sandbox-studio/internal/nextstep"
	"github.com/lukaskoebe/sandbox-studio/internal/notify"
	"github.com/lukaskoebe/sandbox-studio/internal/policy"
	"github.com/lukaskoebe/sandbox-studio/internal/preview"
	"github.com/lukaskoebe/sandbox-studio/internal/reminders"
	"github.com/lukaskoebe/sandbox-studio/internal/remote"
	"github.com/lukaskoebe/sandbox-studio/internal/runtime"
	"github.com/lukaskoebe/sandbox-studio/internal/sandboxes"
	"github.com/lukaskoebe/sandbox-studio/internal/secrets"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/tasks"
	"github.com/lukaskoebe/sandbox-studio/internal/teammates"
	"github.com/lukaskoebe/sandbox-studio/internal/templatespec"
	"github.com/lukaskoebe/sandbox-studio/internal/version"
	"github.com/lukaskoebe/sandbox-studio/internal/webauth"
)

// Server holds what the handlers need.
type Server struct {
	Store *store.Store
	// Waiters wakes the actions held for an approval when the user answers it; nil wakes
	// nobody, and they read the answer within a second.
	Waiters *approvals.Waiters
	// Decisions tells the agents of the answers they had stopped waiting for; nil tells nobody.
	Decisions *decisions.Service
	Builds    BuildService
	Sandboxes *sandboxes.Manager
	lines     summaryLines // of requests that wait, for your other Studios
	Policy    *policy.Engine
	Vault     *secrets.Vault
	Bus       *events.Bus
	Conns     *gateway.ConnLog
	Records   *gateway.Recorder // recordings of intercepted traffic; nil answers 503
	Caddy     *caddyrule.Engine // checks Caddyfiles; without it, caddy rules are refused
	Auth      *webauth.Auth
	// PreviewLogins are the basic auth sign-ins given for previews; nil answers 503.
	PreviewLogins *preview.Logins
	Memory        *memory.Service
	AgentMem      *agentmem.Service // memory in agent sessions; its endpoints answer 503 without it
	MemRepo       *memrepo.Service  // memory kept in the teammates' Studio repositories; nil: none is
	// SettingsRepo keeps teammates' settings in their Studio repositories (internal/configrepo);
	// nil: they live in the database.
	SettingsRepo *configrepo.Service
	// EnvRepo keeps environments' settings in their own repositories (internal/envrepo); nil:
	// they live in the database.
	EnvRepo *envrepo.Service
	// GitDefault moves teammates and environments into git by default; nil: they stay where they
	// are made.
	GitDefault *gitdefault.Service
	Lead       *lead.Service // writes the environments' days; its endpoints answer 503 without it
	Log        *slog.Logger
	Addr       string       // the address Studio listens on, used to build preview URLs
	Guest      SessionGuest // agent sessions' guest channel; Sandboxes.Hub when nil
	// Integrations settle the approvals they raise; Git is the git review remote among them.
	Integrations integrations.Set
	Git          *gitreview.Service
	Browser      *browser.Service // the browser broker; its endpoints answer 503 without it
	System       System
	// HostGit reads the host's git identity (HostGitIdentity); without it the host has none.
	HostGit func(context.Context) GitIdentity
	// HostLogins finds the CLIs' logins on the host (docs/host-logins.md); without it the host
	// has none.
	HostLogins *hostlogins.Finder
	Chats      *chat.Service // its endpoints answer 503 without it
	// Login runs the subscription sign-ins; their endpoints answer 503 without it. See docs/design/remote-access.md.
	Login *login.Service
	// TaskRuns starts the runs of scheduled tasks for Run now; it answers 503 without it.
	TaskRuns TaskRunner
	// Budget keeps the teammates' turns of the day (internal/budget): watch news and reminders
	// spend them, and the teammate's settings show and set them; nil counts none, and the
	// turn budget endpoints answer 503.
	Budget *budget.Service
	// Answers knows which AI providers are at a limit or down; nil keeps chats off their
	// teammates' fallbacks.
	Answers *fallback.Watch
	// Reminders keeps the reminders agents set with `studio remind` (internal/reminders); nil
	// answers 503 to Cancel.
	Reminders *reminders.Service
	// NextSteps settles the steps agents set with `studio next` (internal/nextstep) as their
	// teammate's level changes; nil has none.
	NextSteps *nextstep.Service
	// ModelsClient lists the models of OpenAI-compatible endpoints; nil dials public addresses
	// only.
	ModelsClient *http.Client
	// HarnessReleases finds the harnesses' newest releases, for updating one in a computer;
	// GET /api/harnesses/{harness}/release answers 501 without it.
	HarnessReleases HarnessReleases
	// HarnessUpdates keeps the coding agents up to date (internal/harnessupdates); its endpoints
	// answer 503 without it.
	HarnessUpdates *harnessupdates.Service
	// MCP serves the MCP servers Studio owns (docs/mcp.md); the /mcp endpoints answer 501
	// without it.
	MCP *mcp.Service
	// Jobs records the jobs agents start (docs/agent-cli.md#jobs); its endpoints answer 503
	// without it.
	Jobs *jobs.Service
	// Apps are the small tools teammates keep for the user (docs/design/apps.md); its endpoints
	// answer 503 without it.
	Apps *apps.Service
	// Reach says why no sandbox can make the connections a rule allows (Rule.Unreachable), or
	// reach some addresses a local network entry lists (PrivateHost.Unreachable); nil leaves
	// both without warnings.
	Reach interface {
		Unreachable(context.Context, store.Rule) string
		PrivateHostUnreachable(store.PrivateHost) string
	}
	// Templates removes an environment's template images when it is deleted, after its
	// records; nil has none to remove.
	Templates interface {
		DeleteEnvironment(ctx context.Context, env string) error
	}
	// Remote is remote access: its settings, pairings and devices; its
	// endpoints answer 503 without it. See docs/design/remote-access.md.
	Remote *remote.Server
	// Studios are the ones on other computers that this one connects to (internal/connected); its
	// endpoints answer 503 without it.
	Studios *connected.Service
	// Notify tells the user elsewhere that something needs them (internal/notify); its
	// endpoints answer 503 without it.
	Notify *notify.Service
	// artifactGrants are the addresses artifacts are served at for the viewer (artifacts.go).
	artifactGrants artifactGrants
	// deleting runs one environment delete at a time, so two can't both see a second
	// environment and leave none.
	deleting sync.Mutex
}

// BuildService is the optional durable template-build backend. Keeping this
// interface narrow lets the API depend on the worker's public operations only.
type BuildService interface {
	Submit(context.Context, string, string) (store.BuildJob, bool, error)
	Cancel(context.Context, string, string) (store.BuildJob, error)
}

// Register adds the API operations and websocket endpoints to mux.
func (s *Server) Register(mux *http.ServeMux) huma.API {
	api := humago.New(mux, config())
	// What the user changes in memory through the API is committed by the user, for a teammate
	// whose memory lives in its repository (internal/memrepo).
	api.UseMiddleware(func(hc huma.Context, next func(huma.Context)) {
		next(huma.WithContext(hc, memrepo.WithCommitter(hc.Context(), memrepo.Committer{By: memrepo.ByUser})))
	})
	api.UseMiddleware(s.envEditMiddleware(api))
	api.OpenAPI().OnAddOperation = append(api.OpenAPI().OnAddOperation, addTier)
	s.registerEnvironments(api)
	s.registerBuilds(api)
	s.registerSandboxes(api)
	s.registerLineage(api)
	s.registerTemplates(api)
	s.registerTemplateSources(api)
	s.registerCheckpoints(api)
	s.registerReviewFeedback(api)
	s.registerReviewHead(api)
	s.registerOpenPullRequest(api)
	s.registerGitRules(api)
	s.registerPushPullRequest(api)
	s.registerPushAgain(api)
	s.registerCommitDiff(api)
	s.registerDiffBlobs(api)
	s.registerSessionLines(api)
	s.registerTransfers(api)
	s.registerMerges(api)
	s.registerExports(api, mux)
	s.registerRawFile(api, mux)
	s.registerUploads(api, mux)
	s.registerPreviews(api)
	s.registerTools(api)
	s.registerClaudeSignIn(api)
	s.registerStudioModel(api)
	s.registerNetwork(api)
	s.registerPrivateHosts(api)
	s.registerSecrets(api)
	s.registerMCP(api)
	s.registerMCPCatalog(api)
	s.registerMemory(api)
	s.registerMemoryAgent(api)
	s.registerLead(api)
	s.registerMemoryDream(api)
	s.registerTeammates(api)
	s.registerStudioRepo(api, mux)
	s.registerActivityDownload(api, mux)
	s.registerArtifacts(api, mux)
	s.registerMemoryStorage(api)
	s.registerSettingsStorage(api)
	s.registerEnvironmentRepo(api, mux)
	s.registerProviderModels(api)
	s.registerTasks(api)
	s.registerRoutines(api)
	s.registerTurns(api)
	s.registerFallback(api)
	s.registerReminders(api)
	s.registerOnItsOwn(api)
	s.registerTimeline(api)
	s.registerLogins(api)
	s.registerSessions(api)
	s.registerForges(api)
	s.registerForgeRepositories(api)
	s.registerSystem(api)
	s.registerDiagnostics(api, mux)
	s.registerNotify(api)
	s.registerWebSessions(api)
	s.registerHostLogins(api)
	s.registerFolders(api)
	s.registerGitIdentity(api)
	s.registerBrowser(api)
	s.registerBrowserComputerFiles(api)
	s.registerChats(api)
	s.registerJobs(api)
	s.registerApps(api)
	s.registerSetup(api)
	s.registerOnboarding(api)
	s.registerRemote(api)
	s.registerStudios(api)
	mux.HandleFunc("GET /api/events", s.streamEvents)
	mux.HandleFunc("GET /api/live", s.live)
	mux.HandleFunc("GET "+mcp.CallbackPath, s.mcpCallback)
	mux.HandleFunc("GET /api/environments/{env}/chats/{chat}/stream", s.streamChat)
	mux.HandleFunc("GET /api/environments/{env}/chats/{chat}/items/{item}/image", s.chatImage)
	mux.HandleFunc("GET /api/environments/{env}/approvals/{id}/pictures/{n}", s.approvalPicture)
	mux.HandleFunc("GET /api/environments/{env}/approvals/{id}/files/{n}", s.callFile)
	mux.HandleFunc("GET /api/environments/{env}/sandboxes/{id}/terminals/{name}/attach", s.attachTerminal)
	mux.HandleFunc("GET /api/environments/{env}/providers/{id}/login/terminal", s.attachLoginTerminal)
	mux.HandleFunc("GET /api/environments/{env}/teammates/{teammate}/browser/live", s.browserLive)
	mux.HandleFunc("GET /api/environments/{env}/mcp/{id}/login/{attempt}/window/live", s.mcpWindowLive)
	mux.HandleFunc("GET /api/environments/{env}/mcp/{id}/companions/{name}/terminal", s.attachCompanionTerminal)
	mux.HandleFunc("GET /api/environments/{env}/teammates/{teammate}/browser/frame", s.browserFrame)
	mux.HandleFunc("GET /api/environments/{env}/teammates/{teammate}/browser/actions/{id}/screenshot", s.browserScreenshot)
	return api
}

// OpenAPI returns the API description without needing a running server.
func OpenAPI() *huma.OpenAPI {
	return (&Server{}).Register(http.NewServeMux()).OpenAPI()
}

func config() huma.Config {
	c := huma.DefaultConfig("Sandbox Studio", version.Version)
	c.OpenAPIPath = "/api/openapi"
	c.DocsPath = ""
	c.SchemasPath = ""
	c.CreateHooks = nil // no $schema links in responses
	return c
}

// --- health and environments --------------------------------------------------------

// Health is the server status.
type Health struct {
	Status  string    `json:"status" enum:"ok"`
	Version string    `json:"version"`
	Started time.Time `json:"started" doc:"When this Studio process started: a restart changes it"`
}

// started is when this process started.
var started = time.Now().UTC()

type envPath struct {
	Env string `path:"env" doc:"Environment ID"`
}

func (s *Server) registerEnvironments(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "getHealth", Method: http.MethodGet, Path: "/api/health", Tags: []string{"system"},
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body Health }, error) {
		return &struct{ Body Health }{Health{Status: "ok", Version: version.Version, Started: started}}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "listEnvironments", Method: http.MethodGet, Path: "/api/environments", Tags: []string{"environments"},
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body []store.Environment }, error) {
		envs, err := s.Store.Environments(ctx)
		return &struct{ Body []store.Environment }{envs}, apiError(err)
	})

	type createEnv struct {
		Body struct {
			Name string `json:"name" minLength:"1" maxLength:"64"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "createEnvironment", Method: http.MethodPost, Path: "/api/environments", Tags: []string{"environments"},
		DefaultStatus: http.StatusCreated,
	}, func(ctx context.Context, in *createEnv) (*struct{ Body store.Environment }, error) {
		env, err := s.Store.CreateEnvironment(ctx, in.Body.Name)
		s.GitDefault.Kick()
		return &struct{ Body store.Environment }{env}, apiError(err)
	})

	type renameEnv struct {
		Env  string `path:"env" doc:"Environment ID"`
		Body struct {
			Name string `json:"name" minLength:"1" maxLength:"64"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "renameEnvironment", Method: http.MethodPatch, Path: "/api/environments/{env}", Tags: []string{"environments"},
		Description: "Renames the environment. Its ID, and so its sandboxes and links, stay the same.",
	}, func(ctx context.Context, in *renameEnv) (*struct{ Body store.Environment }, error) {
		name := strings.TrimSpace(in.Body.Name)
		if name == "" {
			return nil, huma.Error422UnprocessableEntity("the name is empty")
		}
		env, err := s.Store.RenameEnvironment(ctx, in.Env, name)
		return &struct{ Body store.Environment }{env}, apiError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "deleteEnvironment", Method: http.MethodDelete, Path: "/api/environments/{env}", Tags: []string{"environments"},
		Summary: "Delete an environment",
		Description: "Deletes the environment with everything in it: its computers with their VMs, disks and checkpoints, templates, teammates, providers, " +
			"secrets, rules, forges, chats, memory and history. It can't be undone. The last environment can't be deleted, nor one whose computers are busy, " +
			"or with a template build or an import running: that answers 409.",
		DefaultStatus: http.StatusNoContent,
	}, func(ctx context.Context, in *struct {
		Env string `path:"env" doc:"Environment ID"`
	}) (*struct{}, error) {
		return nil, s.deleteEnvironment(context.WithoutCancel(ctx), in.Env)
	})
}

// deleteEnvironment removes an environment's computers, then its records and template images.
func (s *Server) deleteEnvironment(ctx context.Context, envID string) error {
	s.deleting.Lock()
	defer s.deleting.Unlock()
	if _, err := s.Store.Environment(ctx, envID); err != nil {
		return apiError(err)
	}
	envs, err := s.Store.Environments(ctx)
	if err != nil {
		return err
	}
	if len(envs) <= 1 {
		return huma.Error409Conflict("the last environment can't be deleted; create another first")
	}
	err = s.Sandboxes.DeleteEnvironment(ctx, envID, func(ctx context.Context) error {
		// Records first: template files without records are leftovers the registry removes
		// at the next start, while records without files would be templates that can't start.
		if err := s.Store.DeleteEnvironment(ctx, envID); err != nil {
			return err
		}
		if s.Templates != nil {
			if err := s.Templates.DeleteEnvironment(ctx, envID); err != nil {
				s.Log.Warn("the template images of a deleted environment stay until Studio restarts", "environment", envID, "err", err)
			}
		}
		if s.Git != nil {
			if err := s.Git.RemoveStudioRepos(envID); err != nil {
				s.Log.Warn("the Studio repositories of a deleted environment stay", "environment", envID, "err", err)
			}
		}
		return nil
	})
	if errors.Is(err, sandboxes.ErrBusy) {
		return huma.Error409Conflict(err.Error())
	}
	if err != nil {
		return apiError(err)
	}
	s.Log.Info("environment deleted", "environment", envID)
	return nil
}

// --- sandboxes ------------------------------------------------------------------------

type sandboxPath struct {
	Env string `path:"env" doc:"Environment ID"`
	ID  string `path:"id" doc:"Sandbox ID"`
}

type sandboxOut struct{ Body sandboxes.View }

// PreviewPort is a listening guest port and the URL that reaches it.
type PreviewPort struct {
	Port int    `json:"port"`
	URL  string `json:"url"`
	Name string `json:"name,omitempty" doc:"What the teammate calls what runs there, or the job that serves it"`
}

// StoppedPort names what stopping a port stopped.
type StoppedPort struct {
	Programs []string `json:"programs" doc:"The names of the programs that listened on the port"`
}

type portPath struct {
	Env  string `path:"env" doc:"Environment ID"`
	ID   string `path:"id" doc:"Sandbox ID"`
	Port int    `path:"port" minimum:"1" maximum:"65535"`
}

func (s *Server) registerSandboxes(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "listSandboxes", Method: http.MethodGet, Path: "/api/environments/{env}/sandboxes", Tags: []string{"sandboxes"},
	}, func(ctx context.Context, in *envPath) (*struct{ Body []sandboxes.View }, error) {
		list, err := s.Sandboxes.List(ctx, in.Env)
		return &struct{ Body []sandboxes.View }{list}, apiError(err)
	})

	type createIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		Body sandboxes.CreateRequest
	}
	huma.Register(api, huma.Operation{
		OperationID: "createSandbox", Method: http.MethodPost, Path: "/api/environments/{env}/sandboxes", Tags: []string{"sandboxes"},
		DefaultStatus: http.StatusCreated,
		Description:   "Returns at once with the sandbox in state creating. Its VM is created and booted in the background: the view's progress names the step, and a failed create stays as a failed sandbox until it is deleted. The sandboxes topic of /api/events announces each change.",
	}, func(ctx context.Context, in *createIn) (*sandboxOut, error) {
		if _, err := s.Store.Environment(ctx, in.Env); err != nil {
			return nil, apiError(err)
		}
		if err := s.checkTeammate(ctx, in.Env, in.Body.TeammateID); err != nil {
			return nil, err
		}
		// Booting continues even if the client goes away; the manager rolls back on failure.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Minute)
		defer cancel()
		v, err := s.Sandboxes.Create(ctx, in.Env, in.Body)
		return &sandboxOut{v}, apiError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "getSandbox", Method: http.MethodGet, Path: "/api/environments/{env}/sandboxes/{id}", Tags: []string{"sandboxes"},
	}, func(ctx context.Context, in *sandboxPath) (*sandboxOut, error) {
		v, err := s.Sandboxes.Get(ctx, in.Env, in.ID)
		return &sandboxOut{v}, apiError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "startSandbox", Method: http.MethodPost, Path: "/api/environments/{env}/sandboxes/{id}/start", Tags: []string{"sandboxes"},
	}, func(ctx context.Context, in *sandboxPath) (*sandboxOut, error) {
		v, err := s.Sandboxes.Start(context.WithoutCancel(ctx), in.Env, in.ID)
		return &sandboxOut{v}, apiError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "repairSandboxVM", Method: http.MethodPost, Path: "/api/environments/{env}/sandboxes/{id}/repair-vm", Tags: []string{"sandboxes"},
		Summary: "Give a sandbox whose VM microsandbox lost a new record around its disks, and start it",
		Description: "For a sandbox with status absent and repairable set: microsandbox's database lost the VM's record, while the disks are still on hand. " +
			"Studio has microsandbox make the VM again the way it made it, swaps in the kept disks unchanged, and starts it.",
	}, func(ctx context.Context, in *sandboxPath) (*sandboxOut, error) {
		v, err := s.Sandboxes.RepairVM(context.WithoutCancel(ctx), in.Env, in.ID)
		return &sandboxOut{v}, apiError(err)
	})

	type disksToMoveOut struct {
		Body struct {
			Sandboxes []sandboxes.DiskMove `json:"sandboxes" nullable:"false" doc:"Every sandbox, in every environment, and every VM Studio drives itself, whose disks microsandbox keeps in its old layout"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "listDisksToMove", Method: http.MethodGet, Path: "/api/system/move-disks", Tags: []string{"sandboxes"},
		Summary:     "What moveSandboxDisks would move",
		Description: "Empty unless microsandbox refuses to start or copy a sandbox until its disks move to its new layout, as on macOS after the update to microsandbox 0.7.15. It answers from what microsandbox said in the last 30 seconds.",
	}, func(ctx context.Context, _ *struct{}) (*disksToMoveOut, error) {
		list, err := s.Sandboxes.DisksToMove(ctx)
		out := &disksToMoveOut{}
		out.Body.Sandboxes = list
		if out.Body.Sandboxes == nil {
			out.Body.Sandboxes = []sandboxes.DiskMove{}
		}
		return out, apiError(err)
	})
	type moveDisksIn struct {
		Body struct {
			WritersStopped bool `json:"writersStopped" doc:"The person's word that no Studio or msb from before the update still runs, here or with another microsandbox home, and that none starts until the move ends"`
		}
	}
	type moveDisksOut struct {
		Body struct {
			Moved []sandboxes.MovedDisks `json:"moved" nullable:"false" doc:"Each sandbox whose disks were to move, by name, with why it failed if it did"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "moveSandboxDisks", Method: http.MethodPost, Path: "/api/system/move-disks", Tags: []string{"sandboxes"},
		Summary: "Move the disks microsandbox keeps in its old layout, for every sandbox listDisksToMove lists",
		Description: "microsandbox 0.7.12 and later won't start or copy a sandbox whose disks are in the layout from before, and on macOS move them only when told that nothing from before the upgrade still writes to them. " +
			"Studio holds every such sandbox, in every environment, and the VMs it drives itself, such as teammates' browsers, stops the ones that run, has microsandbox move each one's disks, keeping the originals, and starts again the sandboxes that ran; its own VMs start when it next needs them. " +
			"It answers when all are done; a sandbox that fails is listed with its error and the others go on.",
	}, func(ctx context.Context, in *moveDisksIn) (*moveDisksOut, error) {
		moved, err := s.Sandboxes.MoveDisks(context.WithoutCancel(ctx), in.Body.WritersStopped)
		out := &moveDisksOut{}
		out.Body.Moved = moved
		if out.Body.Moved == nil {
			out.Body.Moved = []sandboxes.MovedDisks{}
		}
		return out, apiError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "stopSandbox", Method: http.MethodPost, Path: "/api/environments/{env}/sandboxes/{id}/stop", Tags: []string{"sandboxes"},
	}, func(ctx context.Context, in *sandboxPath) (*sandboxOut, error) {
		v, err := s.Sandboxes.Stop(context.WithoutCancel(ctx), in.Env, in.ID)
		return &sandboxOut{v}, apiError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "suspendSandbox", Method: http.MethodPost, Path: "/api/environments/{env}/sandboxes/{id}/suspend", Tags: []string{"sandboxes"},
	}, func(ctx context.Context, in *sandboxPath) (*sandboxOut, error) {
		v, err := s.Sandboxes.Suspend(context.WithoutCancel(ctx), in.Env, in.ID)
		return &sandboxOut{v}, apiError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "resumeSandbox", Method: http.MethodPost, Path: "/api/environments/{env}/sandboxes/{id}/resume", Tags: []string{"sandboxes"},
	}, func(ctx context.Context, in *sandboxPath) (*sandboxOut, error) {
		v, err := s.Sandboxes.Resume(context.WithoutCancel(ctx), in.Env, in.ID)
		return &sandboxOut{v}, apiError(err)
	})

	type resizeSandboxIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		ID   string `path:"id" doc:"Sandbox ID"`
		Body sandboxes.ResizeRequest
	}
	huma.Register(api, huma.Operation{
		OperationID: "resizeSandbox", Method: http.MethodPut, Path: "/api/environments/{env}/sandboxes/{id}/resources", Tags: []string{"sandboxes"},
		Summary:     "Set a sandbox's CPUs and memory",
		Description: "A running sandbox takes each change live where its VM's boot-time capacity allows. The rest, and every change to a stopped or suspended sandbox, applies on its next start; applied says which, per resource, and liveCpus and liveMemoryMiB what the running VM has meanwhile. restart restarts a running sandbox so a waiting change applies now; dryRun only answers applied.",
	}, func(ctx context.Context, in *resizeSandboxIn) (*struct{ Body sandboxes.Resized }, error) {
		v, err := s.Sandboxes.Resize(context.WithoutCancel(ctx), in.Env, in.ID, in.Body)
		if errors.Is(err, sandboxes.ErrPlanUnavailable) {
			return nil, huma.Error501NotImplemented(err.Error())
		}
		return &struct{ Body sandboxes.Resized }{v}, apiError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "deleteSandbox", Method: http.MethodDelete, Path: "/api/environments/{env}/sandboxes/{id}", Tags: []string{"sandboxes"},
		DefaultStatus: http.StatusNoContent,
	}, func(ctx context.Context, in *sandboxPath) (*struct{}, error) {
		return nil, apiError(s.Sandboxes.Delete(context.WithoutCancel(ctx), in.Env, in.ID))
	})

	huma.Register(api, huma.Operation{
		OperationID: "listTerminals", Method: http.MethodGet, Path: "/api/environments/{env}/sandboxes/{id}/terminals", Tags: []string{"terminals"},
		Description: "Terminals are tmux sessions; attach over a websocket at .../terminals/{name}/attach.",
	}, func(ctx context.Context, in *sandboxPath) (*struct{ Body []sandboxes.Terminal }, error) {
		list, err := s.Sandboxes.Terminals(ctx, in.Env, in.ID)
		return &struct{ Body []sandboxes.Terminal }{list}, apiError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "listEnvironmentTerminals", Method: http.MethodGet, Path: "/api/environments/{env}/terminals", Tags: []string{"terminals"},
		Summary:     "What runs in the terminals of an environment's running sandboxes",
		Description: "For teammates' status. Studio asks the guests every 10 s while a UI tab is open, and the terminals topic of /api/events announces each change.",
	}, func(ctx context.Context, in *envPath) (*struct{ Body []sandboxes.SandboxTerminals }, error) {
		list, err := s.Sandboxes.EnvironmentTerminals(ctx, in.Env)
		return &struct{ Body []sandboxes.SandboxTerminals }{list}, apiError(err)
	})

	type terminalPath struct {
		Env  string `path:"env" doc:"Environment ID"`
		ID   string `path:"id" doc:"Sandbox ID"`
		Name string `path:"name" pattern:"^[A-Za-z0-9_-]{1,64}$"`
	}
	type renameTerminalIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		ID   string `path:"id" doc:"Sandbox ID"`
		Name string `path:"name" pattern:"^[A-Za-z0-9_-]{1,64}$"`
		Body struct {
			Title string `json:"title" maxLength:"40" doc:"The terminal's name in the UI; empty goes back to the one Studio picks"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "renameTerminal", Method: http.MethodPut, Path: "/api/environments/{env}/sandboxes/{id}/terminals/{name}/title", Tags: []string{"terminals"},
		DefaultStatus: http.StatusNoContent,
		Description:   "Names a terminal in the UI. Its tmux name, which links use, stays.",
	}, func(ctx context.Context, in *renameTerminalIn) (*struct{}, error) {
		return nil, apiError(s.Sandboxes.RenameTerminal(ctx, in.Env, in.ID, in.Name, in.Body.Title))
	})
	huma.Register(api, huma.Operation{
		OperationID: "closeTerminal", Method: http.MethodDelete, Path: "/api/environments/{env}/sandboxes/{id}/terminals/{name}", Tags: []string{"terminals"},
		DefaultStatus: http.StatusNoContent,
	}, func(ctx context.Context, in *terminalPath) (*struct{}, error) {
		return nil, apiError(s.Sandboxes.CloseTerminal(ctx, in.Env, in.ID, in.Name))
	})

	huma.Register(api, huma.Operation{
		OperationID: "listTerminalPictures", Method: http.MethodGet, Path: "/api/environments/{env}/sandboxes/{id}/terminals/{name}/pictures", Tags: []string{"terminals"},
		Summary: "The pictures of the conversation in a terminal",
		Description: "What the user pasted for the agent, what the agent looked at and what its tool calls wrote, as the hooks of Claude Code and Codex say, the latest first. " +
			"The files stay on the computer, and one can be gone since. The terminals topic of /api/events announces a new one.",
	}, func(ctx context.Context, in *terminalPath) (*struct{ Body []sandboxes.TerminalPicture }, error) {
		list, err := s.Sandboxes.TerminalPictures(ctx, in.Env, in.ID, in.Name)
		return &struct{ Body []sandboxes.TerminalPicture }{list}, apiError(err)
	})

	type portsIn struct {
		Env     string `path:"env" doc:"Environment ID"`
		ID      string `path:"id" doc:"Sandbox ID"`
		ShownAt string `header:"Studio-Shown-At" maxLength:"100" hidden:"true" doc:"Set by another Studio that shows this one, to its address there: addresses in the answer have its port"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "listPorts", Method: http.MethodGet, Path: "/api/environments/{env}/sandboxes/{id}/ports", Tags: []string{"previews"},
	}, func(ctx context.Context, in *portsIn) (*struct{ Body []PreviewPort }, error) {
		ports, err := s.Sandboxes.Ports(ctx, in.Env, in.ID)
		out := make([]PreviewPort, 0, len(ports))
		for _, p := range ports {
			out = append(out, PreviewPort{Port: p.Port, URL: s.previewURLAt(in.ID, p.Port, in.ShownAt), Name: agentproto.CleanPortName(p.Name)})
		}
		return &struct{ Body []PreviewPort }{out}, apiError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "stopPort", Method: http.MethodPost, Path: "/api/environments/{env}/sandboxes/{id}/ports/{port}/stop", Tags: []string{"previews"},
		Summary: "Stop what listens on a port, which closes its preview",
		Description: "Sends SIGTERM to the programs listening on the port, and SIGKILL to them if it still listens 5 s later. " +
			"A program run as root, such as Docker's proxy for a container's port, is left alone and the call answers 409.",
	}, func(ctx context.Context, in *portPath) (*struct{ Body StoppedPort }, error) {
		programs, err := s.Sandboxes.StopPort(ctx, in.Env, in.ID, in.Port)
		switch {
		case err == nil:
			return &struct{ Body StoppedPort }{StoppedPort{Programs: orEmpty(programs)}}, nil
		case strings.Contains(err.Error(), "unknown stream kind"):
			return nil, huma.Error409Conflict("restart the computer to close its previews here: its agent is from an older Studio")
		case errors.Is(err, store.ErrNotFound), errors.Is(err, agentchan.ErrNotConnected), ctx.Err() != nil:
			return nil, apiError(err)
		default:
			// The guest's refusal: nothing listens there, or root's program does.
			return nil, huma.Error409Conflict(err.Error())
		}
	})

	huma.Register(api, huma.Operation{
		OperationID: "getSandboxUsage", Method: http.MethodGet, Path: "/api/environments/{env}/sandboxes/{id}/usage", Tags: []string{"sandboxes"},
		Summary:     "A running sandbox's CPU and memory use",
		Description: "The runtime samples a VM every few seconds, so polling faster shows nothing new. A sandbox that doesn't run answers 409.",
	}, func(ctx context.Context, in *sandboxPath) (*struct{ Body sandboxes.ResourceUse }, error) {
		v, err := s.Sandboxes.Usage(ctx, in.Env, in.ID)
		if errors.Is(err, sandboxes.ErrUsageUnavailable) {
			return nil, huma.Error501NotImplemented(err.Error())
		}
		return &struct{ Body sandboxes.ResourceUse }{v}, apiError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "getSandboxDisks", Method: http.MethodGet, Path: "/api/environments/{env}/sandboxes/{id}/disks", Tags: []string{"sandboxes"},
		Summary: "A sandbox's disks and how full each is",
		Description: "The workspace, home, Docker and root disks with the sizes Studio made them with. While the sandbox runs, its guest says how full each is; " +
			"a sandbox that doesn't run, or a guest that doesn't answer, has the sizes alone.",
	}, func(ctx context.Context, in *sandboxPath) (*struct{ Body sandboxes.DiskUsage }, error) {
		v, err := s.Sandboxes.Disks(ctx, in.Env, in.ID)
		return &struct{ Body sandboxes.DiskUsage }{v}, apiError(err)
	})
}

// previewURLAt is a preview's address; at is where another Studio shows this one, if it does.
func (s *Server) previewURLAt(id string, port int, at string) string {
	return fmt.Sprintf("http://%d-%s.localhost:%s/", port, id, s.portAt(at))
}

// portAt is Studio's port in the browser: that of the Studio that shows this one, if any.
func (s *Server) portAt(at string) string {
	_, port, _ := net.SplitHostPort(cmp.Or(webauth.CleanShownAt(at), s.Addr))
	return port
}

// apiError maps domain errors to HTTP problems; unknown errors keep their message, since
// the only client is the local user.
func apiError(err error) error {
	var se huma.StatusError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &se):
		return err // already an answer
	case errors.Is(err, configrepo.ErrRefused):
		return huma.Error422UnprocessableEntity(err.Error())
	case errors.Is(err, store.ErrNotFound):
		return huma.Error404NotFound(err.Error())
	case errors.Is(err, store.ErrExists):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, runtime.ErrCheckpointRestoreUnavailable),
		errors.Is(err, runtime.ErrLiveCheckpointUnsupported),
		errors.Is(err, runtime.ErrRestartToUpgrade), errors.Is(err, runtime.ErrMoveDisks),
		errors.Is(err, store.ErrConflict),
		errors.Is(err, sandboxes.ErrBusy),
		errors.Is(err, sandboxes.ErrCheckpointState),
		errors.Is(err, sandboxes.ErrLifecycleState),
		errors.Is(err, sandboxes.ErrWorkspaceTooLarge), errors.Is(err, sandboxes.ErrHomeTooLarge), errors.Is(err, sandboxes.ErrDockerTooLarge),
		errors.Is(err, sandboxes.ErrTemplateWithoutHome), errors.Is(err, tasks.ErrCannotRun),
		errors.Is(err, agentchan.ErrHomeFull),
		errors.Is(err, lead.ErrPlanChanged), errors.Is(err, lead.ErrPlanClosed), errors.Is(err, lead.ErrPlanBusy):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, hostdisk.ErrLowDisk):
		return huma.NewError(http.StatusInsufficientStorage, err.Error())
	case errors.Is(err, sandboxes.ErrNoNestedVirt):
		return huma.Error422UnprocessableEntity(err.Error())
	case errors.Is(err, sandboxes.ErrTransferUnsupported), errors.Is(err, runtime.ErrRuntimeSlow):
		return huma.Error503ServiceUnavailable(err.Error())
	case errors.Is(err, agentchan.ErrNotConnected):
		return huma.Error409Conflict("the sandbox is not running or still booting")
	case errors.Is(err, chat.ErrNoImages):
		// The location tells the web that the text alone would go.
		return huma.Error422UnprocessableEntity(err.Error(), &huma.ErrorDetail{Location: "body.attachments", Message: "the agent can't take images"})
	case errors.Is(err, runtime.ErrInvalidName), errors.Is(err, sandboxes.ErrInvalidSpec), errors.Is(err, sandboxes.ErrWritersRunning),
		errors.Is(err, policy.ErrDoesNotCover), errors.Is(err, policy.ErrInvalidPattern), errors.Is(err, policy.ErrExpired),
		errors.Is(err, policy.ErrNoteTooLong), errors.Is(err, approvals.ErrLifetime), errors.Is(err, policy.ErrScanOptions),
		errors.Is(err, policy.ErrNotSite), errors.Is(err, policy.ErrNotBrowser), errors.Is(err, policy.ErrNotRequest), errors.Is(err, policy.ErrInvalidRequest),
		errors.Is(err, secrets.ErrInvalid), errors.Is(err, teammates.ErrInvalid), errors.Is(err, policy.ErrNoTeammate),
		errors.Is(err, chat.ErrInvalid), errors.Is(err, chat.ErrInvalidAnswer), errors.Is(err, chat.ErrInvalidDecision):
		return huma.Error422UnprocessableEntity(err.Error())
	case errors.Is(err, templatespec.ErrInvalid):
		return huma.Error422UnprocessableEntity(err.Error())
	case errors.Is(err, sandboxes.ErrCheckpointName), errors.Is(err, sandboxes.ErrCheckpointSchedule), errors.Is(err, sandboxes.ErrTerminalTitle):
		return huma.Error422UnprocessableEntity(err.Error())
	case errors.Is(err, gitreview.ErrNoPullRequest), errors.Is(err, gitreview.ErrPullRequestSet), errors.Is(err, gitreview.ErrNotPushed),
		errors.Is(err, gitreview.ErrNotFailed), errors.Is(err, gitreview.ErrReplaced), errors.Is(err, gitreview.ErrMoved), errors.Is(err, sandboxes.ErrAgentLeft):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, gitreview.ErrInvalid), errors.Is(err, gitreview.ErrNotReview), errors.Is(err, gitreview.ErrMerge), errors.Is(err, gitreview.ErrRule), errors.Is(err, integrations.ErrAction),
		errors.Is(err, sandboxes.ErrNotAgentTerminal):
		return huma.Error422UnprocessableEntity(err.Error())
	case errors.Is(err, policy.ErrDecided), errors.Is(err, policy.ErrNotReviewed), errors.Is(err, gitreview.ErrDecided), errors.Is(err, policy.ErrNoScan),
		errors.Is(err, store.ErrApprovalReplaced), errors.Is(err, store.ErrApprovalDecided):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, runtime.ErrCatalog):
		return huma.Error503ServiceUnavailable(err.Error())
	}
	return huma.Error500InternalServerError(err.Error())
}
