package browser

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// Login windows (docs/browser.md#login-windows). Studio's login window for a sign-in of a local
// MCP server's program (internal/mcp, login_browser.go) streams a browser VM of its own: a
// sandbox row of kind mcp-login, made for the one sign-in and removed with its disks when the
// sign-in ends. It belongs to no teammate, so the teammate state of this package never holds
// it: no action log, approvals, browser logins, notes or recordings. What it takes from the
// teammate browser is the VM and its image, a page in an ephemeral session, the forward of a
// loopback port, and the live view. Only the user drives it, so the live view's input always
// passes, rebuilt by FilterInput as for a teammate's browser.

// LoginVMs creates and removes the login windows' VMs (sandboxes.Manager).
type LoginVMs interface {
	CreateLoginBrowser(ctx context.Context, envID, image string) (store.Sandbox, error)
	RemoveLoginBrowser(ctx context.Context, rec store.Sandbox) error
}

// loginSlot is the session a login window's page runs in: an ephemeral one, whose profile is
// on tmpfs and goes when the session closes. Its live view streams on BrowserStreamPort+1.
const loginSlot = 1

// errNoLoginWindows is a build without login windows.
var errNoLoginWindows = errors.New("this Studio runs no login windows")

// StartLoginVM creates and boots the browser VM of a new login window in envID.
func (s *Service) StartLoginVM(ctx context.Context, envID string) (store.Sandbox, error) {
	if s.LoginVMs == nil {
		return store.Sandbox{}, errNoLoginWindows
	}
	return s.LoginVMs.CreateLoginBrowser(ctx, envID, s.Image)
}

// OpenLogin has login window VM vmID forward loopback port to its host, which LoginForward
// connects, and opens rawURL in a new, empty profile. A page that fails to load still leaves
// the window open on what the browser shows of it.
func (s *Service) OpenLogin(ctx context.Context, vmID, rawURL string, port int) error {
	if err := s.Runner.Forwards(ctx, vmID, []int{port}); err != nil {
		return err
	}
	res, err := s.Runner.Browser(ctx, vmID, agentproto.BrowserCommand{Args: []string{"open", rawURL}, Ephemeral: loginSlot, Fresh: true,
		TimeoutMS: int(commandTimeout / time.Millisecond)})
	if err != nil {
		return err
	}
	var env envelope
	if json.Unmarshal(res.Output, &env) == nil && !env.Success {
		s.log().Info("a login window's first page didn't load", "sandbox", vmID, "err", env.Error)
	}
	return nil
}

// RelayLogin bridges the UI's live-view socket and login window VM vmID until either ends. seen
// hears each address the page goes to.
func (s *Service) RelayLogin(ctx context.Context, vmID string, client *websocket.Conn, seen func(page string)) error {
	guest, err := s.dialStream(ctx, vmID, agentproto.BrowserStreamPort+loginSlot)
	if err != nil {
		return err
	}
	defer guest.CloseNow()
	guest.SetReadLimit(maxGuestMessage)
	client.SetReadLimit(maxClientMessage)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var input atomic.Int64
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		nudge(ctx, guest, &input)
	}()
	go func() {
		defer wg.Done()
		defer cancel()
		for {
			typ, data, err := guest.Read(ctx)
			if err != nil {
				client.Close(websocket.StatusNormalClosure, "the sign-in's browser closed")
				return
			}
			if typ != websocket.MessageText {
				continue
			}
			if _, url, ok := parseStream(data); ok && seen != nil {
				seen(url)
			}
			if client.Write(ctx, websocket.MessageText, data) != nil {
				return
			}
		}
	}()
	go func() {
		defer wg.Done()
		defer cancel()
		for {
			typ, data, err := client.Read(ctx)
			if err != nil {
				return
			}
			if typ != websocket.MessageText {
				continue
			}
			if msg := FilterInput(data, true); msg != nil {
				noteInput(&input, msg)
				if guest.Write(ctx, websocket.MessageText, msg) != nil {
					return
				}
			}
		}
	}()
	wg.Wait()
	return nil
}

// EndLogin ends login window VM vm: its session closes, which deletes its profile at once, its
// forward goes, and the VM is removed with its disks.
func (s *Service) EndLogin(ctx context.Context, vm store.Sandbox) error {
	if vm.Kind != store.SandboxKindMCPLogin {
		return errors.New("not a login window's VM")
	}
	if s.LoginVMs == nil {
		return errNoLoginWindows
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	if _, err := s.Runner.Browser(cctx, vm.ID, agentproto.BrowserCommand{Args: []string{"close"}, Ephemeral: loginSlot}); err != nil {
		s.log().Debug("closing a login window's session", "sandbox", vm.ID, "err", err)
	}
	if err := s.Runner.Forwards(cctx, vm.ID, nil); err != nil {
		s.log().Debug("ending a login window's forward", "sandbox", vm.ID, "err", err)
	}
	cancel()
	return s.LoginVMs.RemoveLoginBrowser(ctx, vm)
}

// sweepLogins removes the login windows' VMs that an earlier run of Studio left, created before
// started: no sign-in outlives a restart.
func (s *Service) sweepLogins(ctx context.Context, started time.Time) {
	if s.LoginVMs == nil {
		return
	}
	rows, err := s.Store.LoginSandboxes(ctx)
	if err != nil {
		s.log().Warn("listing login windows' VMs", "err", err)
		return
	}
	for _, sb := range rows {
		if !sb.CreatedAt.Before(started) {
			continue
		}
		if err := s.LoginVMs.RemoveLoginBrowser(ctx, sb); err != nil {
			s.log().Warn("removing a login window's VM left behind", "sandbox", sb.ID, "err", err)
		}
	}
}
