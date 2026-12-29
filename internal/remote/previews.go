package remote

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// Previews on paired devices (docs/design/apps.md, "Previews"): any port of a computer, opened
// on a device as an app of a teammate is (apps.go) — on a TLS port of its own at the listener's
// addresses, past the same gate. One switch of the user's on the computer running Studio lets
// devices open them, off until then. A preview's port opens when a device asks for the preview,
// and closes once the last sign-in there is over.

const (
	// previewsKey stores the switch as JSON.
	previewsKey = "remote-previews"
	// PreviewPortCount is how many ports previews have, from FirstPreviewPort on.
	PreviewPortCount = 200
	// previewPortKept is how long a preview keeps a port it isn't opened on. A page of it may
	// still be open in a tab, and be of the origin of the next preview there.
	previewPortKept = 30 * 24 * time.Hour
	maxPreviewPath  = 2000
)

// openPreview is a preview that devices may have open.
type openPreview struct {
	app   DeviceApp
	until time.Time // when the last sign-in there ends
}

// previewID names a preview among the apps.
func previewID(sandboxID string, port int) string {
	return "preview:" + sandboxID + ":" + strconv.Itoa(port)
}

func (a DeviceApp) preview() bool { return a.SandboxID != "" }

// noun is what the pages of its port call it.
func (a DeviceApp) noun() string {
	if a.preview() {
		return "preview"
	}
	return "app"
}

// loadPreviews reads the switch. One that can't be read is off.
func (s *Server) loadPreviews(ctx context.Context) error {
	on := false
	raw, err := s.Store.Setting(ctx, previewsKey)
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return err
	default:
		if err := json.Unmarshal(raw, &on); err != nil {
			s.logger().Warn("remote access: unreadable setting for previews; devices open none", "err", err)
			on = false
		}
	}
	s.mu.Lock()
	s.previewsOn = on
	s.mu.Unlock()
	return nil
}

// SetPreviews lets devices open previews, or no longer: then what they have open ends now. It
// needs a name for Studio, as the addresses are the previews' from then on.
func (s *Server) SetPreviews(ctx context.Context, on bool) (Access, error) {
	s.updateMu.Lock()
	defer s.updateMu.Unlock()
	if on {
		s.mu.Lock()
		listening, named := len(s.listeners) > 0, len(s.names) > 0 && !isAddr(s.names[0])
		s.mu.Unlock()
		if !listening {
			return Access{}, ErrOff
		}
		if !named {
			return Access{}, fmt.Errorf("%w: %s", ErrInvalid, noNameForPreviews)
		}
	}
	raw, err := json.Marshal(on)
	if err != nil {
		return Access{}, err
	}
	if err := s.Store.SetSetting(ctx, previewsKey, raw); err != nil {
		return Access{}, err
	}
	s.mu.Lock()
	s.previewsOn = on
	var ended []string
	if !on {
		for id := range s.previews {
			ended = append(ended, id)
		}
		s.previews = nil
	}
	s.mu.Unlock()
	for _, id := range ended {
		s.CloseApp(id)
	}
	s.apply(ctx)
	s.publish()
	return s.View(ctx)
}

// previewsOpen reports whether devices may open previews now.
func (s *Server) previewsOpen() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.previewsOn && s.byName
}

const noNameForPreviews = "devices open Studio by this computer's address, which previews need for themselves. Give Studio a name first"

// ErrPreviewsOff is a device asking for a preview while the switch is off.
var ErrPreviewsOff = errors.New("previews on devices are off: turn them on in Settings → Remote access on the computer running Studio")

// openPreviews are the previews to keep ports open for; those whose sign-ins are over go.
func (s *Server) openPreviews(now time.Time) []DeviceApp {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []DeviceApp
	for id, p := range s.previews {
		if !now.Before(p.until) {
			delete(s.previews, id)
			continue
		}
		out = append(out, p.app)
	}
	return out
}

// previewPorts are the ports a preview can get now: not Studio's, and free on this computer.
func (s *Server) previewPorts() []int {
	s.mu.Lock()
	defer s.mu.Unlock()
	first := s.FirstPreviewPort
	if first == 0 {
		first = s.DefaultPort + 10019 // 17900
	}
	var out []int
	for port := first; port < first+PreviewPortCount && port <= 65535; port++ {
		if port == s.port || slices.Contains(s.Reserved, port) {
			continue
		}
		free := true
		for _, a := range s.addrsLocked() {
			l, err := s.listen(netip.AddrPortFrom(a, uint16(port)).String())
			if err != nil {
				free = false
				break
			}
			_ = l.Close()
		}
		if free {
			out = append(out, port)
		}
	}
	return out
}

// addrsLocked are the addresses the listener is on.
func (s *Server) addrsLocked() []netip.Addr {
	var out []netip.Addr
	for key := range s.listeners {
		if ap, err := netip.ParseAddrPort(key); err == nil {
			out = append(out, ap.Addr())
		}
	}
	return out
}

// PreviewLogin opens the preview of a computer's port to devices, and returns the address at
// which this device opens it: it works once, within a minute. path is the page to land on, and
// local the address the device reached Studio on. That the device may see the computer is the
// caller's to check.
func (s *Server) PreviewLogin(ctx context.Context, device, sandboxID string, port int, path string, local net.Addr) (string, error) {
	next, err := previewPath(path)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	on, listening := s.previewsOn, len(s.listeners) > 0
	s.mu.Unlock()
	if !on {
		return "", ErrPreviewsOff
	}
	if !listening {
		return "", ErrOff
	}
	now := s.Devices.clock()
	id := previewID(sandboxID, port)
	for tries := 0; ; tries++ {
		problem, err := s.openPreview(ctx, id, sandboxID, port, now)
		if err != nil {
			return "", err
		}
		if problem == "" {
			return s.appLogin(device, id, next, local)
		}
		// Another program has the port that this preview had before: it gets another.
		if tries == 3 || !strings.HasPrefix(problem, portTaken) {
			return "", errors.New(problem)
		}
		if err := s.Store.SkipDevicePort(ctx, sandboxID, port); err != nil {
			return "", err
		}
	}
}

// openPreview opens the preview id of a computer's port on its port for devices, and says what is in
// the way, if anything.
func (s *Server) openPreview(ctx context.Context, id, sandboxID string, port int, now time.Time) (problem string, err error) {
	at, err := s.Store.OpenDevicePreview(ctx, sandboxID, port, s.previewPorts(), now.Add(-previewPortKept))
	if errors.Is(err, store.ErrNoDevicePort) {
		return "", fmt.Errorf("%w: %d were used within the last month", err, PreviewPortCount)
	}
	if err != nil {
		return "", err
	}
	app := DeviceApp{ID: id, Title: fmt.Sprintf("port %d", port), Port: at.DevicePort, SandboxID: sandboxID, SandboxPort: port, Reused: at.Reused}

	s.applyMu.Lock()
	apps := s.deviceApps(ctx)
	s.mu.Lock()
	if !s.previewsOn { // turned off meanwhile
		s.mu.Unlock()
		s.applyMu.Unlock()
		return "", ErrPreviewsOff
	}
	for old, p := range s.previews {
		if p.app.Port == app.Port && old != id { // its port went to this one
			delete(s.previews, old)
		}
	}
	if s.previews == nil {
		s.previews = map[string]openPreview{}
	}
	s.previews[id] = openPreview{app: app, until: now.Add(appTicketFor + appSessionFor)}
	apps = slices.DeleteFunc(apps, func(a DeviceApp) bool { return a.ID == id })
	s.openAppsLocked(s.addrsLocked(), append(apps, app))
	problem = s.appProblems[id]
	s.mu.Unlock()
	s.applyMu.Unlock()
	return problem, nil
}

// previewPath is the page a preview opens on, as an address below its own origin.
func previewPath(p string) (string, error) {
	if p == "" {
		return "/", nil
	}
	u, err := url.Parse(p)
	if err != nil || len(p) > maxPreviewPath || !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") || strings.ContainsAny(p, "\\\x00\r\n") ||
		u.IsAbs() || u.Host != "" {
		return "", fmt.Errorf("%w: a preview's page must be a path that starts with a single /", ErrInvalid)
	}
	return u.String(), nil
}
