package api

import (
	"bytes"
	"context"
	"mime"
	"net/http"
	goruntime "runtime"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/diagnostics"
	"github.com/lukaskoebe/sandbox-studio/internal/doctor"
	"github.com/lukaskoebe/sandbox-studio/internal/reports"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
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
func (s *Server) registerDiagnostics(api huma.API, mux *http.ServeMux) {
	mux.HandleFunc("POST /api/system/diagnostics/archive", s.diagnosticsArchive)
	api.OpenAPI().AddOperation(&huma.Operation{
		OperationID: "createDiagnosticsArchive", Method: http.MethodPost, Path: "/api/system/diagnostics/archive", Tags: []string{"system"},
		Summary: "Create a diagnostics archive",
		Description: "What `studio diagnostics` saves: a gzipped tar of the report createDiagnosticsReport writes, with every VM Studio keeps and the catalog's " +
			"schema version besides, the last 2 MiB of each of Studio's and the Studio app's logs and of the crash files, and a README.txt of what it holds " +
			"and what was left out. One replacer anonymizes every file, the vault's values too. Studio sends it nowhere.",
		Responses: map[string]*huma.Response{
			"200": {Description: "The archive", Content: map[string]*huma.MediaType{
				"application/gzip": {Schema: &huma.Schema{Type: "string", Format: "binary"}},
			}},
			"default": {Description: "Error", Content: map[string]*huma.MediaType{
				"application/problem+json": {Schema: &huma.Schema{Ref: "#/components/schemas/ErrorModel"}},
			}},
		},
	})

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
	in := diagnostics.Input{Studio: version.Version, MSB: s.System.MSBVersion, OS: goruntime.GOOS, Arch: goruntime.GOARCH, At: time.Now(), Live: true}
	if s.System.Doctor != nil {
		in.Doctor = s.System.Doctor(ctx)
	} else {
		in.Doctor = doctor.Report{}
	}
	if s.System.Log != nil {
		in.Log = s.System.Log(diagnostics.LogLines)
	}
	if err := diagnostics.Gather(ctx, s.Store, &in); err != nil {
		return in, err
	}
	if current, known, err := s.Store.SchemaVersion(ctx); err == nil {
		in.Schema, in.KnownSchema = current, known
	}
	if s.Sandboxes != nil {
		vms, err := s.Sandboxes.AllVMs(ctx)
		if err != nil {
			in.Notes = append(in.Notes, "The VMs' status is unknown: "+err.Error())
		}
		status := map[string]string{}
		var sbs []store.Sandbox
		for _, vm := range vms {
			sbs = append(sbs, vm.Sandbox)
			status[vm.ID] = string(vm.Status)
		}
		in.Computers = diagnostics.Computers(sbs, func(sb store.Sandbox) string { return status[sb.ID] })
	}
	if s.Vault == nil {
		in.NoSecretValues = "Studio has no vault"
	} else if values, err := diagnostics.SecretValues(ctx, s.Store, s.Vault.Value); err != nil {
		in.NoSecretValues = err.Error()
	} else {
		in.Names, in.SecretValues = append(in.Names, values...), true
	}
	if s.System.DataDir != "" {
		in.Names = append(in.Names, reports.Name{Text: s.System.DataDir, Label: "path"})
	}
	names := s.System.HostNames
	if names == nil {
		names = reports.SystemNames
	}
	in.Names = append(in.Names, names()...)
	return in, nil
}

// diagnosticsArchive answers createDiagnosticsArchive.
func (s *Server) diagnosticsArchive(w http.ResponseWriter, r *http.Request) {
	in, err := s.diagnosticsInput(r.Context())
	if err != nil {
		s.writeProblem(w, "create diagnostics archive", apiError(err))
		return
	}
	var files []diagnostics.File
	if s.System.ArchiveFiles != nil {
		files = s.System.ArchiveFiles()
	}
	var buf bytes.Buffer
	if _, err := diagnostics.Archive(r.Context(), &buf, in, files); err != nil {
		s.writeProblem(w, "create diagnostics archive", err)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "application/gzip")
	h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": diagnostics.ArchiveName(in.At)}))
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(buf.Bytes())
}
