package apps

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/remote"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// Served apps on paired devices: a switch of the user's on the computer running Studio, off for
// every app. The listeners, the sign-in and what keeps an app's page to itself are the remote
// listener's (internal/remote/apps.go); this file says which apps there are and where they run.

// Devices is the remote listener (remote.Server).
type Devices interface {
	// FreeAppPort finds a port for an app that has none, not one of used.
	FreeAppPort(used map[int]bool) (int, error)
	// AppsChanged opens and closes the ports of apps anew, soon; CloseApp closes one now.
	AppsChanged()
	CloseApp(id string)
	// AppProblem says why devices don't reach an app they may open.
	AppProblem(id string) string
}

var _ Devices = (*remote.Server)(nil)
var _ remote.Apps = (*Service)(nil)

// ErrDevices is a switch that can't be turned on now, and says why.
var ErrDevices = errors.New("the app can't open on devices")

// SetDevices lets paired devices open a served app, or no longer.
func (s *Service) SetDevices(ctx context.Context, envID, id string, on bool) (AppState, error) {
	a, err := s.Store.App(ctx, envID, id)
	if err != nil {
		return AppState{}, err
	}
	if a.Serve == nil {
		return AppState{}, fmt.Errorf("%w: it is a page, which devices open already", ErrDevices)
	}
	if s.Devices == nil {
		return AppState{}, fmt.Errorf("%w: remote access isn't available", ErrDevices)
	}
	port := 0
	if on && a.DevicePort == 0 {
		used, err := s.Store.AppPorts(ctx)
		if err != nil {
			return AppState{}, err
		}
		if port, err = s.Devices.FreeAppPort(used); err != nil {
			return AppState{}, fmt.Errorf("%w: %w", ErrDevices, err)
		}
	}
	if _, err := s.Store.SetAppDevices(ctx, envID, id, on, port); err != nil {
		return AppState{}, err
	}
	if !on {
		s.Devices.CloseApp(id)
	}
	s.Devices.AppsChanged()
	s.publish(envID)
	return s.Of(ctx, envID, id)
}

// ForDevices lists the apps paired devices may open.
func (s *Service) ForDevices(ctx context.Context) ([]remote.DeviceApp, error) {
	list, err := s.Store.DeviceApps(ctx)
	if err != nil {
		return nil, err
	}
	var out []remote.DeviceApp
	for _, a := range list {
		out = append(out, remote.DeviceApp{ID: a.ID, Title: a.Title, Port: a.DevicePort})
	}
	return out, nil
}

// EnterApp says where an app runs for a device's request, and counts the request as a use. A
// page of one that doesn't answer starts it, and shows that until it does.
func (s *Service) EnterApp(w http.ResponseWriter, r *http.Request, id string, page bool) (string, int, func(), bool) {
	a, err := s.Store.DeviceApp(r.Context(), id)
	if err != nil {
		http.Error(w, "This app isn't open to devices.", http.StatusNotFound)
		return "", 0, nil, false
	}
	sb, err := s.computer(r.Context(), a)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		http.Error(w, "The app can't be reached.", http.StatusBadGateway)
		return "", 0, nil, false
	}
	if err != nil || page && !s.answers(r.Context(), sb.ID, a.Serve.Port, 2*time.Second) {
		v, err := s.Of(r.Context(), a.EnvironmentID, a.ID)
		if err != nil {
			http.Error(w, "The app can't be reached.", http.StatusBadGateway)
			return "", 0, nil, false
		}
		s.wait(w, r, v)
		return "", 0, nil, false
	}
	return sb.ID, a.Serve.Port, s.enter(portKey(sb.ID, a.Serve.Port)), true
}

// DialApp connects to a port of a computer EnterApp named.
func (s *Service) DialApp(ctx context.Context, sandboxID string, port int) (net.Conn, error) {
	vms := s.computers()
	if vms == nil {
		return nil, errors.New("Studio is starting")
	}
	return vms.Dial(ctx, sandboxID, port)
}
