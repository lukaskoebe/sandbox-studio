package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/autostart"
	"github.com/lukaskoebe/sandbox-studio/internal/diagnostics"
	"github.com/lukaskoebe/sandbox-studio/internal/doctor"
	"github.com/lukaskoebe/sandbox-studio/internal/hostdisk"
	"github.com/lukaskoebe/sandbox-studio/internal/imagecache"
	"github.com/lukaskoebe/sandbox-studio/internal/reports"
	"github.com/lukaskoebe/sandbox-studio/internal/sandboxes"
	"github.com/lukaskoebe/sandbox-studio/internal/sshconfig"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/updates"
)

// System backs the install-wide settings: the doctor, autostart and the update check.
// They are not part of any environment.
type System struct {
	Doctor    func(context.Context) doctor.Report
	Autostart *autostart.Service
	Updates   *updates.Checker
	// SSH is SSH access, and SSHSandboxes the sandboxes its config names.
	SSH          *sshconfig.Service
	SSHSandboxes func(context.Context) ([]store.Sandbox, error)
	// Shutdown shuts Studio down, as Ctrl-C does, and Restart shuts it down to start again.
	Shutdown func()
	Restart  func()
	// For the diagnostics report: msb's version, the last n lines of Studio's log, the data
	// directory, and the user and machine names (reports.SystemNames when nil), which the
	// report replaces.
	MSBVersion string
	Log        func(n int) []string
	DataDir    string
	HostNames  func() []reports.Name
	// ArchiveFiles are the logs and crash files a diagnostics archive holds the end of.
	ArchiveFiles func() []diagnostics.File
	// HostDisk watches the free space of the host's disk; nil says ok.
	HostDisk *hostdisk.Watch
	// Images removes the old base images; nil answers that they are not available.
	Images *imagecache.Cleaner
}

// The API's names for the system types, so that the generated schemas say what they are.
type (
	// HostCheck is one doctor check.
	HostCheck doctor.Check
	// AutostartStatus describes the start-at-login entry.
	AutostartStatus autostart.Status
	// UpdateState is the update check's setting and last result.
	UpdateState updates.State
	// HostDisk is how full the host's disk is.
	HostDisk hostdisk.State
)

// SSHHost is the host name of a sandbox in Studio's SSH config.
type SSHHost struct {
	Alias     string `json:"alias" doc:"The host name SSH clients connect to, such as my-app.studio"`
	SandboxID string `json:"sandboxId"`
}

// SSHAccess says whether SSH clients reach the sandboxes, and as which hosts.
type SSHAccess struct {
	sshconfig.Status
	Hosts []SSHHost `json:"hosts" doc:"A host per sandbox, in every environment"`
}

// DoctorReport is the result of the host checks.
type DoctorReport struct {
	Status    doctor.Status `json:"status" enum:"ok,warn,fail" doc:"The worst status of all checks"`
	Checks    []HostCheck   `json:"checks"`
	CheckedAt time.Time     `json:"checkedAt"`
}

func doctorReport(r doctor.Report) DoctorReport {
	out := DoctorReport{Status: r.Status, CheckedAt: r.CheckedAt, Checks: make([]HostCheck, len(r.Checks))}
	for i, c := range r.Checks {
		out.Checks[i] = HostCheck(c)
	}
	return out
}

type updateModeIn struct {
	Body struct {
		Mode string `json:"mode" enum:"off,tell,install"`
	}
}

type toggleIn struct {
	Body struct {
		Enabled bool `json:"enabled"`
	}
}

func (s *Server) registerSystem(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "getDoctor", Method: http.MethodGet, Path: "/api/system/doctor", Tags: []string{"system"},
		Summary: "Run the host checks",
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body DoctorReport }, error) {
		if s.System.Doctor == nil {
			return nil, huma.Error503ServiceUnavailable("the doctor is not available")
		}
		return &struct{ Body DoctorReport }{doctorReport(s.System.Doctor(ctx))}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "getHostDisk", Method: http.MethodGet, Path: "/api/system/host-disk", Tags: []string{"system"},
		Summary: "Say how full the host's disk is",
		Description: "The free space of the fuller of the disks Studio's data directory and microsandbox's home are on, looked at now. " +
			"Under warnBelow Home warns; under refuseBelow Studio refuses to create, fork or import a computer (507), while running computers keep going.",
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body HostDisk }, error) {
		if s.System.HostDisk == nil {
			return &struct{ Body HostDisk }{HostDisk{Level: hostdisk.OK, WarnBelow: hostdisk.WarnBelow, RefuseBelow: hostdisk.RefuseBelow}}, nil
		}
		return &struct{ Body HostDisk }{HostDisk(s.System.HostDisk.Check())}, nil
	})

	type nestedVirt struct {
		Supported bool   `json:"supported" doc:"Whether a sandbox can have nested virtualization here, so it can run VMs of its own"`
		Reason    string `json:"reason,omitempty" doc:"Why it can't, and what would make it possible"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "getNestedVirt", Method: http.MethodGet, Path: "/api/system/nested-virt", Tags: []string{"system"},
		Summary:     "Say whether sandboxes can have nested virtualization on this host",
		Description: "microsandbox says so for the host's hypervisor: Linux and Windows on x86-64 with nested virtualization turned on, and Macs with an M3 or later and macOS 15. A sandbox gets it when it is created (nestedVirt) or by a rebase.",
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body nestedVirt }, error) {
		ok, why := s.Sandboxes.NestedVirtSupport(ctx)
		return &struct{ Body nestedVirt }{nestedVirt{Supported: ok, Reason: why}}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "getAutostart", Method: http.MethodGet, Path: "/api/system/autostart", Tags: []string{"system"},
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body AutostartStatus }, error) {
		if s.System.Autostart == nil {
			return &struct{ Body AutostartStatus }{}, nil
		}
		st, err := s.System.Autostart.Status()
		return &struct{ Body AutostartStatus }{AutostartStatus(st)}, autostartError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "setAutostart", Method: http.MethodPut, Path: "/api/system/autostart", Tags: []string{"system"},
		Summary: "Start Studio at login, or stop doing so",
	}, func(ctx context.Context, in *toggleIn) (*struct{ Body AutostartStatus }, error) {
		if s.System.Autostart == nil {
			return nil, huma.Error422UnprocessableEntity(autostart.ErrUnsupported.Error())
		}
		var st autostart.Status
		var err error
		if in.Body.Enabled {
			st, err = s.System.Autostart.Enable()
		} else {
			st, err = s.System.Autostart.Disable()
		}
		return &struct{ Body AutostartStatus }{AutostartStatus(st)}, autostartError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "getSSHAccess", Method: http.MethodGet, Path: "/api/system/ssh", Tags: []string{"system"},
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body SSHAccess }, error) {
		if s.System.SSH == nil {
			return nil, huma.Error503ServiceUnavailable("SSH access is not available")
		}
		st, err := s.System.SSH.Status()
		if err != nil {
			return nil, apiError(err)
		}
		return s.sshAccess(ctx, st)
	})

	huma.Register(api, huma.Operation{
		OperationID: "setSSHAccess", Method: http.MethodPut, Path: "/api/system/ssh", Tags: []string{"system"},
		Summary: "Include Studio's SSH config in the user's ~/.ssh/config, or stop doing so",
	}, func(ctx context.Context, in *toggleIn) (*struct{ Body SSHAccess }, error) {
		if s.System.SSH == nil {
			return nil, huma.Error503ServiceUnavailable("SSH access is not available")
		}
		var st sshconfig.Status
		var err error
		if in.Body.Enabled {
			st, err = s.System.SSH.Enable()
		} else {
			st, err = s.System.SSH.Disable()
		}
		if we := (*sshconfig.WriteError)(nil); errors.As(err, &we) {
			return nil, huma.Error422UnprocessableEntity(we.Error())
		} else if err != nil {
			return nil, apiError(err)
		}
		return s.sshAccess(ctx, st)
	})

	huma.Register(api, huma.Operation{
		OperationID: "getUpdates", Method: http.MethodGet, Path: "/api/system/updates", Tags: []string{"system"},
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body UpdateState }, error) {
		if s.System.Updates == nil {
			return nil, huma.Error503ServiceUnavailable("the update check is not available")
		}
		st, err := s.System.Updates.State(ctx)
		return &struct{ Body UpdateState }{UpdateState(st)}, apiError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "setUpdates", Method: http.MethodPut, Path: "/api/system/updates", Tags: []string{"system"},
		Summary: "Set the update mode: off, tell (check daily; the default) or install (also install a newer release when Studio is idle). A mode that checks checks right away",
	}, func(ctx context.Context, in *updateModeIn) (*struct{ Body UpdateState }, error) {
		if s.System.Updates == nil {
			return nil, huma.Error503ServiceUnavailable("the update check is not available")
		}
		st, err := s.System.Updates.SetMode(ctx, in.Body.Mode)
		if errors.Is(err, updates.ErrCannotInstall) {
			return nil, huma.Error409Conflict(err.Error())
		}
		return &struct{ Body UpdateState }{UpdateState(st)}, apiError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "checkUpdates", Method: http.MethodPost, Path: "/api/system/updates/check", Tags: []string{"system"},
		Summary: "Check for updates: ask GitHub for the newest release now, whatever the update mode and however recent the last check. A failed check is the state's error; in the install mode a newer release starts installing",
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body UpdateState }, error) {
		if s.System.Updates == nil {
			return nil, huma.Error503ServiceUnavailable("the update check is not available")
		}
		st, err := s.System.Updates.CheckNow(ctx)
		if errors.Is(err, updates.ErrDevelopmentBuild) {
			return nil, huma.Error409Conflict(err.Error())
		}
		return &struct{ Body UpdateState }{UpdateState(st)}, apiError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "installUpdate", Method: http.MethodPost, Path: "/api/system/updates/install", Tags: []string{"system"},
		Summary: "Update now: check for a newer release and install it, whatever the update mode. Studio restarts into it once no chat, template build or sign-in is running, or right away with restart; with an install under way, restart ends its wait",
	}, func(ctx context.Context, in *struct {
		Body struct {
			Restart bool `json:"restart,omitempty" doc:"Restart into the release without waiting for running chats, template builds and sign-ins, which are cut off"`
		}
	}) (*struct{ Body UpdateState }, error) {
		if s.System.Updates == nil {
			return nil, huma.Error503ServiceUnavailable("the update check is not available")
		}
		st, err := s.System.Updates.InstallNow(ctx, in.Body.Restart)
		switch {
		case errors.Is(err, updates.ErrCannotInstall), errors.Is(err, updates.ErrUpToDate):
			return nil, huma.Error409Conflict(err.Error())
		case err != nil && st.Error != "":
			return nil, huma.Error502BadGateway(err.Error())
		}
		return &struct{ Body UpdateState }{UpdateState(st)}, apiError(err)
	})
	s.registerImages(api)
	s.registerPreviewSetting(api)
	s.registerChatStepsSetting(api)
	s.registerWritingSetting(api)

	huma.Register(api, huma.Operation{
		OperationID: "shutdown", Method: http.MethodPost, Path: "/api/system/shutdown", Tags: []string{"system"}, DefaultStatus: http.StatusAccepted,
		Summary: "Shut Studio down, as `studio quit` does. Sandboxes keep running.",
	}, func(context.Context, *struct{}) (*struct{}, error) {
		if s.System.Shutdown == nil {
			return nil, huma.Error503ServiceUnavailable("Studio can't shut down from here")
		}
		go s.System.Shutdown()
		return nil, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "restart", Method: http.MethodPost, Path: "/api/system/restart", Tags: []string{"system"}, DefaultStatus: http.StatusAccepted,
		Summary: "Restart Studio, as `studio restart` does. Sandboxes keep running; chats in the middle of a turn stop.",
	}, func(context.Context, *struct{}) (*struct{}, error) {
		if s.System.Restart == nil {
			return nil, huma.Error503ServiceUnavailable("Studio can't restart from here")
		}
		go s.System.Restart()
		return nil, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "getTerminalSetting", Method: http.MethodGet, Path: "/api/system/terminal", Tags: []string{"system"},
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body sandboxes.TerminalSetting }, error) {
		ts, err := s.Sandboxes.TerminalSetting(ctx)
		return &struct{ Body sandboxes.TerminalSetting }{ts}, apiError(err)
	})
	huma.Register(api, huma.Operation{
		OperationID: "setTerminalSetting", Method: http.MethodPut, Path: "/api/system/terminal", Tags: []string{"system"},
		Summary: "Choose the shell sandboxes' new terminals start",
	}, func(ctx context.Context, in *struct{ Body sandboxes.TerminalSetting }) (*struct{ Body sandboxes.TerminalSetting }, error) {
		err := s.Sandboxes.SetTerminalSetting(ctx, in.Body)
		return &struct{ Body sandboxes.TerminalSetting }{in.Body}, apiError(err)
	})
}

// settingPreviews stores whether the web and the TUI offer previews of sandbox ports. Absent
// means off, the default since v0.6, and that the user hasn't chosen yet.
const settingPreviews = "previews.v1"

// PreviewSetting is whether Studio's pages offer previews of sandbox ports.
type PreviewSetting struct {
	Enabled bool `json:"enabled" doc:"The web and the TUI offer previews of sandbox ports; the preview API works either way"`
	Notice  bool `json:"notice" doc:"Show the one-time notice that previews are off: nobody has chosen yet and sandboxes exist. Any PUT ends it"`
}

func (s *Server) previewSetting(ctx context.Context) (PreviewSetting, error) {
	raw, err := s.Store.Setting(ctx, settingPreviews)
	if errors.Is(err, store.ErrNotFound) {
		all, err := s.Store.AllSandboxes(ctx)
		if err != nil {
			return PreviewSetting{}, err
		}
		for _, sb := range all {
			if sb.Kind == "" && sb.BuildJobID == "" {
				return PreviewSetting{Notice: true}, nil
			}
		}
		return PreviewSetting{}, nil
	}
	if err != nil {
		return PreviewSetting{}, err
	}
	var out PreviewSetting
	if err := json.Unmarshal(raw, &out); err != nil {
		return PreviewSetting{}, err
	}
	out.Notice = false
	return out, nil
}

func (s *Server) registerPreviewSetting(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "getPreviewSetting", Method: http.MethodGet, Path: "/api/system/previews", Tags: []string{"system"},
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body PreviewSetting }, error) {
		st, err := s.previewSetting(ctx)
		return &struct{ Body PreviewSetting }{st}, apiError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "setPreviewSetting", Method: http.MethodPut, Path: "/api/system/previews", Tags: []string{"system"},
		Summary: "Offer previews of sandbox ports in the web and the TUI, or stop doing so",
	}, func(ctx context.Context, in *toggleIn) (*struct{ Body PreviewSetting }, error) {
		st := PreviewSetting{Enabled: in.Body.Enabled}
		raw, err := json.Marshal(st)
		if err == nil {
			err = s.Store.SetSetting(ctx, settingPreviews, raw)
		}
		return &struct{ Body PreviewSetting }{st}, apiError(err)
	})
}

// settingChatSteps stores how chats show the agent's steps. Absent means folded, the default.
const settingChatSteps = "chat-steps.v1"

// ChatStepsSetting is how the web's chats show the steps an agent takes between its messages.
type ChatStepsSetting struct {
	Every bool `json:"every" doc:"Show every step as its own card, as before 2026-11-19, rather than folding each run of steps between the agent's messages into one row"`
}

func (s *Server) registerChatStepsSetting(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "getChatStepsSetting", Method: http.MethodGet, Path: "/api/system/chat-steps", Tags: []string{"system"},
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body ChatStepsSetting }, error) {
		var st ChatStepsSetting
		raw, err := s.Store.Setting(ctx, settingChatSteps)
		if errors.Is(err, store.ErrNotFound) {
			err = nil
		} else if err == nil {
			err = json.Unmarshal(raw, &st)
		}
		return &struct{ Body ChatStepsSetting }{st}, apiError(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "setChatStepsSetting", Method: http.MethodPut, Path: "/api/system/chat-steps", Tags: []string{"system"},
		Summary: "Show every step of an agent's work in chats, or fold each run of steps into one row",
	}, func(ctx context.Context, in *struct{ Body ChatStepsSetting }) (*struct{ Body ChatStepsSetting }, error) {
		raw, err := json.Marshal(in.Body)
		if err == nil {
			err = s.Store.SetSetting(ctx, settingChatSteps, raw)
		}
		return &struct{ Body ChatStepsSetting }{in.Body}, apiError(err)
	})
}

func (s *Server) registerWritingSetting(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "getWritingSetting", Method: http.MethodGet, Path: "/api/system/writing", Tags: []string{"system"},
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body sandboxes.WritingSetting }, error) {
		ws, err := sandboxes.ReadWritingSetting(ctx, s.Store)
		return &struct{ Body sandboxes.WritingSetting }{ws}, apiError(err)
	})
	huma.Register(api, huma.Operation{
		OperationID: "setWritingSetting", Method: http.MethodPut, Path: "/api/system/writing", Tags: []string{"system"},
		Summary: "Replace em dashes in what teammates write, or leave them",
	}, func(ctx context.Context, in *struct{ Body sandboxes.WritingSetting }) (*struct{ Body sandboxes.WritingSetting }, error) {
		err := s.Sandboxes.SetWritingSetting(ctx, in.Body)
		return &struct{ Body sandboxes.WritingSetting }{in.Body}, apiError(err)
	})
}

// sshAccess adds the sandboxes' hosts to st.
func (s *Server) sshAccess(ctx context.Context, st sshconfig.Status) (*struct{ Body SSHAccess }, error) {
	out := SSHAccess{Status: st, Hosts: []SSHHost{}}
	if s.System.SSHSandboxes != nil {
		sbs, err := s.System.SSHSandboxes(ctx)
		if err != nil {
			return nil, apiError(err)
		}
		for _, h := range sshconfig.Hosts(sbs) {
			out.Hosts = append(out.Hosts, SSHHost{Alias: h.Alias, SandboxID: h.ID})
		}
	}
	return &struct{ Body SSHAccess }{out}, nil
}

// autostartError reports refusals, such as a `go run` binary, as the user's to fix.
func autostartError(err error) error {
	if err == nil {
		return nil
	}
	return huma.Error422UnprocessableEntity(err.Error())
}
