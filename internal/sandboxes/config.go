package sandboxes

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/dashes"
	"github.com/lukaskoebe/sandbox-studio/internal/events"
	"github.com/lukaskoebe/sandbox-studio/internal/npmrelease"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

const configureTimeout = 30 * time.Second

// HarnessConfig is the owner teammate's harness setup for a sandbox: the config files for its
// home and the environment its harness needs, placeholders only (api.Server.HarnessConfig).
type HarnessConfig func(ctx context.Context, sb store.Sandbox) ([]agentproto.HomeFile, map[string]string, error)

// harnessConfigs holds the Manager's HarnessConfig, set once the API exists.
type harnessConfigs struct{ f atomic.Pointer[HarnessConfig] }

// SetHarnessConfig makes Configure write the owner teammate's harness config into the home and
// add its environment to new shells, so the harness also runs as configured in a plain terminal.
func (m *Manager) SetHarnessConfig(f HarnessConfig) { m.harness.f.Store(&f) }

// SetCredentialConfig makes Configure write the files and environment through which a public
// sandbox's tools ask for credentials (credentials.Service.Config).
func (m *Manager) SetCredentialConfig(f HarnessConfig) { m.credentials.f.Store(&f) }

// SystemConfig is the system-wide harness config of a public sandbox: the MCP servers Studio
// owns and assigns to it, and the locks that keep others out (mcp.Service.SystemFiles).
type SystemConfig func(ctx context.Context, sb store.Sandbox) ([]agentproto.SystemFile, error)

// SetSystemConfig makes Configure send a public sandbox its system files, which the guest
// writes under /etc.
func (m *Manager) SetSystemConfig(f SystemConfig) { m.system.Store(&f) }

// Configure sends a sandbox's guest agent its configuration: the CA the gateway intercepts
// TLS with, and the placeholders of the secrets the sandbox sees. With a HarnessConfig it also
// writes the owner teammate's harness config. It runs whenever the agent connects (see
// agentchan.Hub.OnConnect), and when the environment's secrets or teammates change.
func (m *Manager) Configure(sandboxID string) {
	ctx, cancel := context.WithTimeout(context.Background(), configureTimeout)
	defer cancel()
	if err := m.configure(ctx, "", sandboxID); err != nil {
		m.Log.Warn("configuring sandbox", "sandbox", sandboxID, "err", err)
	}
}

// ConfigureGuest waits for the guest to acknowledge its current CA and secret
// placeholders. Builders must call it after WaitReady and before running setup.
// An agent connection alone does not mean the configuration has been applied.
func (m *Manager) ConfigureGuest(ctx context.Context, envID, sandboxID string) error {
	if envID == "" {
		return store.ErrNotFound
	}
	ctx, cancel := context.WithTimeout(ctx, configureTimeout)
	defer cancel()
	return m.configure(ctx, envID, sandboxID)
}

func (m *Manager) configurationGate(sandboxID string) chan struct{} {
	gate, _ := m.configuring.LoadOrStore(sandboxID, make(chan struct{}, 1))
	return gate.(chan struct{})
}

func (m *Manager) configure(ctx context.Context, envID, sandboxID string) error {
	// One push at a time per sandbox, each reading the configuration once it holds the lock,
	// so the last push to arrive carries the latest state.
	gate := m.configurationGate(sandboxID)
	select {
	case gate <- struct{}{}:
		defer func() { <-gate }()
	case <-ctx.Done():
		return ctx.Err()
	}
	var sb store.Sandbox
	var err error
	if envID == "" {
		sb, err = m.Store.LookupSandbox(ctx, sandboxID)
	} else {
		sb, err = m.Store.Sandbox(ctx, envID, sandboxID)
	}
	if err != nil {
		return err
	}
	cfg, err := m.config(ctx, sb)
	if hello, ok := m.Hub.Connected(sandboxID); ok {
		cfg.System = systemFilesFor(cfg.System, hello.Version)
	}
	if err == nil {
		err = m.Hub.Configure(ctx, sandboxID, cfg)
	}
	if err == nil {
		m.claudeCodeSoon(ctx, sb)
	}
	return err
}

// systemFilesFor leaves out the files that only stand in for ones a computer lacks
// (agentproto.SystemFile.Default) for a guest from before v0.57.1, which would replace the template's.
func systemFilesFor(files []agentproto.SystemFile, guest string) []agentproto.SystemFile {
	v, isRelease := strings.CutPrefix(guest, "v")
	if !isRelease || npmrelease.Compare(v, "0.57.1") >= 0 {
		return files
	}
	return slices.DeleteFunc(slices.Clone(files), func(f agentproto.SystemFile) bool { return f.Default })
}

// FollowEnvironments reconfigures the connected sandboxes a change of secrets, teammates or
// MCP servers affects, until ctx ends.
func (m *Manager) FollowEnvironments(ctx context.Context, bus *events.Bus) {
	for ctx.Err() == nil {
		ch, unsubscribe := bus.Subscribe()
		m.follow(ctx, ch)
		unsubscribe()
		// The bus dropped us for falling behind, so changes may have been missed.
		m.configureAll(ctx, events.Event{})
	}
}

func (m *Manager) follow(ctx context.Context, ch <-chan events.Event) {
	for {
		select {
		case <-ctx.Done():
			return
		case e, ok := <-ch:
			if !ok {
				return
			}
			if (e.Topic == events.TopicSecrets || e.Topic == events.TopicTeammates || e.Topic == events.TopicMCP) && e.EnvironmentID != "" {
				m.configureAll(ctx, e)
			}
		}
	}
}

// configureAll configures the connected sandboxes a secrets event covers: those of its
// environment, narrowed to one teammate's or one sandbox, or every sandbox for the zero
// event.
func (m *Manager) configureAll(ctx context.Context, e events.Event) {
	all, err := m.Store.AllSandboxes(ctx)
	if err != nil {
		m.Log.Warn("configuring sandboxes", "err", err)
		return
	}
	for _, sb := range all {
		if !affected(e, sb) {
			continue
		}
		if _, ok := m.Hub.Connected(sb.ID); ok {
			go m.Configure(sb.ID)
		}
	}
}

// affected tells whether a secrets event covers sb.
func affected(e events.Event, sb store.Sandbox) bool {
	return (e.EnvironmentID == "" || sb.EnvironmentID == e.EnvironmentID) &&
		(e.TeammateID == "" || sb.TeammateID == e.TeammateID) &&
		(e.SandboxID == "" || sb.ID == e.SandboxID)
}

func (m *Manager) config(ctx context.Context, sb store.Sandbox) (agentproto.Config, error) {
	ca, err := m.CA.CertPEM(ctx, sb.EnvironmentID)
	if err != nil {
		return agentproto.Config{}, err
	}
	env, err := m.Secrets.Env(ctx, sb)
	if err != nil {
		return agentproto.Config{}, err
	}
	// Which sandbox this is, for scripts and the agent's shell; names are slugs, so they
	// pass the guest's check of what a value may hold.
	env = maps.Clone(env)
	if env == nil {
		env = map[string]string{}
	}
	env["STUDIO_SANDBOX_ID"], env["STUDIO_SANDBOX_NAME"] = sb.ID, sb.Name
	if f := m.harness.f.Load(); f != nil && Public(sb) {
		// A sandbox without a teammate that can run gets git's setup alone (api.Server.HarnessConfig).
		files, henv, err := (*f)(ctx, sb)
		switch {
		case err != nil:
			m.Log.Debug("no harness config for the sandbox", "sandbox", sb.ID, "err", err)
		case m.Hub.WriteHomeFiles(ctx, sb.ID, files) != nil:
			m.Log.Info("writing the harness config", "sandbox", sb.ID)
		default:
			maps.Copy(env, henv)
		}
	}
	if f := m.credentials.f.Load(); f != nil && Public(sb) {
		files, cenv, err := (*f)(ctx, sb)
		switch {
		case err != nil:
			m.Log.Warn("no credential config for the sandbox", "sandbox", sb.ID, "err", err)
		case len(files) > 0 && m.Hub.WriteHomeFiles(ctx, sb.ID, files) != nil:
			m.Log.Info("writing the credential config", "sandbox", sb.ID)
		default:
			maps.Copy(env, cenv)
		}
	}
	var system []agentproto.SystemFile
	if f := m.system.Load(); f != nil && Public(sb) {
		// An error sends nothing rather than no files, which the guest would take as none.
		if system, err = (*f)(ctx, sb); err != nil {
			return agentproto.Config{}, err
		}
	}
	ts, err := m.TerminalSetting(ctx)
	if err != nil {
		return agentproto.Config{}, err
	}
	return agentproto.Config{CA: string(ca), Env: env, Shell: ts.Shell, System: system}, nil
}

// settingTerminal stores the shell sandboxes' terminals start; absent means bash.
const settingTerminal = "terminal.v1"

// TerminalSetting is how the terminals of every sandbox start (Settings → General).
type TerminalSetting struct {
	Shell string `json:"shell" enum:"bash,zsh" doc:"The shell new terminals start. Agents' sessions run bash either way, and a sandbox whose image lacks zsh starts bash"`
}

// TerminalSetting reads the stored setting.
func (m *Manager) TerminalSetting(ctx context.Context) (TerminalSetting, error) {
	raw, err := m.Store.Setting(ctx, settingTerminal)
	if errors.Is(err, store.ErrNotFound) {
		return TerminalSetting{Shell: "bash"}, nil
	}
	if err != nil {
		return TerminalSetting{}, err
	}
	var ts TerminalSetting
	if err := json.Unmarshal(raw, &ts); err != nil {
		return TerminalSetting{}, err
	}
	if ts.Shell != "zsh" {
		ts.Shell = "bash"
	}
	return ts, nil
}

// SetTerminalSetting stores ts and sends it to the connected sandboxes, whose next new
// terminal starts the shell.
func (m *Manager) SetTerminalSetting(ctx context.Context, ts TerminalSetting) error {
	if ts.Shell != "bash" && ts.Shell != "zsh" {
		return errors.New("the shell is bash or zsh")
	}
	raw, err := json.Marshal(ts)
	if err == nil {
		err = m.Store.SetSetting(ctx, settingTerminal, raw)
	}
	if err == nil {
		m.configureAll(ctx, events.Event{})
	}
	return err
}

// settingWriting stores how Studio changes what agents write; absent means it doesn't.
const settingWriting = "writing.v1"

// WritingSetting is what Studio changes in what every teammate writes (Settings → General).
type WritingSetting struct {
	PlainDashes bool `json:"plainDashes" doc:"Replace the em dashes in what agents newly write with hyphens: files, commit messages, pull requests, comments, tasks and MCP tool calls"`
}

// ReadWritingSetting reads the stored setting.
func ReadWritingSetting(ctx context.Context, st *store.Store) (WritingSetting, error) {
	var ws WritingSetting
	raw, err := st.Setting(ctx, settingWriting)
	if errors.Is(err, store.ErrNotFound) {
		return ws, nil
	}
	if err == nil {
		err = json.Unmarshal(raw, &ws)
	}
	return ws, err
}

// SetWritingSetting stores ws and writes the harnesses' config of the connected sandboxes
// again, which holds the hook that does it.
func (m *Manager) SetWritingSetting(ctx context.Context, ws WritingSetting) error {
	raw, err := json.Marshal(ws)
	if err == nil {
		err = m.Store.SetSetting(ctx, settingWriting, raw)
	}
	if err == nil {
		m.configureAll(ctx, events.Event{})
	}
	return err
}

// PlainDashes tells whether the user has Studio replace em dashes. A setting that can't be read
// changes nothing.
func (m *Manager) PlainDashes(ctx context.Context) bool {
	ws, err := ReadWritingSetting(ctx, m.Store)
	if err != nil && m.Log != nil {
		m.Log.Warn("reading the writing setting", "err", err)
	}
	return err == nil && ws.PlainDashes
}

// writingCalls are the guest's calls whose arguments are text for people: pull requests,
// comments, tasks, reports and questions. Memory pages and a teammate's instructions aren't
// among them, since they carry over text that was there.
var writingCalls = []string{
	agentproto.MethodGitPullRequestCreate, agentproto.MethodGitPullRequestComment, agentproto.MethodGitPullRequestReview,
	agentproto.MethodTaskCreate, agentproto.MethodTaskAddNote, agentproto.MethodTaskSchedule,
	agentproto.MethodRemember, agentproto.MethodShare, agentproto.MethodCorrect,
	agentproto.MethodAskTeammate, agentproto.MethodReportIssue,
}

// PlainDashesIn is a guest call's params with the em dashes of what it writes replaced, while
// the user wants that. It runs before the call's handler, so an approval shows what is sent.
func (m *Manager) PlainDashesIn(ctx context.Context, method string, params json.RawMessage) json.RawMessage {
	if !slices.Contains(writingCalls, method) || !dashes.HasEm(params) || !m.PlainDashes(ctx) {
		return params
	}
	return dashes.Args(params, nil)
}
