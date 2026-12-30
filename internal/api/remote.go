package api

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/gitreview"
	"github.com/lukaskoebe/sandbox-studio/internal/nextstep"
	"github.com/lukaskoebe/sandbox-studio/internal/policy"
	"github.com/lukaskoebe/sandbox-studio/internal/remote"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
	"github.com/lukaskoebe/sandbox-studio/internal/suggest"
)

// Remote access (docs/remote-access.md): the settings, pairing and the paired devices. Only a
// loopback session changes the settings or pairs a device (tiers.go); a device may list the
// devices and revoke them.

// RemoteLogEntry is an entry of the remote access log.
type RemoteLogEntry struct {
	ID       int64     `json:"id"`
	At       time.Time `json:"at" doc:"When it happened; for grouped failed attempts, the last one"`
	Kind     string    `json:"kind" enum:"paired,denied,revoked,expired,new-ip,failed,passkey-added,passkey-removed,signed-in,step-up"`
	DeviceID string    `json:"deviceId,omitempty"`
	Device   string    `json:"device,omitempty" doc:"The device's name"`
	IP       string    `json:"ip,omitempty"`
	Detail   string    `json:"detail,omitempty" doc:"Who revoked a device, the browser that paired, the address a device came from before, which passkey was added, removed or checked, or what failed"`
	Count    int       `json:"count" doc:"How many failed attempts the entry groups: one per address and hour"`
}

func (s *Server) remoteOn() error {
	if s.Remote == nil {
		return huma.Error503ServiceUnavailable("remote access isn't available in this Studio")
	}
	return nil
}

func remoteError(err error) error {
	var p *remote.Problem
	switch {
	case errors.As(err, &p):
		return &huma.ErrorModel{Type: p.Type, Status: p.Status, Title: p.Title, Detail: p.Detail}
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

	type untickedOut struct {
		Body struct {
			Networks []remote.UntickedNetwork `json:"networks" nullable:"false" doc:"The networks this computer is on now that aren't ticked; empty while remote access is off, listens somewhere, or rebinds"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "getRemoteUnticked", Method: http.MethodGet, Path: "/api/remote/unticked", Tags: []string{"remote"},
		Description: "While remote access is on but listens on no network, the networks this computer is on now that aren't ticked: Home's notice. Cheap: it lists the interfaces, and looks up no name.",
	}, func(ctx context.Context, _ *struct{}) (*untickedOut, error) {
		out := &untickedOut{}
		out.Body.Networks = []remote.UntickedNetwork{}
		if s.Remote != nil {
			if list := s.Remote.Unticked(); list != nil {
				out.Body.Networks = list
			}
		}
		return out, nil
	})

	type updateIn struct {
		Body struct {
			remote.Settings
			Suffix *string `json:"suffix,omitempty" doc:"The DNS suffix of the CA made when remote access is first turned on, such as lan; a CA that exists keeps its own"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "updateRemoteAccess", Method: http.MethodPut, Path: "/api/remote", Tags: []string{"remote"},
		Description: "Saves the networks, port and name, and applies them. Ticking a first network turns remote access on, and makes the CA if there is none. No network turns it off. A network is an interface with its subnet: Studio listens on the interface's addresses in that subnet only. Only on the host.",
	}, func(ctx context.Context, in *updateIn) (*struct{ Body remote.Access }, error) {
		if err := s.remoteOn(); err != nil {
			return nil, err
		}
		if in.Body.Networks == nil {
			in.Body.Networks = []remote.Network{}
		}
		v, err := s.Remote.Update(ctx, remote.Update{Settings: in.Body.Settings, Suffix: in.Body.Suffix})
		return &struct{ Body remote.Access }{v}, remoteError(err)
	})

	type offlineIn struct {
		Body struct {
			Days int `json:"days" enum:"0,1,3,7" doc:"How many days after its last contact a device can show what it kept; 0 keeps nothing"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "setRemoteOffline", Method: http.MethodPut, Path: "/api/remote/offline", Tags: []string{"remote"},
		Summary:     "Set how long devices keep offline copies",
		Description: "A paired browser keeps what it last showed of Studio, to read without a connection, for this many days after its last contact. 0 turns that off: each device drops its copies on its next contact. Only on the host.",
	}, func(ctx context.Context, in *offlineIn) (*struct{ Body remote.Access }, error) {
		if err := s.remoteOn(); err != nil {
			return nil, err
		}
		v, err := s.Remote.SetOffline(ctx, in.Body.Days)
		return &struct{ Body remote.Access }{v}, remoteError(err)
	})

	type remotePreviewsIn struct {
		Body struct {
			On bool `json:"on" doc:"Paired devices may open previews"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "setRemotePreviews", Method: http.MethodPut, Path: "/api/remote/previews", Tags: []string{"remote"},
		Summary: "Let paired devices open previews",
		Description: "Each preview a device opens gets a port of its own at this computer's address, from where it reaches neither Studio nor another " +
			"preview (docs/design/apps.md). Studio then answers devices by its names only, and needs one (422). Off ends what devices have open. Only on the host.",
	}, func(ctx context.Context, in *remotePreviewsIn) (*struct{ Body remote.Access }, error) {
		if err := s.remoteOn(); err != nil {
			return nil, err
		}
		v, err := s.Remote.SetPreviews(ctx, in.Body.On)
		return &struct{ Body remote.Access }{v}, remoteError(err)
	})

	type caIn struct {
		Body struct {
			Suffix string `json:"suffix" maxLength:"253" doc:"Your DNS suffix, such as lan; empty allows .local and home.arpa only"`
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
		OperationID: "setRemoteCertificate", Method: http.MethodPut, Path: "/api/remote/certificate", Tags: []string{"remote"},
		Summary:     "Serve your own certificate for its names",
		Description: "Points the listener at a certificate and key file in PEM, such as what tailscale cert writes for a tailnet name. Devices that open one of its names get it, and need no Studio CA; every other name keeps Studio's own certificate. Studio reads the files again when they change. Refused, saying why, when a file doesn't parse, the key isn't the certificate's, the certificate isn't valid now, or none of its names lead to an address remote access listens on. Only on the host.",
	}, func(ctx context.Context, in *struct{ Body remote.OwnCertFiles }) (*struct{ Body remote.Access }, error) {
		if err := s.remoteOn(); err != nil {
			return nil, err
		}
		v, err := s.Remote.SetOwnCert(ctx, in.Body)
		return &struct{ Body remote.Access }{v}, remoteError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "removeRemoteCertificate", Method: http.MethodDelete, Path: "/api/remote/certificate", Tags: []string{"remote"},
		Summary:     "Stop serving your own certificate",
		Description: "Devices get Studio's own certificate for every name again. A name devices use that only your certificate covered goes too. Only on the host.",
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body remote.Access }, error) {
		if err := s.remoteOn(); err != nil {
			return nil, err
		}
		v, err := s.Remote.RemoveOwnCert(ctx)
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
		OperationID: "allowRemotePasskey", Method: http.MethodPost, Path: "/api/remote/devices/{id}/passkey-window", Tags: []string{"remote"},
		Description: "Lets the device add a passkey without a passkey check for the next 10 minutes, as it may right after pairing. Only on the host.",
	}, func(ctx context.Context, in *deviceIn) (*struct{ Body remote.Device }, error) {
		if err := s.remoteOn(); err != nil {
			return nil, err
		}
		d, err := s.Remote.Devices.AllowPasskey(ctx, in.ID)
		return &struct{ Body remote.Device }{d}, remoteError(err)
	})

	type passkeyIn struct {
		ID      string `path:"id" doc:"Device ID"`
		Passkey string `path:"passkey" doc:"The passkey's ID, as the device lists it"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "deleteRemotePasskey", Method: http.MethodDelete, Path: "/api/remote/devices/{id}/passkeys/{passkey}", Tags: []string{"remote"},
		DefaultStatus: http.StatusNoContent,
		Description:   "Removes a device's passkey: it no longer signs the device in or opens its step-up window. The passkey stays in the phone's keychain until removed there. A device may remove its own last passkey; any other needs a passkey check on it.",
	}, func(ctx context.Context, in *passkeyIn) (*struct{}, error) {
		if err := s.remoteOn(); err != nil {
			return nil, err
		}
		return nil, remoteError(s.Remote.Devices.RemovePasskey(ctx, who(ctx), in.ID, in.Passkey))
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

// stepUpKinds are the approvals a device may allow after a passkey check: pushes and pull
// requests, what is posted to a forge in the user's name, credentials, teammates' souls,
// plans, memories, schedules, apps and turn budgets, agents' permissions, and MCP servers. Any other kind, and any kind
// added later, stays the host's.
var stepUpKinds = map[string]bool{
	"git.push": true, "git.pr": true, "git.review": true, "git.comment": true, "git.resolve": true, "git.merge": true,
	"git.credential": true, "browser.credential": true, "credential.issue": true,
	"teammate.soul": true, "lead.plan": true, "memory.share": true, "memory.conflict": true, "chat.permission": true,
	"mcp.call": true, "mcp.tools": true, "mcp.connect": true, "mcp.login": true, "mcp.scripting": true, "mcp.limit": true,
	"mcp.watch": true, "task.schedule": true, "teammate.budget": true, "teammate.ask": true, "app.publish": true,
}

// deviceMayDecide says whether the paired device a request came from may make decision d on
// approval a, or why not. A device steers: it may deny or dismiss anything, answer a network
// request once, or allow it with a rule for the request's own host and port in the teammate's
// usual scope, and allow browser clicks. After a passkey check it may also remember a
// decision, allow other hosts, wildcards, other or any ports and wider rules, and allow the
// step-up kinds. Anything else needs the host. ports nil means the request's default ports.
func deviceMayDecide(ctx context.Context, a ApprovalView, action string, lifetime approvals.Lifetime, host string, ports []int, scope string, remember bool) error {
	switch action {
	case "deny", "deny_once", "dismiss":
		return nil
	}
	stepUp := func() error {
		if p := remote.StepUpProblem(ctx); p != nil {
			return &huma.ErrorModel{Type: p.Type, Status: p.Status, Title: p.Title, Detail: p.Detail}
		}
		return nil
	}
	if remember {
		return stepUp()
	}
	switch a.Kind {
	case "network", "network.request":
		switch action {
		case "allow_once", "allow_site", "allow_session":
			return nil
		}
		if lifetime.Kind == approvals.Once || lifetime.Kind == approvals.Session {
			return nil // the same answers, in the lifetime's words: no rule is made
		}
		var asked policy.NetworkRequest
		if a.Network != nil {
			asked = *a.Network
		}
		if host != "" && !strings.EqualFold(host, asked.Host) {
			return stepUp() // another host, or a wildcard
		}
		if ports != nil && (len(ports) != 1 || ports[0] != asked.Port) {
			return stepUp() // empty means any port
		}
		usual := "environment"
		if a.Teammate != nil && a.Teammate.ApprovalScope != "" {
			usual = a.Teammate.ApprovalScope
		}
		if scope == "" {
			scope = "environment"
		}
		if scopeRank(scope) > scopeRank(usual) {
			return stepUp()
		}
		return nil
	case "browser.action", "browser.control", "browser.show":
		return nil
	case nextstep.Kind:
		return nil // a message in a chat, which a device may send
	}
	if stepUpKinds[a.Kind] {
		return stepUp()
	}
	// A proposal on a teammate's Studio repository changes the settings its files stand for:
	// the strictest of their operations' tiers decides, and a step-up at least, since a
	// proposal may relax what it changes.
	if a.Kind == gitreview.KindProposal {
		var files []string
		if a.RepoProposal != nil {
			files = a.RepoProposal.Files
		}
		for _, op := range proposalOperations(files) {
			if !stepUpKinds[op] && TierOf(op) != remote.StepUp && TierOf(op) != remote.Steer {
				return huma.Error403Forbidden("Allowing this needs the host. " + remote.HostOnly)
			}
		}
		return stepUp()
	}
	// A suggested change is applied with its settings operation, so that operation's tier
	// decides (docs/design/agent-work-and-review.md#7-suggested-changes).
	if suggest.Is(a.Kind) {
		switch TierOf(suggest.Operation(a.Kind)) {
		case remote.Steer:
			return nil
		case remote.StepUp:
			return stepUp()
		}
	}
	return huma.Error403Forbidden("Allowing this needs the host. " + remote.HostOnly)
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

// proposalOperations are the settings operations a proposal's files stand for (the module
// interface's FileType.Operation); a file without one counts as updateTeammate.
func proposalOperations(files []string) []string {
	var out []string
	for _, f := range files {
		op := "updateTeammate"
		if _, t, ok := studiorepo.ModuleOf(f); ok && t.Operation != "" {
			op = t.Operation
		}
		if !slices.Contains(out, op) {
			out = append(out, op)
		}
	}
	return out
}
