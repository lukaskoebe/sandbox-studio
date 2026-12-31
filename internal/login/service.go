package login

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentchan"
	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/teammates"
)

// Errors the API answers for.
var (
	ErrNotSubscription = errors.New("the provider is not a subscription")
	ErrNoPaste         = errors.New("only a Claude subscription takes a pasted token")
	ErrInvalidToken    = errors.New("that is not a Claude Code token: it starts with sk-ant-oat")
	ErrNoLogin         = errors.New("no sign-in is running for this provider")
	ErrNoCode          = errors.New("only a Claude sign-in takes a code; a ChatGPT code is entered on the sign-in page")
	ErrNoBrowser       = errors.New("only a ChatGPT sign-in has a browser sign-in")
	ErrInvalidCallback = errors.New("that is not the address the sign-in ended on: it starts with http://127.0.0.1 or http://localhost and has /auth/callback in it")
	ErrOldCallback     = errors.New("that address belongs to another sign-in: open the sign-in page again from here, and paste the address it ends on")
	ErrInvalidCode     = errors.New("that is not a sign-in code: paste the code from the sign-in page, on one line")
)

// maxCodeLen bounds a pasted sign-in code. Claude's codes are a few hundred characters.
const maxCodeLen = 2048

// The CLI's tmux session in a login VM, and the terminal size it runs in.
const (
	sessionName = "login"
	termCols    = 160
	termRows    = 48
)

// The states of a sign-in as the dialog shows them.
const (
	StateIdle     = "idle"     // no sign-in is running
	StateStarting = "starting" // the login VM is booting
	StateWaiting  = "waiting"  // the CLI waits for the user to finish in the browser
	StateSaving   = "saving"   // the login was captured and is being stored
	StateDone     = "done"     // the last sign-in stored its login
	StateFailed   = "failed"   // the sign-in ended without a login; Message says why
)

// View is a provider's sign-in as the dialog shows it.
type View struct {
	State   string `json:"state" enum:"idle,starting,waiting,saving,done,failed"`
	URL     string `json:"url,omitempty" doc:"The page the user opens to finish the sign-in"`
	Code    string `json:"code,omitempty" doc:"The one-time code of ChatGPT's device sign-in"`
	Message string `json:"message,omitempty"`
	// Browser is set for a ChatGPT sign-in without a code: the page ends on an address of the
	// user's own computer, where nothing answers, and the user pastes that address.
	Browser bool `json:"browser" doc:"A ChatGPT sign-in in the browser, without a code: the address its page ends on goes to the code endpoint"`
	// Paste is set when the user can paste a Claude Code token instead, because Studio couldn't
	// read the token from the terminal.
	Paste bool `json:"paste"`
	// CodeSent is set once a Claude sign-in's code was typed into the CLI, until the sign-in ends.
	CodeSent bool `json:"codeSent" doc:"A code from the sign-in page was typed into Claude Code; the sign-in waits for its answer"`
	// CodeRejected is set when Claude Code printed an error after the last code was sent.
	CodeRejected bool `json:"codeRejected" doc:"Claude Code printed an error after the last code; the terminal shows it"`
}

// Machines runs the system VMs of logins and utility calls (sandboxes.Manager).
type Machines interface {
	EnsureSystem(ctx context.Context, envID, kind, name string) (store.Sandbox, error)
	RemoveSystem(ctx context.Context, envID, kind, name string) error
	StopSystem(ctx context.Context, envID, kind, name string) error
}

// Guest is the part of the agent channel the logins use (agentchan.Hub).
type Guest interface {
	Run(ctx context.Context, id string, req agentproto.RunRequest) (agentproto.RunResult, error)
	OpenPTY(ctx context.Context, id, name string, cols, rows uint16) (*agentchan.PTY, error)
	WriteHomeFiles(ctx context.Context, id string, files []agentproto.HomeFile) error
	Connected(id string) (agentproto.Hello, bool)
}

// Vault is the part of the secrets vault the logins use (secrets.Vault).
type Vault interface {
	Prepare(envID, name, value string, hosts []string, note string) (store.Secret, error)
	Create(ctx context.Context, sec store.Secret, value string) (store.Secret, error)
	Update(ctx context.Context, envID, id string, value *string, hosts []string, note string, username *string) (store.Secret, error)
	Value(ctx context.Context, envID, id string) (string, error)
	Changed(envID string)
}

// Service runs the sign-ins and keeps the logins fresh.
type Service struct {
	Store *store.Store
	Vault Vault
	VMs   Machines
	Guest Guest
	// Notify is told that an environment's providers or secrets changed, so open tabs reload.
	Notify func(envID string)
	Log    *slog.Logger
	// Poll is how often a running sign-in is checked and Timeout ends one that doesn't finish;
	// zero means the defaults. Now is the clock; nil uses time.Now.
	Poll    time.Duration
	Timeout time.Duration
	Now     func() time.Time
	// HTTP is the client of token refreshes; nil dials public addresses only (gateway.DialPublic).
	HTTP *http.Client
	// TokenURL is where refreshes go; tests replace it.
	TokenURL string
	// FreeMemory is the host's available memory in MiB, ok false when it can't tell; nil reads
	// /proc/meminfo. A stopped utility VM isn't started while too little is free.
	FreeMemory func() (mib int, ok bool)
	// Running lists the providers of a sandbox's running chat agents, the last used first
	// (chat.Service.Providers): whose auth file its Codex needs when its teammate has several.
	Running func(sandboxID string) []string
	// EditSettings runs write, which gives a provider its first login, as an edit of the
	// environment's settings files, which list its secret (envrepo.Edit); nil: write alone.
	EditSettings func(ctx context.Context, envID string, write func(context.Context) error) error

	mu       sync.Mutex
	callMu   sync.Mutex      // one CLI call at a time: calls start and stop the utility VMs
	bg       context.Context // lives as long as Run; sign-ins outlive their requests
	attempts map[string]*attempt
	idle     map[string]utilityUse // utility VMs by provider ID, for the idle stop
}

// New returns a service with the default clock and polling.
func New(st *store.Store, vault Vault, vms Machines, guest Guest, log *slog.Logger) *Service {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Service{Store: st, Vault: vault, VMs: vms, Guest: guest, Log: log, attempts: map[string]*attempt{}, idle: map[string]utilityUse{}}
}

const (
	defaultPoll    = 2 * time.Second
	defaultTimeout = 15 * time.Minute
)

func (s *Service) poll() time.Duration {
	if s.Poll > 0 {
		return s.Poll
	}
	return defaultPoll
}

func (s *Service) timeout() time.Duration {
	if s.Timeout > 0 {
		return s.Timeout
	}
	return defaultTimeout
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) notify(envID string) {
	if s.Notify != nil {
		s.Notify(envID)
	}
}

// background is the context sign-ins run in: Run's, or a background one before Run.
func (s *Service) background() context.Context {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.bg != nil {
		return s.bg
	}
	return context.Background()
}

// attempt is one sign-in of a provider. Its fields change while it runs, under mu.
type attempt struct {
	provider store.Provider
	browser  bool // a ChatGPT sign-in in the browser, without a device code
	cancel   context.CancelFunc
	done     chan struct{}

	mu        sync.Mutex
	state     string
	sandboxID string
	url, code string
	message   string
	paste     bool
	// codeSent and codeRejected follow the codes the user sent; errorsBefore is how many error
	// lines the terminal showed when the last one was sent, so only a new one rejects it.
	codeSent, codeRejected bool
	errorsBefore           int
}

func (a *attempt) view() View {
	a.mu.Lock()
	defer a.mu.Unlock()
	return View{State: a.state, URL: a.url, Code: a.code, Message: a.message, Paste: a.paste, Browser: a.browser,
		CodeSent: a.codeSent, CodeRejected: a.codeRejected}
}

func (a *attempt) running() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.state == StateStarting || a.state == StateWaiting || a.state == StateSaving
}

func (a *attempt) set(fn func(*attempt)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	fn(a)
}

// loginVM is the name of a provider's login VM, and loginKind its sandbox kind.
func loginVM(p store.Provider) string { return "login-" + p.ID }

func loginKind(p store.Provider) string {
	if p.Kind == teammates.KindChatGPTSubscription {
		return store.SandboxKindCodexLogin
	}
	return store.SandboxKindClaudeLogin
}

// cliCommand is the command the sign-in runs in the login VM. verify (S8): the subcommands and
// flags of the pinned CLIs; the device flow prints a page and a code the user enters. ChatGPT takes
// such a code only when the account's security settings allow it, so browser runs Codex's other
// sign-in: its page ends on a server Codex runs on the loopback, which SendCallback calls.
func cliCommand(p store.Provider, browser bool) string {
	if p.Kind == teammates.KindChatGPTSubscription {
		if browser {
			return "codex login"
		}
		return "codex login --device-auth"
	}
	return "claude setup-token"
}

// subscription returns the provider of envID with the ID, which must be a subscription.
func (s *Service) subscription(ctx context.Context, envID, id string) (store.Provider, error) {
	p, err := s.Store.Provider(ctx, envID, id)
	if err != nil {
		return store.Provider{}, err
	}
	if k, _ := teammates.LookupKind(p.Kind); !k.Login {
		return store.Provider{}, ErrNotSubscription
	}
	return p, nil
}

// Start begins the sign-in of a subscription provider and returns at once: the login VM boots,
// the vendor's CLI runs in it, and the sign-in completes in the background. A sign-in that is
// running already is returned as it is. browser asks for ChatGPT's sign-in without a code, and
// replaces a running one with a code, as the other way round.
func (s *Service) Start(ctx context.Context, envID, providerID string, browser bool) (View, error) {
	p, err := s.subscription(ctx, envID, providerID)
	if err != nil {
		return View{}, err
	}
	if browser && p.Kind != teammates.KindChatGPTSubscription {
		return View{}, ErrNoBrowser
	}
	if a, err := s.attemptIn(envID, providerID); err != nil {
		return View{}, err
	} else if a != nil && a.running() && a.browser != browser {
		if err := s.Cancel(ctx, envID, providerID); err != nil {
			return View{}, err
		}
	}
	// background takes the lock itself, so it is read before the lock is held here.
	bg := s.background()
	s.mu.Lock()
	if a := s.attempts[providerID]; a != nil && a.running() {
		s.mu.Unlock()
		return a.view(), nil
	}
	runCtx, cancel := context.WithTimeout(bg, s.timeout())
	a := &attempt{provider: p, browser: browser, state: StateStarting, cancel: cancel, done: make(chan struct{})}
	s.attempts[providerID] = a
	s.mu.Unlock()
	// The view is taken before the run starts, which may move past starting at once.
	v := a.view()
	go s.run(runCtx, a)
	return v, nil
}

// attemptIn returns the provider's last sign-in, nil if it has none. Sign-ins are kept by
// provider ID, and a provider belongs to one environment: another environment's path to it
// finds nothing (store.ErrNotFound).
func (s *Service) attemptIn(envID, providerID string) (*attempt, error) {
	s.mu.Lock()
	a := s.attempts[providerID]
	s.mu.Unlock()
	if a != nil && a.provider.EnvironmentID != envID {
		return nil, store.ErrNotFound
	}
	return a, nil
}

// Status returns the provider's sign-in as the dialog shows it: idle when none is running.
func (s *Service) Status(envID, providerID string) (View, error) {
	a, err := s.attemptIn(envID, providerID)
	if err != nil {
		return View{}, err
	}
	if a == nil {
		return View{State: StateIdle}, nil
	}
	return a.view(), nil
}

// Busy reports whether a sign-in is running, which a restart would cut off.
func (s *Service) Busy() bool {
	s.mu.Lock()
	attempts := make([]*attempt, 0, len(s.attempts))
	for _, a := range s.attempts {
		attempts = append(attempts, a)
	}
	s.mu.Unlock()
	for _, a := range attempts {
		if a.running() {
			return true
		}
	}
	return false
}

// Cancel ends a running sign-in and removes its login VM. Without one it does nothing.
func (s *Service) Cancel(ctx context.Context, envID, providerID string) error {
	a, err := s.attemptIn(envID, providerID)
	if err != nil {
		return err
	}
	if a == nil || !a.running() {
		return nil
	}
	a.cancel()
	select {
	case <-a.done:
	case <-ctx.Done():
		return ctx.Err()
	}
	return nil
}

// Terminal returns a terminal attached to the CLI of a running sign-in, in its login VM.
func (s *Service) Terminal(ctx context.Context, envID, providerID string, cols, rows uint16) (*agentchan.PTY, error) {
	a, err := s.attemptIn(envID, providerID)
	if err != nil {
		return nil, err
	}
	var id string
	if a != nil {
		a.mu.Lock()
		if a.state == StateWaiting {
			id = a.sandboxID
		}
		a.mu.Unlock()
	}
	if id == "" {
		return nil, ErrNoLogin
	}
	return s.Guest.OpenPTY(ctx, id, sessionName, cols, rows)
}

// PasteToken stores a Claude Code token the user copied from the terminal, and ends a sign-in
// that is running for the provider.
func (s *Service) PasteToken(ctx context.Context, envID, providerID, token string) error {
	p, err := s.subscription(ctx, envID, providerID)
	if err != nil {
		return err
	}
	if p.Kind != teammates.KindClaudeSubscription {
		return ErrNoPaste
	}
	if !ValidClaudeToken(token) {
		return ErrInvalidToken
	}
	if err := s.Cancel(ctx, envID, providerID); err != nil {
		return err
	}
	if err := s.storeKey(ctx, p, strings.TrimSpace(token), []string{teammates.HostOf(p.Kind)}); err != nil {
		return err
	}
	s.notify(envID)
	return nil
}

// SendCode types the code from Claude's sign-in page into the CLI of a running sign-in and
// presses Enter, as the user would in its terminal. Claude Code then prints the token, which
// the watch reads. A Claude Code token pasted here instead is stored as PasteToken stores it.
func (s *Service) SendCode(ctx context.Context, envID, providerID, code string) error {
	p, err := s.subscription(ctx, envID, providerID)
	if err != nil {
		return err
	}
	if p.Kind == teammates.KindChatGPTSubscription {
		return s.sendCallback(ctx, envID, providerID, code)
	}
	if p.Kind != teammates.KindClaudeSubscription {
		return ErrNoCode
	}
	code = strings.TrimSpace(code)
	if ValidClaudeToken(code) {
		return s.PasteToken(ctx, envID, providerID, code)
	}
	if !validCode(code) {
		return ErrInvalidCode
	}
	a, err := s.attemptIn(envID, providerID)
	if err != nil {
		return err
	}
	var id string
	if a != nil {
		a.mu.Lock()
		if a.state == StateWaiting {
			id = a.sandboxID
		}
		a.mu.Unlock()
	}
	if id == "" {
		return ErrNoLogin
	}
	// Errors the terminal shows already don't count against this code.
	text, _ := s.capture(ctx, id)
	before := errorLines(text)
	// The text goes literally (-l), and the Enter in a call of its own, so the CLI reads the code
	// as typed input before the key that submits it. verify (S8): send-keys -l of the pinned tmux.
	for _, args := range [][]string{
		{"tmux", "send-keys", "-t", sessionName, "-l", "--", code},
		{"tmux", "send-keys", "-t", sessionName, "Enter"},
	} {
		res, err := s.Guest.Run(ctx, id, agentproto.RunRequest{Args: args, TimeoutSec: 30})
		if err != nil {
			return err
		}
		if res.ExitCode != 0 {
			return fmt.Errorf("typing the code into the sign-in: %s", strings.TrimSpace(res.Stderr))
		}
	}
	a.set(func(a *attempt) { a.codeSent, a.codeRejected, a.errorsBefore = true, false, before })
	return nil
}

// sendCallback hands the address a ChatGPT sign-in's page ended on to the Codex that waits for it
// in the login VM. The user's browser can't reach that Codex, so the page didn't load there.
func (s *Service) sendCallback(ctx context.Context, envID, providerID, address string) error {
	a, err := s.attemptIn(envID, providerID)
	if err != nil {
		return err
	}
	if a != nil && !a.browser {
		return ErrNoCode
	}
	var id string
	if a != nil {
		a.mu.Lock()
		if a.state == StateWaiting {
			id = a.sandboxID
		}
		a.mu.Unlock()
	}
	if id == "" {
		return ErrNoLogin
	}
	callback, err := callbackURL(address)
	if err != nil {
		return err
	}
	res, err := s.Guest.Run(ctx, id, agentproto.RunRequest{
		Args: []string{"curl", "-sS", "--noproxy", "*", "--max-time", "60", "-o", "/dev/null", "-w", "%{http_code}", callback}, TimeoutSec: 90,
	})
	if err != nil {
		return err
	}
	// 400 is Codex's answer to an address of another sign-in; it keeps waiting. What it says to
	// ChatGPT's own refusals is in its terminal, which the watch reads.
	if strings.TrimSpace(res.Stdout) == "400" {
		return ErrOldCallback
	}
	if res.ExitCode != 0 {
		return fmt.Errorf("handing the address to Codex: %s", strings.TrimSpace(res.Stderr))
	}
	a.set(func(a *attempt) { a.codeSent = true })
	return nil
}

// validCode reports whether code can be a sign-in code: one line of printable text, short
// enough to type.
func validCode(code string) bool {
	if code == "" || len(code) > maxCodeLen {
		return false
	}
	for _, r := range code {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// run is one sign-in: it starts the login VM and the CLI in it, then waits for the result. It
// always ends the attempt through finish, which removes the login VM. ctx is the attempt's: Cancel
// and the timeout end it.
func (s *Service) run(ctx context.Context, a *attempt) {
	defer close(a.done)
	defer a.cancel()
	p := a.provider
	kind, name := loginKind(p), loginVM(p)

	// A VM left by an earlier attempt goes first: every sign-in starts from a fresh VM.
	if err := s.VMs.RemoveSystem(ctx, p.EnvironmentID, kind, name); err != nil {
		s.Log.Warn("removing an old login VM", "provider", p.ID, "err", err)
	}
	sb, err := s.VMs.EnsureSystem(ctx, p.EnvironmentID, kind, name)
	if err != nil {
		msg := "The login VM didn't start: " + err.Error()
		// A refused pull already says what to do before trying again (runtime.StaleLoginError).
		if !strings.HasSuffix(msg, "try again") {
			msg += ". Try again"
		}
		s.abort(ctx, a, msg+".")
		return
	}
	a.set(func(a *attempt) { a.sandboxID = sb.ID })
	if err := s.ensureClaude(ctx, p, sb.ID); err != nil {
		s.Log.Warn("installing Claude Code for a sign-in", "provider", p.ID, "err", err)
		s.abort(ctx, a, "Claude Code didn't install in the login VM. Try again.")
		return
	}
	cmd := []string{"tmux", "new-session", "-d", "-s", sessionName, "-x", fmt.Sprint(termCols), "-y", fmt.Sprint(termRows), cliCommand(p, a.browser)}
	res, err := s.Guest.Run(ctx, sb.ID, agentproto.RunRequest{Args: cmd, TimeoutSec: 60})
	if err == nil && res.ExitCode == 0 {
		// The pane outlives the CLI, so the output it printed last, the token, stays readable. verify (S8):
		// remain-on-exit as a window option, of the pinned tmux.
		res, err = s.Guest.Run(ctx, sb.ID, agentproto.RunRequest{
			Args: []string{"tmux", "set-option", "-w", "-t", sessionName, "remain-on-exit", "on"}, TimeoutSec: 30,
		})
	}
	if err != nil || res.ExitCode != 0 {
		s.Log.Warn("starting the login", "provider", p.ID, "err", err, "stderr", res.Stderr)
		s.abort(ctx, a, "The login couldn't start in its VM. Try again.")
		return
	}
	a.set(func(a *attempt) { a.state = StateWaiting })
	s.watch(ctx, a, sb.ID)
}

// abort ends an attempt that failed before its CLI ran. A cancelled attempt ends idle.
func (s *Service) abort(ctx context.Context, a *attempt, msg string) {
	if ctx.Err() == context.Canceled {
		s.finish(a, StateIdle, "", false)
		return
	}
	s.finish(a, StateFailed, msg, false)
}

// watch checks the login's terminal and the CLI's files until the login is stored, the CLI ends
// without one, or ctx ends.
func (s *Service) watch(ctx context.Context, a *attempt, sandboxID string) {
	p := a.provider
	t := time.NewTicker(s.poll())
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			s.abort(ctx, a, "The sign-in timed out. Sign in again.")
			return
		case <-t.C:
		}
		if p.Kind == teammates.KindChatGPTSubscription {
			if l, ok := s.readCodexAuth(ctx, sandboxID); ok {
				s.saveCodex(ctx, a, l)
				return
			}
		}
		text, alive := s.capture(ctx, sandboxID)
		url, code := "", ""
		if p.Kind == teammates.KindChatGPTSubscription {
			url, code = DeviceLogin(text)
		} else {
			url = FirstURL(text)
		}
		errs := errorLines(text)
		a.set(func(a *attempt) {
			if url != "" {
				a.url = url
			}
			if code != "" {
				a.code = code
			}
			if a.codeSent && errs > a.errorsBefore {
				a.codeRejected = true
			}
		})
		if p.Kind == teammates.KindClaudeSubscription {
			if tok, ok := ClaudeToken(text); ok {
				s.saveClaude(ctx, a, tok)
				return
			}
		}
		if !alive {
			// The CLI ended without a login Studio could read.
			if p.Kind == teammates.KindChatGPTSubscription {
				msg := "The ChatGPT sign-in ended without a login."
				if why := codexError(text); why != "" {
					msg = "The ChatGPT sign-in failed. Codex says: " + why
				}
				s.finish(a, StateFailed, msg, false)
			} else {
				s.finish(a, StateFailed, "Studio couldn't read the token from the terminal. Paste it instead, or sign in again.", true)
			}
			return
		}
	}
}

// capture returns the login terminal's text, and whether the CLI still runs in it. The pane is
// kept after the CLI exits (remain-on-exit), so the text it printed last is still there; a
// session that is gone has ended.
func (s *Service) capture(ctx context.Context, sandboxID string) (string, bool) {
	text, err := s.Guest.Run(ctx, sandboxID, agentproto.RunRequest{
		Args: []string{"tmux", "capture-pane", "-p", "-J", "-S", "-", "-t", sessionName}, TimeoutSec: 30,
	})
	if err != nil {
		if ctx.Err() == nil {
			s.Log.Warn("reading the login terminal", "err", err)
		}
		return "", true // a failed read is not the CLI ending; try again
	}
	if text.ExitCode != 0 {
		return "", false
	}
	// verify (S8): pane_dead is 1 once the command in the pane has exited.
	dead, err := s.Guest.Run(ctx, sandboxID, agentproto.RunRequest{
		Args: []string{"tmux", "display-message", "-p", "-t", sessionName, "#{pane_dead}"}, TimeoutSec: 30,
	})
	if err != nil || dead.ExitCode != 0 {
		return text.Stdout, true
	}
	return text.Stdout, strings.TrimSpace(dead.Stdout) != "1"
}

// readCodexAuth reads the auth file a finished ChatGPT sign-in wrote in the login VM.
func (s *Service) readCodexAuth(ctx context.Context, sandboxID string) (codexLogin, bool) {
	res, err := s.Guest.Run(ctx, sandboxID, agentproto.RunRequest{Args: []string{"cat", ".codex/auth.json"}, TimeoutSec: 30})
	if err != nil || res.ExitCode != 0 || res.Stdout == "" {
		return codexLogin{}, false
	}
	l, err := parseCodexAuth([]byte(res.Stdout))
	return l, err == nil
}

// saveClaude stores a captured Claude Code token.
func (s *Service) saveClaude(ctx context.Context, a *attempt, token string) {
	a.set(func(a *attempt) { a.state = StateSaving })
	p := a.provider
	if err := s.storeKey(ctx, p, token, []string{teammates.HostOf(p.Kind)}); err != nil {
		s.finish(a, StateFailed, "The token was read but couldn't be stored: "+err.Error(), true)
		return
	}
	s.finish(a, StateDone, "", false)
}

// saveCodex stores a finished ChatGPT sign-in.
func (s *Service) saveCodex(ctx context.Context, a *attempt, l codexLogin) {
	a.set(func(a *attempt) { a.state = StateSaving })
	if err := s.storeCodex(ctx, a.provider, l); err != nil {
		s.finish(a, StateFailed, "The sign-in was read but couldn't be stored: "+err.Error(), false)
		return
	}
	s.finish(a, StateDone, "", false)
}

// finish ends an attempt: the login VM is removed, the state is set and open tabs are told. A
// VM that can't be removed is left to the next sign-in, which removes it first.
func (s *Service) finish(a *attempt, state, msg string, paste bool) {
	p := a.provider
	ctx := s.background()
	if err := s.VMs.RemoveSystem(ctx, p.EnvironmentID, loginKind(p), loginVM(p)); err != nil {
		s.Log.Warn("removing the login VM", "provider", p.ID, "err", err)
	}
	a.set(func(a *attempt) {
		a.state, a.message, a.paste, a.sandboxID = state, msg, paste, ""
		a.url, a.code = "", ""
		a.codeSent, a.codeRejected = false, false
	})
	s.notify(p.EnvironmentID)
}

// storeKey stores value as the provider's key: the vault secret the guest's placeholder
// stands for, bound to hosts. The first key is attached to the provider; later ones replace it.
func (s *Service) storeKey(ctx context.Context, p store.Provider, value string, hosts []string) error {
	if p.SecretID != "" {
		sec, err := s.Store.SecretByID(ctx, p.EnvironmentID, p.SecretID)
		if err != nil {
			return err
		}
		if _, err := s.Vault.Update(ctx, p.EnvironmentID, p.SecretID, &value, sec.Hosts, sec.Note, nil); err != nil {
			return err
		}
		s.Vault.Changed(p.EnvironmentID)
		return nil
	}
	sec, err := s.Vault.Prepare(p.EnvironmentID, teammates.SecretName(p.Name, p.ID), value, hosts, "Login of provider "+p.Name)
	if err != nil {
		return err
	}
	attach := func(ctx context.Context) error {
		_, err := s.Store.AttachProviderSecret(ctx, p.EnvironmentID, p.ID, sec)
		return err
	}
	if s.EditSettings != nil {
		err = s.EditSettings(ctx, p.EnvironmentID, attach)
	} else {
		err = attach(ctx)
	}
	if err != nil {
		return err
	}
	s.Vault.Changed(p.EnvironmentID)
	return nil
}

// storeCodex stores a ChatGPT login: the access token's signature as the provider's key, and the
// whole login as a studio-only secret, which is what refreshes and new guest files come from.
func (s *Service) storeCodex(ctx context.Context, p store.Provider, l codexLogin) error {
	if err := checkCodexLogin(l); err != nil {
		return err
	}
	sig, err := accessSignature(l)
	if err != nil {
		return err
	}
	if err := s.storeKey(ctx, p, sig, []string{teammates.HostOf(p.Kind)}); err != nil {
		return err
	}
	b, err := json.Marshal(l)
	if err != nil {
		return err
	}
	value := string(b)
	sec, ok, err := s.loginSecret(ctx, p)
	if err != nil {
		return err
	}
	if ok {
		_, err = s.Vault.Update(ctx, p.EnvironmentID, sec.ID, &value, nil, sec.Note, nil)
	} else {
		_, err = s.Vault.Create(ctx, store.Secret{EnvironmentID: p.EnvironmentID, Name: teammates.LoginSecretName(p.Name, p.ID),
			StudioOnly: true, Note: "Login of provider " + p.Name}, value)
	}
	if err != nil {
		return err
	}
	s.Vault.Changed(p.EnvironmentID)
	s.notify(p.EnvironmentID)
	return nil
}

// loginSecret returns the studio-only secret that holds a ChatGPT login.
func (s *Service) loginSecret(ctx context.Context, p store.Provider) (store.Secret, bool, error) {
	list, err := s.Store.Secrets(ctx, p.EnvironmentID)
	if err != nil {
		return store.Secret{}, false, err
	}
	want := teammates.LoginSecretName(p.Name, p.ID)
	for _, sec := range list {
		if sec.StudioOnly && sec.Name == want {
			return sec, true, nil
		}
	}
	return store.Secret{}, false, nil
}

// login reads the ChatGPT login a provider keeps; ok is false without one.
func (s *Service) login(ctx context.Context, p store.Provider) (codexLogin, store.Secret, bool, error) {
	sec, ok, err := s.loginSecret(ctx, p)
	if err != nil || !ok {
		return codexLogin{}, sec, false, err
	}
	raw, err := s.Vault.Value(ctx, p.EnvironmentID, sec.ID)
	if err != nil {
		return codexLogin{}, sec, false, err
	}
	var l codexLogin
	if err := json.Unmarshal([]byte(raw), &l); err != nil {
		return codexLogin{}, sec, false, fmt.Errorf("the stored login: %w", err)
	}
	return l, sec, true, checkCodexLogin(l)
}

// Expired reports whether a provider's login can no longer be used: a ChatGPT login whose access
// token lapsed and could not be refreshed. Claude Code tokens are long-lived and are not checked.
func (s *Service) Expired(ctx context.Context, p store.Provider) (bool, error) {
	if p.Kind != teammates.KindChatGPTSubscription || p.SecretID == "" {
		return false, nil
	}
	l, _, ok, err := s.login(ctx, p)
	if err != nil || !ok {
		return false, err
	}
	exp, err := jwtExpiry(l.AccessToken)
	if err != nil {
		return true, nil
	}
	return !exp.After(s.now()), nil
}

// GuestFiles are the files a session of a subscription provider's teammate needs: a ChatGPT
// login's auth file with placeholders only. A Claude Code session needs none; its token comes in
// the environment as a placeholder.
func (s *Service) GuestFiles(ctx context.Context, p store.Provider) ([]agentproto.HomeFile, error) {
	if p.Kind != teammates.KindChatGPTSubscription {
		return nil, nil
	}
	l, sec, ok, err := s.login(ctx, p)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrNoLogin
	}
	if p.Placeholder == "" {
		return nil, errors.New("the provider's key has no placeholder")
	}
	data, err := codexGuestAuth(l, p.Placeholder, sec.Placeholder)
	if err != nil {
		return nil, err
	}
	return []agentproto.HomeFile{{Path: ".codex/auth.json", Content: string(data), Mode: 0o600}}, nil
}
