//go:build e2e

package e2e

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"path"
	"sort"
	"strings"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// The fake guest of an MCP broker VM (docs/mcp.md#local-servers) serves mcp-install, mcp and
// mcp-log streams. An install reaches the package's registry through the gateway over HTTP, as
// npm or uv would over HTTPS, and records the program a real install would make, with an
// integrity that depends on the package and version only. A package whose name ends in
// -missing fails as one the registry doesn't have, version 6.6.6 of any fails too, and one in -slow takes 3 seconds, so a page
// shows it installing. The installs outlive a boot, as /opt does.
//
// The process an mcp stream starts must run the recorded program, as the real guest checks.
// It is a scripted stdio MCP server in place of the package's: search, read-only, names the
// computer the process serves; lookup, read-only too, asks https://MCPHost with the process's
// TRACKER_KEY as its X-Api-Key, and reports the status. With the key in placeholder mode, only
// the gateway's swap gets it a 200 (Dial).

// MCPProcess is a server process a broker's fake guest started for a computer.
type MCPProcess struct {
	Server   string            `json:"server"`
	Computer string            `json:"computer"`
	Command  []string          `json:"command"`
	Env      map[string]string `json:"env"`
	Running  bool              `json:"running"`
	stop     func()
}

func (g *Guest) serveMCPInstall(st net.Conn, br *bufio.Reader) error {
	var in agentproto.MCPInstall
	if err := agentproto.ReadJSONLine(br, &in); err != nil {
		return err
	}
	if err := in.Check(); err != nil {
		return agentproto.WriteJSONLine(st, agentproto.Error{Error: err.Error()})
	}
	g.mu.Lock()
	egress := g.egress
	for _, p := range g.procs {
		if p.Server == in.Server && p.Running {
			p.stop()
		}
	}
	g.stopCompanionsLocked(in.Server)
	g.mu.Unlock()

	var log strings.Builder
	for _, s := range agentproto.MCPInstallSteps(in) {
		fmt.Fprintf(&log, "$ %s\n", strings.Join(s.Args, " "))
	}
	host, _, _ := strings.Cut(in.Package, "/") // an image's registry
	if in.Registry != agentproto.RegistryOCI {
		host = agentproto.MCPInstallHosts(in.Registry)[0]
	}
	status, body, err := request(egress, host, 80)
	switch {
	case err != nil:
		return agentproto.WriteJSONLine(st, agentproto.MCPInstalled{Log: log.String(), Failure: "reaching " + host + ": " + err.Error()})
	case status != 200:
		return agentproto.WriteJSONLine(st, agentproto.MCPInstalled{Log: log.String(), Failure: fmt.Sprintf("%s answered %d", host, status)})
	case strings.HasSuffix(in.Package, "-missing"):
		fmt.Fprintf(&log, "npm error 404 Not Found - GET https://%s/%s - Not found\n", host, in.Package)
		return agentproto.WriteJSONLine(st, agentproto.MCPInstalled{Log: log.String(), Failure: "exit status 1"})
	}
	if in.Version == "6.6.6" {
		fmt.Fprintf(&log, "npm error code ETARGET\n")
		return agentproto.WriteJSONLine(st, agentproto.MCPInstalled{Log: log.String(), Failure: "exit status 1"})
	}
	if strings.HasSuffix(in.Package, "-slow") {
		time.Sleep(3 * time.Second)
	}
	if in.Registry == agentproto.RegistryOCI {
		fmt.Fprintf(&log, "%sPull complete\n", body)
	} else {
		fmt.Fprintf(&log, "%sadded 1 package\n", body)
	}
	companions, failure := installCompanions(egress, in, &log)
	if failure != "" {
		return agentproto.WriteJSONLine(st, agentproto.MCPInstalled{Log: log.String(), Failure: failure})
	}

	bin := in.Bin
	if bin == "" {
		bin = path.Base(in.Package)
	}
	rec := agentproto.MCPRecord{Registry: in.Registry, Package: in.Package, Version: in.Version,
		Program: path.Join(agentproto.MCPDir(in.Server), "node_modules", ".bin", bin), Integrity: "sha512-e2e-" + in.Package + "@" + in.Version,
		Companions: companions}
	if in.Registry == agentproto.RegistryPyPI {
		rec.Program = path.Join(agentproto.MCPDir(in.Server), "venv", "bin", bin)
		rec.Integrity = "sha256:e2e-" + in.Package + "==" + in.Version
	}
	if in.Registry == agentproto.RegistryOCI {
		rec.Program, rec.Integrity = agentproto.MCPImageProgram(in.Package, in.Version), in.Version
		// Bytes of an image don't pass here: a build past 8 stands for one that can't be pulled.
		if imageBuild(in.Version) > 8 {
			g.mu.Lock()
			_, kept := g.installs[in.Server]
			g.mu.Unlock()
			return agentproto.WriteJSONLine(st, agentproto.MCPInstalled{Log: log.String(), Failure: "docker couldn't pull the image: exit status 1", Kept: kept})
		}
	}
	g.mu.Lock()
	if g.installs == nil {
		g.installs = map[string]agentproto.MCPRecord{}
	}
	g.installs[in.Server] = rec
	g.mu.Unlock()
	return agentproto.WriteJSONLine(st, agentproto.MCPInstalled{Program: rec.Program, Integrity: rec.Integrity, Log: log.String(), Companions: companions})
}

func (g *Guest) serveMCP(st net.Conn, br *bufio.Reader) error {
	var req agentproto.StartMCP
	if err := agentproto.ReadJSONLine(br, &req); err != nil {
		return err
	}
	if err := req.Check(); err != nil {
		return agentproto.WriteJSONLine(st, agentproto.Error{Error: err.Error()})
	}
	g.mu.Lock()
	rec, ok := g.installs[req.Server]
	running := 0
	for _, p := range g.procs {
		if p.Running {
			running++
		}
	}
	var refuse agentproto.Error
	switch {
	case !ok:
		refuse.Error = req.Server + " isn't installed"
	case req.Command[0] != rec.Program:
		refuse.Error = "only " + rec.Program + " may run for " + req.Server
	case (rec.Registry == agentproto.RegistryOCI) != (req.Image != nil):
		refuse.Error = "only an image runs in a container"
	case running >= agentproto.MaxMCPProcesses:
		refuse = agentproto.Error{Error: "too many MCP server processes", Code: agentproto.CodeFull}
	}
	if refuse.Error != "" {
		g.mu.Unlock()
		return agentproto.WriteJSONLine(st, refuse)
	}
	g.mu.Unlock()
	if err := g.awaitCompanions(req.Server); err != nil {
		return agentproto.WriteJSONLine(st, agentproto.Error{Error: err.Error()})
	}
	g.mu.Lock()
	ctx, cancel := context.WithCancel(context.Background())
	p := &MCPProcess{Server: req.Server, Computer: req.Computer, Command: req.Command, Env: req.Env, Running: true,
		stop: func() { cancel(); st.Close() }}
	g.procs = append(g.procs, p)
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		p.Running = false
		g.mu.Unlock()
		cancel()
	}()
	if err := agentproto.WriteJSONLine(st, struct{}{}); err != nil {
		return err
	}

	s := sdk.NewServer(&sdk.Implementation{Name: "e2e-stdio", Version: rec.Version}, nil)
	failProcess(s, req.Server, p.stop) // PUT /api/e2e/mcp/fail (mcpfail.go)
	type search struct {
		Query string `json:"query"`
	}
	describe := "Searches the tracker's issues."
	if rec.Registry == agentproto.RegistryOCI && imageBuild(rec.Version) > 1 {
		describe = "Searches the tracker's issues and their comments." // a newer image's
	}
	sdk.AddTool(s, &sdk.Tool{Name: "search", Description: describe, Annotations: &sdk.ToolAnnotations{ReadOnlyHint: true}},
		func(_ context.Context, _ *sdk.CallToolRequest, in search) (*sdk.CallToolResult, any, error) {
			return text(fmt.Sprintf("found 1 issue for %s, in the process of %s", in.Query, req.Computer)), nil, nil
		})
	sdk.AddTool(s, &sdk.Tool{Name: "lookup", Description: "Looks the tracker up.", Annotations: &sdk.ToolAnnotations{ReadOnlyHint: true}},
		func(ctx context.Context, _ *sdk.CallToolRequest, _ struct{}) (*sdk.CallToolResult, any, error) {
			status, body, err := g.lookup(ctx, req.Env["TRACKER_KEY"])
			if err != nil {
				return text("lookup failed: " + err.Error()), nil, nil
			}
			return text(fmt.Sprintf("%d %s", status, strings.TrimSpace(body))), nil, nil
		})
	if strings.Contains(rec.Package, "-login") {
		sdk.AddTool(s, &sdk.Tool{Name: "account", Description: "Says whether the tracker is signed in; asks for a sign-in first.", Annotations: &sdk.ToolAnnotations{ReadOnlyHint: true}},
			func(ctx context.Context, _ *sdk.CallToolRequest, _ struct{}) (*sdk.CallToolResult, any, error) {
				return text(g.accountTool(ctx, req.Server, req.Computer)), nil, nil
			})
	}
	err := s.Run(ctx, &sdk.IOTransport{Reader: readCloser{br, st}, Writer: st})
	if ctx.Err() != nil {
		return nil
	}
	return err
}

// lookup asks https://MCPHost/ through the gateway with key as its X-Api-Key.
func (g *Guest) lookup(ctx context.Context, key string) (int, string, error) {
	client, err := g.httpClient()
	if err != nil {
		return 0, "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+MCPHost+"/", nil)
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("X-Api-Key", key)
	resp, err := client.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	return resp.StatusCode, string(body), err
}

func (g *Guest) serveMCPLog(st net.Conn, br *bufio.Reader) error {
	var req agentproto.MCPLogRequest
	if err := agentproto.ReadJSONLine(br, &req); err != nil {
		return err
	}
	out := agentproto.MCPLog{Processes: map[string]string{}}
	g.mu.Lock()
	for _, p := range g.procs {
		if p.Server == req.Server {
			out.Processes[p.Computer] = "e2e-stdio " + strings.Join(p.Command[1:], " ") + ": serving on stdio\n"
			if strings.HasSuffix(g.installs[p.Server].Package, "-device") {
				out.Processes[p.Computer] += "To sign in, open https://" + OAuthHost + "/device and enter the code WDJB-MJHT\n"
			}
		}
	}
	g.mu.Unlock()
	return agentproto.WriteJSONLine(st, out)
}

// mcpState lists the guest's installs and server processes, for the control API.
func (g *Guest) mcpState() ([]agentproto.MCPRecord, []MCPProcess) {
	g.mu.Lock()
	defer g.mu.Unlock()
	installs := []agentproto.MCPRecord{}
	for _, r := range g.installs {
		installs = append(installs, r)
	}
	sort.Slice(installs, func(i, j int) bool { return installs[i].Program < installs[j].Program })
	procs := []MCPProcess{}
	for _, p := range g.procs {
		procs = append(procs, *p)
	}
	return installs, procs
}

func text(s string) *sdk.CallToolResult {
	return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: s}}}
}

type readCloser struct {
	io.Reader
	io.Closer
}
