package api

import (
	"context"
	"net/http"
	"net/url"
	goruntime "runtime"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/diagnostics"
	"github.com/lukaskoebe/sandbox-studio/internal/doctor"
	"github.com/lukaskoebe/sandbox-studio/internal/reports"
	"github.com/lukaskoebe/sandbox-studio/internal/version"
)

// DiagnosticsReport is the text of Settings → Diagnostics' report (docs/diagnostics.md).
type DiagnosticsReport struct {
	Text      string    `json:"text" doc:"The report: versions, the system, the host checks, counts, and the last lines of Studio's log, anonymized"`
	Replaced  int       `json:"replaced" doc:"How many names, hosts, paths, addresses, emails and secrets were replaced"`
	CreatedAt time.Time `json:"createdAt"`
}

// registerDiagnostics adds the diagnostics report. It is never sent anywhere: the user reads,
// copies or saves it.
func (s *Server) registerDiagnostics(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "createDiagnosticsReport", Method: http.MethodPost, Path: "/api/system/diagnostics/report", Tags: []string{"system"},
		Summary: "Create a diagnostics report",
		Description: "Runs the host checks and writes a text report of Studio's and msb's versions, the system, the checks, how many environments, " +
			"computers, chats, teammates and MCP servers there are, and the last 500 lines of Studio's log. Names, hosts, paths, addresses, emails " +
			"and secrets are replaced before it is returned, the same value by the same stand-in. Studio sends it nowhere.",
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body DiagnosticsReport }, error) {
		in, err := s.diagnosticsInput(ctx)
		if err != nil {
			return nil, apiError(err)
		}
		text, n := diagnostics.Text(in)
		return &struct{ Body DiagnosticsReport }{DiagnosticsReport{Text: text, Replaced: n, CreatedAt: in.At}}, nil
	})
}

// diagnosticsInput gathers what a report says, and the names that identify the user in every
// environment.
func (s *Server) diagnosticsInput(ctx context.Context) (diagnostics.Input, error) {
	in := diagnostics.Input{Studio: version.Version, MSB: s.System.MSBVersion, OS: goruntime.GOOS, Arch: goruntime.GOARCH, At: time.Now()}
	if s.System.Doctor != nil {
		in.Doctor = s.System.Doctor(ctx)
	} else {
		in.Doctor = doctor.Report{}
	}
	if s.System.Log != nil {
		in.Log = s.System.Log(diagnostics.LogLines)
	}
	add := func(label string, texts ...string) {
		for _, t := range texts {
			if t = strings.TrimSpace(t); t != "" {
				in.Names = append(in.Names, reports.Name{Text: t, Label: label})
			}
		}
	}
	envs, err := s.Store.Environments(ctx)
	if err != nil {
		return in, err
	}
	in.Counts.Environments = len(envs)
	for _, e := range envs {
		add("environment", e.Name)
		sbs, err := s.Store.Sandboxes(ctx, e.ID)
		if err != nil {
			return in, err
		}
		in.Counts.Computers += len(sbs)
		for _, sb := range sbs {
			add("computer", sb.Name)
		}
		chats, err := s.Store.Chats(ctx, e.ID, "")
		if err != nil {
			return in, err
		}
		in.Counts.Chats += len(chats)
		tms, err := s.Store.Teammates(ctx, e.ID)
		if err != nil {
			return in, err
		}
		in.Counts.Teammates += len(tms)
		for _, t := range tms {
			add("teammate", t.Name, t.GitName)
			add("email", t.GitEmail)
		}
		servers, err := s.Store.MCPServers(ctx, e.ID)
		if err != nil {
			return in, err
		}
		in.Counts.MCPServers += len(servers)
		for _, m := range servers {
			add("mcp", m.Title, m.Slug)
		}
		forges, err := s.Store.Forges(ctx, e.ID)
		if err != nil {
			return in, err
		}
		for _, f := range forges {
			add("forge", f.Name, f.Username)
			if u, err := url.Parse(f.BaseURL); err == nil && u.Hostname() != "" {
				add("host", u.Hostname())
			}
		}
		hosts, err := s.Store.PrivateHosts(ctx, e.ID)
		if err != nil {
			return in, err
		}
		for _, h := range hosts {
			add("host", strings.TrimPrefix(h.Host, "*."))
		}
	}
	add("path", s.System.DataDir)
	names := s.System.HostNames
	if names == nil {
		names = reports.SystemNames
	}
	in.Names = append(in.Names, names()...)
	return in, nil
}
