//go:build linux

package guest

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// An MCP broker VM installs one MCP server's package below agentproto.MCPPrefix and runs a
// process of it for each computer that uses the server (docs/mcp.md#local-servers). Studio
// sends the exact command, and the guest starts only the program its own install recorded.

// mcpLogDir holds the stderr log of each server process, by server and computer.
const mcpLogDir = "/run/studio-agent/mcp"

// mcpInstaller installs packages below prefix. run runs one step of an install as the agent
// user in dir, and own hands dir to the agent user (agent) or back to root; tests replace both.
type mcpInstaller struct {
	mu     sync.Mutex // one install at a time
	prefix string
	run    func(ctx context.Context, step agentproto.MCPStep, env []string, dir string, out io.Writer) error
	own    func(dir string, agent bool) error
	free   func() (int64, error) // what Docker's disk has free (mcp_image.go)
}

// mcpInstaller returns the agent's installer, below agentproto.MCPPrefix.
func (a *Agent) mcpInstaller() *mcpInstaller {
	a.mcpOnce.Do(func() {
		a.mcpInst = &mcpInstaller{prefix: agentproto.MCPPrefix, run: a.runMCPStep, own: a.ownMCPDir,
			free: func() (int64, error) { return diskFree(dockerDisk) }}
	})
	return a.mcpInst
}

// installMCP answers KindMCPInstall.
func (a *Agent) installMCP(st net.Conn, br *bufio.Reader) error {
	var req agentproto.MCPInstall
	if err := readBody(br, 64<<10, &req); err != nil {
		return replyError(st, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), agentproto.MCPInstallTimeout*time.Second)
	defer cancel()
	// The install replaces the server's directory, so its companions stop first; the host starts
	// them again once it is done.
	if agentproto.ValidMCPServer(req.Server) {
		a.companions().set(req.Server, nil)
	}
	return agentproto.WriteJSONLine(st, a.mcpInstaller().install(ctx, req))
}

// install installs in into its own directory, which it empties first. It never fails without a
// reply: what went wrong is the reply's Failure, with the steps' output in Log.
func (m *mcpInstaller) install(ctx context.Context, in agentproto.MCPInstall) agentproto.MCPInstalled {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out mcpLog
	fail := func(err error) agentproto.MCPInstalled {
		return agentproto.MCPInstalled{Log: out.String(), Failure: err.Error()}
	}
	if err := in.Check(); err != nil {
		return fail(err)
	}
	if in.Registry == agentproto.RegistryOCI {
		return m.installImage(ctx, in, &out)
	}
	dir := filepath.Join(m.prefix, in.Server)
	if err := os.RemoveAll(dir); err != nil {
		return fail(err)
	}
	if err := os.MkdirAll(m.prefix, 0o755); err != nil {
		return fail(err)
	}
	if err := os.Mkdir(dir, 0o755); err != nil {
		return fail(err)
	}
	// The steps run as the agent user, so a package's install scripts get no root.
	if err := m.own(dir, true); err != nil {
		return fail(err)
	}
	env := agentproto.MCPInstallEnv(in)
	for _, step := range agentproto.MCPInstallSteps(in) {
		fmt.Fprintf(&out, "$ %s\n", strings.Join(step.Args, " "))
		if err := m.run(ctx, step, env, dir, &out); err != nil {
			if ctx.Err() != nil {
				err = fmt.Errorf("the install took longer than %d minutes", agentproto.MCPInstallTimeout/60)
			}
			return fail(fmt.Errorf("%s failed: %w", step.Args[0], err))
		}
	}
	program, integrity, err := installed(dir, in)
	if err != nil {
		return fail(err)
	}
	if err := os.RemoveAll(filepath.Join(dir, ".cache")); err != nil {
		return fail(err)
	}
	if err := m.own(dir, false); err != nil {
		return fail(err)
	}
	// The companions are made once root owns the directory again (companion_install.go).
	companions, err := installCompanions(dir, in, &out)
	if err != nil {
		return fail(err)
	}
	rec, err := json.Marshal(agentproto.MCPRecord{Registry: in.Registry, Package: in.Package, Version: in.Version, Program: program, Integrity: integrity,
		Companions: companions})
	if err != nil {
		return fail(err)
	}
	if _, err := writeIfChanged(filepath.Join(dir, agentproto.MCPInstallFile), rec); err != nil {
		return fail(err)
	}
	fmt.Fprintf(&out, "Installed %s@%s: %s\n", in.Package, in.Version, program)
	return agentproto.MCPInstalled{Program: program, Integrity: integrity, Log: out.String(), Companions: companions}
}

// installed finds what an install of in made in dir: the program to run and its pin.
func installed(dir string, in agentproto.MCPInstall) (program, integrity string, err error) {
	if in.Registry == agentproto.RegistryNPM {
		return npmInstalled(dir, in)
	}
	return pypiInstalled(dir, in)
}

// npmInstalled reads the package's bin from its package.json, and its integrity from the
// lockfile npm wrote.
func npmInstalled(dir string, in agentproto.MCPInstall) (string, string, error) {
	var lock struct {
		Packages map[string]struct {
			Version   string `json:"version"`
			Integrity string `json:"integrity"`
		} `json:"packages"`
	}
	if err := readJSONFile(filepath.Join(dir, "package-lock.json"), &lock); err != nil {
		return "", "", fmt.Errorf("npm's lockfile: %w", err)
	}
	entry := lock.Packages["node_modules/"+in.Package]
	if entry.Version != in.Version || entry.Integrity == "" {
		return "", "", fmt.Errorf("npm's lockfile has no integrity for %s@%s", in.Package, in.Version)
	}
	var pkg struct {
		Bin json.RawMessage `json:"bin"`
	}
	if err := readJSONFile(filepath.Join(dir, "node_modules", filepath.FromSlash(in.Package), "package.json"), &pkg); err != nil {
		return "", "", fmt.Errorf("the package's package.json: %w", err)
	}
	name, err := npmBin(in, pkg.Bin)
	if err != nil {
		return "", "", err
	}
	program := filepath.Join(dir, "node_modules", ".bin", name)
	if err := checkProgram(dir, program); err != nil {
		return "", "", err
	}
	return program, entry.Integrity, nil
}

// npmBin picks the program of a package from its bin field the way npx does: the only one, or
// the one named like the package without its scope. in.Bin, if set, must be one of them.
func npmBin(in agentproto.MCPInstall, raw json.RawMessage) (string, error) {
	unscoped := in.Package[strings.LastIndexByte(in.Package, '/')+1:]
	var one string
	if json.Unmarshal(raw, &one) == nil && one != "" {
		if in.Bin != "" && in.Bin != unscoped {
			return "", fmt.Errorf("%s has one program, %s, not %s", in.Package, unscoped, in.Bin)
		}
		return unscoped, nil
	}
	var bins map[string]string
	if err := json.Unmarshal(raw, &bins); err != nil || len(bins) == 0 {
		return "", fmt.Errorf("%s has no program to run: its package.json lists no bin", in.Package)
	}
	names := make([]string, 0, len(bins))
	for name := range bins {
		names = append(names, name)
	}
	slices.Sort(names)
	switch {
	case in.Bin != "" && slices.Contains(names, in.Bin):
		return in.Bin, nil
	case in.Bin != "":
		return "", fmt.Errorf("%s has no program %s: it has %s", in.Package, in.Bin, strings.Join(names, ", "))
	case len(names) == 1:
		return names[0], nil
	case slices.Contains(names, unscoped):
		return unscoped, nil
	}
	return "", fmt.Errorf("%s has several programs, %s: name the one to run", in.Package, strings.Join(names, ", "))
}

// pypiInstalled finds the package's console script in the venv, and its hashes in the
// requirements uv compiled.
func pypiInstalled(dir string, in agentproto.MCPInstall) (string, string, error) {
	reqs, err := os.ReadFile(filepath.Join(dir, "requirements.txt"))
	if err != nil {
		return "", "", fmt.Errorf("uv's requirements: %w", err)
	}
	hashes := requirementHashes(string(reqs), in.Package)
	if len(hashes) == 0 {
		return "", "", fmt.Errorf("uv's requirements have no hashes for %s", in.Package)
	}
	bin := filepath.Join(dir, "venv", "bin")
	candidates := []string{in.Bin}
	if in.Bin == "" {
		candidates = []string{in.Package, strings.ToLower(in.Package), pypiName(in.Package)}
	}
	for _, name := range candidates {
		program := filepath.Join(bin, name)
		if checkProgram(dir, program) == nil {
			return program, strings.Join(hashes, " "), nil
		}
	}
	scripts := consoleScripts(bin)
	if len(scripts) == 0 {
		return "", "", fmt.Errorf("%s installs no program to run", in.Package)
	}
	return "", "", fmt.Errorf("%s has no program %s: it has %s", in.Package, candidates[0], strings.Join(scripts, ", "))
}

var pypiSeparators = regexp.MustCompile(`[-_.]+`)

// pypiName normalizes a PyPI name as PEP 503 does.
func pypiName(name string) string { return pypiSeparators.ReplaceAllString(strings.ToLower(name), "-") }

// requirementHashes returns the sorted sha256 hashes uv pip compile listed for pkg.
func requirementHashes(reqs, pkg string) []string {
	want := pypiName(pkg)
	var out []string
	in := false
	for _, line := range strings.Split(reqs, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if line[0] != ' ' && line[0] != '\t' {
			name, _, _ := strings.Cut(trimmed, "==")
			name, _, _ = strings.Cut(name, "[")
			in = pypiName(strings.TrimSpace(name)) == want
		}
		if !in {
			continue
		}
		for _, f := range strings.Fields(trimmed) {
			if h, ok := strings.CutPrefix(f, "--hash="); ok && strings.HasPrefix(h, "sha256:") {
				out = append(out, h)
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// consoleScripts lists the programs in a venv's bin other than Python's and the venv's own.
func consoleScripts(bin string) []string {
	entries, err := os.ReadDir(bin)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		n := e.Name()
		if strings.HasPrefix(n, "python") || strings.HasPrefix(n, "activate") || strings.HasPrefix(n, "pip") || n == "deactivate" || n == "pydoc.bat" {
			continue
		}
		out = append(out, n)
	}
	return out
}

// checkProgram reports whether program is something a StartMCP may run: a clean absolute path
// that resolves below dir to a regular, executable file.
func checkProgram(dir, program string) error {
	if !filepath.IsAbs(program) || filepath.Clean(program) != program {
		return errors.New("the program is not a clean absolute path")
	}
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	real, err := filepath.EvalSymlinks(program)
	if err != nil {
		return fmt.Errorf("the program %s: %w", filepath.Base(program), err)
	}
	if !strings.HasPrefix(real, root+string(filepath.Separator)) {
		return fmt.Errorf("the program %s leads out of the server's directory", filepath.Base(program))
	}
	fi, err := os.Stat(real)
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() || fi.Mode().Perm()&0o111 == 0 {
		return fmt.Errorf("the program %s is not an executable file", filepath.Base(program))
	}
	return nil
}

// checkStartMCP validates a start request against the server's install below prefix: the
// program must be the one the install recorded, and still resolve below the server's directory.
// An image server's is the recorded image, which runs in a container (serveMCPImage).
func checkStartMCP(prefix string, req agentproto.StartMCP) (agentproto.MCPRecord, error) {
	var rec agentproto.MCPRecord
	if err := req.Check(); err != nil {
		return rec, err
	}
	dir := filepath.Join(prefix, req.Server)
	if err := readJSONFile(filepath.Join(dir, agentproto.MCPInstallFile), &rec); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return rec, fmt.Errorf("MCP server %s isn't installed in this VM", req.Server)
		}
		return rec, fmt.Errorf("the install record of %s: %w", req.Server, err)
	}
	if rec.Program == "" || req.Command[0] != rec.Program {
		return rec, fmt.Errorf("%s isn't the program the install of %s recorded", req.Command[0], req.Server)
	}
	if image := rec.Registry == agentproto.RegistryOCI; image || req.Image != nil {
		if !image || req.Image == nil {
			return rec, fmt.Errorf("the install of %s and its start disagree on whether it runs in a container", req.Server)
		}
		return rec, nil
	}
	return rec, checkProgram(dir, rec.Program)
}

// serveMCP answers KindMCP: it starts the server's program for one computer and carries its
// stdio on st until either side closes.
func (a *Agent) serveMCP(st net.Conn, br *bufio.Reader) error {
	var req agentproto.StartMCP
	if err := readBody(br, 1<<20, &req); err != nil {
		return replyError(st, err)
	}
	rec, err := checkStartMCP(agentproto.MCPPrefix, req)
	if err != nil {
		return replyError(st, err)
	}
	if req.Image != nil {
		return a.serveMCPImage(st, br, req, rec)
	}
	// The process may be a client of a companion, which must answer first (companion.go).
	if err := a.companions().awaitReady(req.Server); err != nil {
		return replyError(st, err)
	}
	// Each computer's process has a directory of its own in the home, which the agent user
	// makes, so that no path of a process's choosing is created by root.
	work := filepath.Join(a.user.home, "mcp", req.Server, req.Computer)
	if out, err := a.run("mkdir", "-p", work); err != nil {
		return replyError(st, fmt.Errorf("the process's directory: %v: %s", err, tail(string(out), 512)))
	}
	if err := os.MkdirAll(filepath.Join(mcpLogDir, req.Server), 0o700); err != nil {
		return replyError(st, err)
	}
	cmd := a.command(req.Command[0], req.Command[1:]...)
	cmd.Dir = work
	cmd.Env = append(cmd.Env, mcpEnv(req.Env)...)
	if self, err := os.Executable(); err == nil && linkOpenCommands(agentproto.MCPOpenBin, self) == nil {
		cmd.Env = openEnv(cmd.Env, agentproto.MCPOpenBin)
	}
	return runACP(&a.mcp, st, br, cmd, req.Server+"/"+req.Computer, filepath.Join(mcpLogDir, req.Server, req.Computer+".log"))
}

// mcpEnv is env as NAME=value pairs, in name order.
func mcpEnv(env map[string]string) []string {
	out := make([]string, 0, len(env))
	for name, value := range env {
		out = append(out, name+"="+value)
	}
	slices.Sort(out)
	return out
}

// mcpLogs answers KindMCPLog: the tail of each process log of the server.
func (a *Agent) mcpLogs(st net.Conn, br *bufio.Reader) error {
	var req agentproto.MCPLogRequest
	if err := readBody(br, 4<<10, &req); err != nil {
		return replyError(st, err)
	}
	if err := (agentproto.StartMCP{Server: req.Server, Computer: agentproto.MCPStudio, Command: []string{"x"}}).Check(); err != nil {
		return replyError(st, err)
	}
	return agentproto.WriteJSONLine(st, agentproto.MCPLog{Processes: readMCPLogs(filepath.Join(mcpLogDir, req.Server))})
}

// readMCPLogs reads the tail of each log in dir, by computer.
func readMCPLogs(dir string) map[string]string {
	out := map[string]string{}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return out
	}
	for _, e := range entries {
		computer, ok := strings.CutSuffix(e.Name(), ".log")
		if !ok || !e.Type().IsRegular() {
			continue
		}
		b, err := readTail(filepath.Join(dir, e.Name()), agentproto.MaxMCPLogTail)
		if err == nil {
			out[computer] = string(b)
		}
	}
	return out
}

func readTail(path string, n int64) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if fi.Size() > n {
		if _, err := f.Seek(fi.Size()-n, io.SeekStart); err != nil {
			return nil, err
		}
	}
	return io.ReadAll(io.LimitReader(f, n))
}

// runMCPStep runs one install step as the agent user, its process group killed when ctx ends.
func (a *Agent) runMCPStep(ctx context.Context, step agentproto.MCPStep, env []string, dir string, out io.Writer) error {
	cmd := a.command(step.Args[0], step.Args[1:]...)
	cmd.Dir = dir
	cmd.Env = append(cmd.Env, append(env, "NO_COLOR=1")...)
	cmd.Stdin = strings.NewReader(step.Stdin)
	cmd.Stdout, cmd.Stderr = out, out
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		case <-done:
		}
	}()
	err := cmd.Wait()
	close(done)
	return err
}

// ownMCPDir hands dir to the agent user for an install, or everything in it back to root
// afterwards, links included and never followed.
func (a *Agent) ownMCPDir(dir string, agent bool) error {
	if agent {
		return os.Lchown(dir, int(a.user.uid), int(a.user.gid))
	}
	return filepath.WalkDir(dir, func(path string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Lchown(path, 0, 0)
	})
}

// mcpLog keeps the tail of an install's output, agentproto.MaxMCPInstallLog bytes.
type mcpLog struct {
	mu sync.Mutex
	b  []byte
}

func (l *mcpLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.b = append(l.b, p...)
	if over := len(l.b) - agentproto.MaxMCPInstallLog; over > 0 {
		l.b = append(l.b[:0], l.b[over:]...)
	}
	return len(p), nil
}

func (l *mcpLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return string(l.b)
}

func readJSONFile(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}
