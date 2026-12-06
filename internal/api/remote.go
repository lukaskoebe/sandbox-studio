package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/remote"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// Remote access (docs/remote-access.md): the settings, pairing and the paired devices. Only a
// loopback session changes the settings or pairs a device (tiers.go); a device may list the
// devices and revoke them.

// RemoteLogEntry is an entry of the remote access log.
type RemoteLogEntry struct {
	ID       int64     `json:"id"`
	At       time.Time `json:"at" doc:"When it happened; for grouped failed attempts, the last one"`
	Kind     string    `json:"kind" enum:"paired,denied,revoked,expired,new-ip,failed"`
	DeviceID string    `json:"deviceId,omitempty"`
	Device   string    `json:"device,omitempty" doc:"The device's name"`
	IP       string    `json:"ip,omitempty"`
	Detail   string    `json:"detail,omitempty" doc:"Who revoked a device, the browser that paired, the address a device came from before, or what failed"`
	Count    int       `json:"count" doc:"How many failed attempts the entry groups: one per address and hour"`
}

func (s *Server) remoteOn() error {
	if s.Remote == nil {
		return huma.Error503ServiceUnavailable("remote access isn't available in this Studio")
	}
	return nil
}

func remoteError(err error) error {
	switch {
	case errors.Is(err, remote.ErrInvalid):
		return huma.Error422UnprocessableEntity(err.Error())
	case errors.Is(err, remote.ErrOff), errors.Is(err, remote.ErrPairingGone):
		return huma.Error409Conflict(err.Error())
	}
	return apiError(err)
}

// who names the session that did something, for the log.
func who(ctx context.Context) string {
	if d, ok := remote.DeviceFrom(ctx); ok {
		return "by " + d.Name
	}
	return "on the host"
}

func (s *Server) registerRemote(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "getRemoteAccess", Method: http.MethodGet, Path: "/api/remote", Tags: []string{"remote"},
		Description: "Remote access as Settings shows it: whether the listener is on, its address and names, the interfaces it can bind, and the CA.",
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body remote.Access }, error) {
		if err := s.remoteOn(); err != nil {
			return nil, err
		}
		v, err := s.Remote.View(ctx)
		return &struct{ Body remote.Access }{v}, remoteError(err)
	})

	type updateIn struct {
		Body struct {
			remote.Settings
			Suffix *string `json:"suffix,omitempty" doc:"The DNS suffix of the CA made when remote access is first turned on, such as fritz.box; a CA that exists keeps its own"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "updateRemoteAccess", Method: http.MethodPut, Path: "/api/remote", Tags: []string{"remote"},
		Description: "Saves the interfaces, port and name, and applies them. Ticking a first interface turns remote access on, and makes the CA if there is none. No interface turns it off. Only on the host.",
	}, func(ctx context.Context, in *updateIn) (*struct{ Body remote.Access }, error) {
		if err := s.remoteOn(); err != nil {
			return nil, err
		}
		if in.Body.Interfaces == nil {
			in.Body.Interfaces = []string{}
		}
		v, err := s.Remote.Update(ctx, remote.Update{Settings: in.Body.Settings, Suffix: in.Body.Suffix})
		return &struct{ Body remote.Access }{v}, remoteError(err)
	})

	type caIn struct {
		Body struct {
			Suffix string `json:"suffix" maxLength:"253" doc:"Your DNS suffix, such as fritz.box; empty allows .local and home.arpa only"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "createRemoteCA", Method: http.MethodPost, Path: "/api/remote/ca", Tags: []string{"remote"},
		Description: "Makes a new CA, which replaces the old one: every device has to install it again. Paired devices stay paired. Only on the host.",
	}, func(ctx context.Context, in *caIn) (*struct{ Body remote.Access }, error) {
		if err := s.remoteOn(); err != nil {
			return nil, err
		}
		v, err := s.Remote.NewCA(ctx, strings.TrimSpace(in.Body.Suffix))
		return &struct{ Body remote.Access }{v}, remoteError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "openRemotePairing", Method: http.MethodPost, Path: "/api/remote/pairings", Tags: []string{"remote"},
		DefaultStatus: http.StatusCreated,
		Description:   "Opens a pairing for a new device, closing any other: QR 2 and the code. Remote access must be on. Only on the host.",
	}, func(_ context.Context, _ *struct{}) (*struct{ Body remote.PairingView }, error) {
		if err := s.remoteOn(); err != nil {
			return nil, err
		}
		v, err := s.Remote.OpenPairing()
		return &struct{ Body remote.PairingView }{v}, remoteError(err)
	})

	type pairingIn struct {
		ID string `path:"id" doc:"Pairing ID"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "getRemotePairing", Method: http.MethodGet, Path: "/api/remote/pairings/{id}", Tags: []string{"remote"},
		Description: "The pairing: open, claimed by a phone (with its name and match words), allowed or closed. Only on the host.",
	}, func(_ context.Context, in *pairingIn) (*struct{ Body remote.PairingView }, error) {
		if err := s.remoteOn(); err != nil {
			return nil, err
		}
		v, err := s.Remote.Pairing(in.ID)
		return &struct{ Body remote.PairingView }{v}, remoteError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "allowRemotePairing", Method: http.MethodPost, Path: "/api/remote/pairings/{id}/allow", Tags: []string{"remote"},
		Description: "Makes the phone that claimed the pairing a paired device. Only on the host.",
	}, func(ctx context.Context, in *pairingIn) (*struct{ Body remote.PairingView }, error) {
		if err := s.remoteOn(); err != nil {
			return nil, err
		}
		v, err := s.Remote.AllowPairing(ctx, in.ID)
		return &struct{ Body remote.PairingView }{v}, remoteError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "denyRemotePairing", Method: http.MethodPost, Path: "/api/remote/pairings/{id}/deny", Tags: []string{"remote"},
		Description: "Refuses the phone that claimed the pairing, and closes it. Only on the host.",
	}, func(ctx context.Context, in *pairingIn) (*struct{ Body remote.PairingView }, error) {
		if err := s.remoteOn(); err != nil {
			return nil, err
		}
		v, err := s.Remote.DenyPairing(ctx, in.ID)
		return &struct{ Body remote.PairingView }{v}, remoteError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "cancelRemotePairing", Method: http.MethodDelete, Path: "/api/remote/pairings/{id}", Tags: []string{"remote"},
		DefaultStatus: http.StatusNoContent,
		Description:   "Closes the pairing. Only on the host.",
	}, func(_ context.Context, in *pairingIn) (*struct{}, error) {
		if err := s.remoteOn(); err != nil {
			return nil, err
		}
		s.Remote.CancelPairing(in.ID)
		return nil, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "listRemoteDevices", Method: http.MethodGet, Path: "/api/remote/devices", Tags: []string{"remote"},
		Description: "The paired devices, oldest first.",
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body []remote.Device }, error) {
		if err := s.remoteOn(); err != nil {
			return nil, err
		}
		list, err := s.Remote.Devices.List(ctx)
		return &struct{ Body []remote.Device }{list}, remoteError(err)
	})

	type deviceIn struct {
		ID string `path:"id" doc:"Device ID"`
	}
	type renameIn struct {
		ID   string `path:"id" doc:"Device ID"`
		Body struct {
			Name string `json:"name" minLength:"1" maxLength:"64"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "renameRemoteDevice", Method: http.MethodPatch, Path: "/api/remote/devices/{id}", Tags: []string{"remote"},
		DefaultStatus: http.StatusNoContent,
		Description:   "Names a device. Only on the host.",
	}, func(ctx context.Context, in *renameIn) (*struct{}, error) {
		if err := s.remoteOn(); err != nil {
			return nil, err
		}
		if strings.TrimSpace(in.Body.Name) == "" {
			return nil, huma.Error422UnprocessableEntity("the name is empty")
		}
		return nil, remoteError(s.Remote.Devices.Rename(ctx, in.ID, in.Body.Name))
	})

	huma.Register(api, huma.Operation{
		OperationID: "revokeRemoteDevice", Method: http.MethodDelete, Path: "/api/remote/devices/{id}", Tags: []string{"remote"},
		DefaultStatus: http.StatusNoContent,
		Description:   "Revokes a device: its next request is refused, and its event streams, terminals and live views close now. A device may revoke itself.",
	}, func(ctx context.Context, in *deviceIn) (*struct{}, error) {
		if err := s.remoteOn(); err != nil {
			return nil, err
		}
		_, err := s.Remote.Devices.Revoke(context.WithoutCancel(ctx), who(ctx), in.ID)
		return nil, remoteError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "revokeAllRemoteDevices", Method: http.MethodPost, Path: "/api/remote/devices/revoke-all", Tags: []string{"remote"},
		Description: "Revokes every device and turns remote access off. Turning it on again needs the host.",
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body remote.Access }, error) {
		if err := s.remoteOn(); err != nil {
			return nil, err
		}
		v, err := s.Remote.RevokeAll(context.WithoutCancel(ctx), who(ctx))
		return &struct{ Body remote.Access }{v}, remoteError(err)
	})

	type logIn struct {
		Limit int `query:"limit" minimum:"1" maximum:"1000" default:"200"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "listRemoteLog", Method: http.MethodGet, Path: "/api/remote/log", Tags: []string{"remote"},
		Description: "The remote access log, newest first: pairings, revokes, visits from a new address, and failed attempts grouped per address and hour.",
	}, func(ctx context.Context, in *logIn) (*struct{ Body []RemoteLogEntry }, error) {
		if err := s.remoteOn(); err != nil {
			return nil, err
		}
		list, err := s.Remote.Entries(ctx, in.Limit)
		if err != nil {
			return nil, remoteError(err)
		}
		out := make([]RemoteLogEntry, 0, len(list))
		for _, e := range list {
			out = append(out, RemoteLogEntry{ID: e.ID, At: e.At, Kind: e.Kind, DeviceID: e.DeviceID, Device: e.Device, IP: e.IP, Detail: e.Detail, Count: e.Count})
		}
		return &struct{ Body []RemoteLogEntry }{out}, nil
	})
}

// deviceMayDecide says whether a paired device may make decision d on approval a, or why
// not. A device steers: it may deny or dismiss anything, answer a network request once or with
// a rule for its exact host in the teammate's usual scope, and allow browser clicks. Pushes,
// reviews, credentials, souls, MCP and wildcard rules need the host until passkeys come.
func deviceMayDecide(a ApprovalView, action, host, scope string, remember bool) error {
	switch action {
	case "deny", "deny_once", "dismiss":
		return nil
	}
	refuse := func(why string) error {
		return huma.Error403Forbidden(why + " " + remote.HostOnly)
	}
	if remember {
		return refuse("Remembering a decision needs the host.")
	}
	switch a.Kind {
	case "network", "network.request":
		switch action {
		case "allow_once", "allow_site", "allow_session":
			return nil
		}
		if strings.Contains(host, "*") {
			return refuse("A wildcard rule needs the host. Allow the exact host here, or once.")
		}
		usual := "environment"
		if a.Teammate != nil && a.Teammate.ApprovalScope != "" {
			usual = a.Teammate.ApprovalScope
		}
		if scope == "" {
			scope = "environment"
		}
		if scopeRank(scope) > scopeRank(usual) {
			return refuse("A rule wider than the teammate's usual scope needs the host.")
		}
		return nil
	case "browser.action", "browser.control", "browser.show":
		return nil
	}
	return refuse("Allowing this needs the host.")
}

func scopeRank(scope string) int {
	switch scope {
	case "sandbox":
		return 0
	case "teammate":
		return 1
	}
	return 2
}

// approvalForDevice loads the approval a device decides, to check the decision against.
func (s *Server) approvalForDevice(ctx context.Context, env, id string) (ApprovalView, error) {
	a, err := s.Store.Approval(ctx, env, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return ApprovalView{}, huma.Error404NotFound(err.Error())
		}
		return ApprovalView{}, apiError(err)
	}
	return s.approvalView(ctx, a), nil
}
