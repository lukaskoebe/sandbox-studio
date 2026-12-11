//go:build e2e

package e2e

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net"
	"net/url"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/runtime"
)

// The companion programs of a broker VM's fake guest (docs/mcp.md#companion-programs).
//
// An install downloads each download companion through the gateway from its address's host,
// and its checksum file from that one's host, over HTTP as curl would over HTTPS. What the host
// answers is the download: its SHA-256 must be the one given or pinned, and a checksum file
// lists it unless the file's address holds -wrong. A program of the package is its bin, or
// fails as one the package lacks when its name ends in -missing.
//
// A companion runs a scripted program on a fake terminal in place of the real one. It prints
// a banner; with a ready port it waits a second before it answers. It echoes what is typed and
// answers each line with "linked: <line>". The line qr prints a QR code, and quit exits it
// with code 3, and the guest starts it again a second later, as the real guest does after its
// backoff.

// CompanionProc is a companion a broker's fake guest runs.
type CompanionProc struct {
	Server    string            `json:"server"`
	Name      string            `json:"name"`
	Command   []string          `json:"command"`
	Env       map[string]string `json:"env"`
	ReadyPort int               `json:"readyPort,omitempty"`
	State     string            `json:"state"`
	Code      int               `json:"code,omitempty"`
	Restarts  int               `json:"restarts"`
	// Lines are the lines typed into it.
	Lines []string `json:"lines"`

	readyWait int // seconds
	started   time.Time
	next      time.Time
	run       int    // counts its starts, so a timer of an earlier run does nothing
	line      []byte // what is typed of the current line
	out       []byte // the tail of its output
	views     map[*companionView]struct{}
	stopped   bool
}

// companionView is a terminal attached to a companion.
type companionView struct {
	out  chan []byte
	once sync.Once
}

func (v *companionView) close() { v.once.Do(func() { close(v.out) }) }

const companionRestart = time.Second

// installCompanions makes in's companions as the real install would, and returns them or why
// it failed.
func installCompanions(egress runtime.Egress, in agentproto.MCPInstall, log *strings.Builder) ([]agentproto.MCPCompanionInstalled, string) {
	dir := agentproto.MCPDir(in.Server)
	var out []agentproto.MCPCompanionInstalled
	for _, c := range in.Companions {
		if c.Program != "" {
			if strings.HasSuffix(c.Program, "-missing") {
				return nil, fmt.Sprintf("companion %s: %s has no program %s", c.Name, in.Package, c.Program)
			}
			bin := path.Join(dir, "node_modules", ".bin", c.Program)
			if in.Registry == agentproto.RegistryPyPI {
				bin = path.Join(dir, "venv", "bin", c.Program)
			}
			fmt.Fprintf(log, "Companion %s: %s of %s\n", c.Name, c.Program, in.Package)
			out = append(out, agentproto.MCPCompanionInstalled{Name: c.Name, Program: bin})
			continue
		}
		get := func(raw string) (string, string) {
			u, err := url.Parse(raw)
			if err != nil {
				return "", err.Error()
			}
			status, body, err := request(egress, u.Hostname(), 80)
			switch {
			case err != nil:
				return "", "reaching " + u.Hostname() + ": " + err.Error()
			case status != 200:
				return "", fmt.Sprintf("%s answered %d", u.Hostname(), status)
			}
			return body, ""
		}
		fmt.Fprintf(log, "$ curl --fail --location --output %s %s\n", path.Join(dir, agentproto.CompanionDownloads, c.Name, agentproto.CompanionFile(c.URL)), c.URL)
		body, failure := get(c.URL)
		if failure != "" {
			return nil, fmt.Sprintf("companion %s: the download: %s", c.Name, failure)
		}
		h := sha256.Sum256([]byte(body))
		sum := hex.EncodeToString(h[:])
		want, what := c.SHA256, "the SHA-256 given"
		if c.Pinned {
			what = "the SHA-256 pinned at the first install"
		}
		if want == "" && c.ChecksumURL != "" {
			if _, failure := get(c.ChecksumURL); failure != "" {
				return nil, fmt.Sprintf("companion %s: the checksum file: %s", c.Name, failure)
			}
			want, what = sum, "the SHA-256 its checksum file lists"
			if strings.Contains(c.ChecksumURL, "-wrong") {
				want = strings.Repeat("0", 64)
			}
		}
		if want != "" && sum != want {
			fmt.Fprintf(log, "Companion %s: the download's SHA-256 is %s\nExpected %s: %s\n", c.Name, sum, what, want)
			if c.Pinned {
				return nil, fmt.Sprintf("companion %s: the download differs from the one pinned at the first install, so Studio doesn't run it. "+
					"Change the companion's download in Studio to trust a new one", c.Name)
			}
			return nil, fmt.Sprintf("companion %s: the download's SHA-256 isn't %s", c.Name, what)
		}
		if want == "" {
			fmt.Fprintf(log, "Companion %s: SHA-256 %s, which Studio pins\n", c.Name, sum)
		} else {
			fmt.Fprintf(log, "Companion %s: SHA-256 %s, as expected\n", c.Name, sum)
		}
		program := path.Join(dir, agentproto.CompanionsDir, c.Name, agentproto.CompanionFile(c.URL))
		if agentproto.CompanionArchive(c.URL) != "" {
			inner, err := agentproto.CleanArchivePath(c.Path)
			if err != nil {
				return nil, fmt.Sprintf("companion %s: %v", c.Name, err)
			}
			program = path.Join(dir, agentproto.CompanionsDir, c.Name, inner)
		}
		out = append(out, agentproto.MCPCompanionInstalled{Name: c.Name, Program: program, SHA256: sum})
	}
	return out, ""
}

// stopCompanionsLocked stops the companions of server, or with "" all of them, as the VM's
// shutdown or a new install does.
func (g *Guest) stopCompanionsLocked(server string) {
	for _, c := range g.companions {
		if server == "" || c.Server == server {
			g.endCompanionLocked(c)
		}
	}
	g.companions = slices.DeleteFunc(g.companions, func(c *CompanionProc) bool { return c.stopped })
	g.companionsChangedLocked()
}

// endCompanionLocked stops c for good: its terminals say so and end.
func (g *Guest) endCompanionLocked(c *CompanionProc) {
	c.stopped = true
	c.run++
	for v := range c.views {
		g.sendLocked(v, []byte("\r\n\x1b[2m["+c.Name+" no longer runs: its broker VM stops, or its setup changed.]\x1b[0m\r\n"))
		v.close()
	}
	c.views = nil
}

func (g *Guest) sendLocked(v *companionView, p []byte) {
	select {
	case v.out <- slices.Clone(p):
	default:
		v.close() // it lags: the host attaches again
	}
}

// emitLocked is output of c's program: its terminals get it, and its tail keeps it.
func (g *Guest) emitLocked(c *CompanionProc, s string) {
	c.out = append(c.out, s...)
	if len(c.out) > agentproto.MaxCompanionLog {
		c.out = c.out[len(c.out)-agentproto.MaxCompanionLog:]
	}
	for v := range c.views {
		g.sendLocked(v, []byte(s))
	}
}

// startCompanionLocked runs c's scripted program.
func (g *Guest) startCompanionLocked(c *CompanionProc) {
	c.run++
	run := c.run
	c.started, c.next, c.Code, c.line = time.Now(), time.Time{}, 0, nil
	g.emitLocked(c, fmt.Sprintf("%s 1.0 (%s)\r\n", path.Base(c.Command[0]), strings.Join(c.Command[1:], " ")))
	if c.ReadyPort == 0 {
		c.State = agentproto.CompanionRunning
		g.emitLocked(c, "Ready. Type a line to link it; quit exits.\r\n")
		g.companionsChangedLocked()
		return
	}
	c.State = agentproto.CompanionWaiting
	g.companionsChangedLocked()
	time.AfterFunc(time.Second, func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		if c.run != run || c.stopped {
			return
		}
		c.State = agentproto.CompanionRunning
		g.emitLocked(c, fmt.Sprintf("Listening on 127.0.0.1:%d. Type a line to link it; quit exits.\r\n", c.ReadyPort))
		g.companionsChangedLocked()
	})
}

// exitCompanionLocked is c's program exiting with code: the guest starts it again after a
// pause, or at once for a restart.
func (g *Guest) exitCompanionLocked(c *CompanionProc, code int, delay time.Duration) {
	c.run++
	run := c.run
	c.State, c.Code = agentproto.CompanionExited, code
	why := fmt.Sprintf("exited with code %d", code)
	if code < 0 {
		why = "was stopped by a signal"
	}
	next := "Studio starts it again now"
	if delay > 0 {
		next = fmt.Sprintf("Studio starts it again in %s", delay.Round(time.Second))
		c.next = time.Now().Add(delay)
	}
	g.emitLocked(c, fmt.Sprintf("\r\n\x1b[2m[%s %s. %s.]\x1b[0m\r\n", c.Name, why, next))
	g.companionsChangedLocked()
	again := func() {
		if c.run != run || c.stopped {
			return
		}
		c.Restarts++
		g.startCompanionLocked(c)
	}
	if delay == 0 {
		again()
		return
	}
	time.AfterFunc(delay, func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		again()
	})
}

// fakeQR is what a bridge prints to be paired: a QR code in half blocks, as a messenger's
// pairing code is, 64 columns by 33 rows, framed in full blocks so that a test sees whether
// all of it shows.
func fakeQR() string {
	const cols, rows = 64, 33
	blocks := []string{"█", "▀", "▄", " "}
	var b strings.Builder
	for r := range rows {
		for col := range cols {
			if r == 0 || r == rows-1 || col == 0 || col == cols-1 {
				b.WriteString("█")
			} else {
				b.WriteString(blocks[(r*7+col*13+r*col)%4])
			}
		}
		b.WriteString("\r\n")
	}
	return b.String()
}

// typeCompanionLocked passes keys to c's program.
func (g *Guest) typeCompanionLocked(c *CompanionProc, p []byte) {
	if c.State != agentproto.CompanionRunning && c.State != agentproto.CompanionWaiting {
		return // no program reads them
	}
	for _, b := range p {
		switch {
		case b == '\r' || b == '\n':
			line := string(c.line)
			c.line = nil
			c.Lines = append(c.Lines, line)
			g.emitLocked(c, "\r\n")
			if line == "quit" {
				g.exitCompanionLocked(c, 3, companionRestart)
				return
			}
			if line == "qr" {
				g.emitLocked(c, fakeQR())
				continue
			}
			g.emitLocked(c, "linked: "+line+"\r\n")
		case b == 0x7f || b == 0x08:
			if len(c.line) > 0 {
				c.line = c.line[:len(c.line)-1]
				g.emitLocked(c, "\b \b")
			}
		case b >= 0x20:
			c.line = append(c.line, b)
			g.emitLocked(c, string([]byte{b}))
		}
	}
}

func (g *Guest) companionLocked(server, name string) (*CompanionProc, error) {
	for _, c := range g.companions {
		if c.Server == server && c.Name == name {
			return c, nil
		}
	}
	return nil, fmt.Errorf("companion %s doesn't run in this VM", name)
}

// companionsChangedLocked wakes the watches.
func (g *Guest) companionsChangedLocked() {
	for _, w := range g.companionWatches {
		select {
		case w <- struct{}{}:
		default:
		}
	}
}

func (g *Guest) companionStatesLocked() agentproto.MCPCompanionStates {
	out := agentproto.MCPCompanionStates{Companions: []agentproto.MCPCompanionState{}, Clock: time.Now().Unix()}
	for _, c := range g.companions {
		s := agentproto.MCPCompanionState{Name: c.Name, State: c.State, Code: c.Code, Restarts: c.Restarts, Started: c.started.Unix()}
		if !c.next.IsZero() {
			s.Next = c.next.Unix()
		}
		out.Companions = append(out.Companions, s)
	}
	return out
}

// serveCompanions answers KindMCPCompanions.
func (g *Guest) serveCompanions(st net.Conn, br *bufio.Reader) error {
	var req agentproto.MCPCompanions
	if err := agentproto.ReadJSONLineLimit(br, &req, 1<<20); err != nil {
		return err
	}
	if err := req.Check(); err != nil {
		return agentproto.WriteJSONLine(st, agentproto.Error{Error: err.Error()})
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	rec, ok := g.installs[req.Server]
	for _, spec := range req.Companions {
		i := slices.IndexFunc(rec.Companions, func(c agentproto.MCPCompanionInstalled) bool { return c.Name == spec.Name })
		switch {
		case !ok:
			return agentproto.WriteJSONLine(st, agentproto.Error{Error: "MCP server " + req.Server + " isn't installed in this VM"})
		case i < 0:
			return agentproto.WriteJSONLine(st, agentproto.Error{Error: fmt.Sprintf("the install of %s made no companion %s: reinstall the server", req.Server, spec.Name)})
		case spec.Command[0] != rec.Companions[i].Program:
			return agentproto.WriteJSONLine(st, agentproto.Error{Error: fmt.Sprintf("%s isn't the program the install recorded for companion %s", spec.Command[0], spec.Name)})
		}
	}
	// A broker VM runs one server: companions of another stop, as do those not named or changed.
	keep := map[string]agentproto.StartCompanion{}
	for _, spec := range req.Companions {
		keep[spec.Name] = spec
	}
	for _, c := range g.companions {
		spec, ok := keep[c.Name]
		if c.Server != req.Server || !ok || !slices.Equal(spec.Command, c.Command) || !maps.Equal(spec.Env, c.Env) || spec.ReadyPort != c.ReadyPort {
			g.endCompanionLocked(c)
		}
	}
	g.companions = slices.DeleteFunc(g.companions, func(c *CompanionProc) bool { return c.stopped })
	for _, spec := range req.Companions {
		if _, err := g.companionLocked(req.Server, spec.Name); err == nil {
			continue
		}
		c := &CompanionProc{Server: req.Server, Name: spec.Name, Command: spec.Command, Env: spec.Env, ReadyPort: spec.ReadyPort, Lines: []string{},
			readyWait: spec.ReadyWait(), views: map[*companionView]struct{}{}}
		if c.Env == nil {
			c.Env = map[string]string{}
		}
		g.companions = append(g.companions, c)
		g.startCompanionLocked(c)
	}
	g.companionsChangedLocked()
	return agentproto.WriteJSONLine(st, g.companionStatesLocked())
}

// serveCompanionWatch answers KindMCPCompanionWatch.
func (g *Guest) serveCompanionWatch(st net.Conn, br *bufio.Reader) error {
	var req agentproto.MCPCompanionRef
	if err := agentproto.ReadJSONLineLimit(br, &req, 4<<10); err != nil {
		return err
	}
	if err := req.Check(false); err != nil {
		return agentproto.WriteJSONLine(st, agentproto.Error{Error: err.Error()})
	}
	wake := make(chan struct{}, 1)
	closed := make(chan struct{})
	go func() {
		_, _ = br.ReadByte()
		close(closed)
	}()
	g.mu.Lock()
	g.companionWatches = append(g.companionWatches, wake)
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		g.companionWatches = slices.DeleteFunc(g.companionWatches, func(w chan struct{}) bool { return w == wake })
		g.mu.Unlock()
	}()
	wake <- struct{}{}
	var last string
	for {
		select {
		case <-closed:
			return nil
		case <-wake:
		}
		g.mu.Lock()
		states := g.companionStatesLocked()
		g.mu.Unlock()
		clock := states.Clock
		states.Clock = 0
		line, _ := json.Marshal(states)
		if string(line) == last {
			continue
		}
		last = string(line)
		states.Clock = clock
		if err := agentproto.WriteJSONLine(st, states); err != nil {
			return err
		}
	}
}

// serveCompanionRestart answers KindMCPCompanionRestart.
func (g *Guest) serveCompanionRestart(st net.Conn, br *bufio.Reader) error {
	var req agentproto.MCPCompanionRef
	if err := agentproto.ReadJSONLineLimit(br, &req, 4<<10); err != nil {
		return err
	}
	if err := req.Check(true); err != nil {
		return agentproto.WriteJSONLine(st, agentproto.Error{Error: err.Error()})
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	c, err := g.companionLocked(req.Server, req.Name)
	if err != nil {
		return agentproto.WriteJSONLine(st, agentproto.Error{Error: err.Error()})
	}
	g.exitCompanionLocked(c, -1, 0)
	return agentproto.WriteJSONLine(st, struct{}{})
}

// serveCompanionLog answers KindMCPCompanionLog: the output as plain text.
func (g *Guest) serveCompanionLog(st net.Conn, br *bufio.Reader) error {
	var req agentproto.MCPCompanionRef
	if err := agentproto.ReadJSONLineLimit(br, &req, 4<<10); err != nil {
		return err
	}
	if err := req.Check(true); err != nil {
		return agentproto.WriteJSONLine(st, agentproto.Error{Error: err.Error()})
	}
	g.mu.Lock()
	c, err := g.companionLocked(req.Server, req.Name)
	var out string
	if err == nil {
		out = strings.NewReplacer("\r", "", "\x1b[2m", "", "\x1b[0m", "", "\b \b", "").Replace(string(c.out))
	}
	g.mu.Unlock()
	if err != nil {
		return agentproto.WriteJSONLine(st, agentproto.Error{Error: err.Error()})
	}
	return agentproto.WriteJSONLine(st, agentproto.MCPCompanionLog{Output: out})
}

// serveCompanionTerm answers KindMCPCompanionTerm: the output so far, then the program's
// output as it comes, and the host's keys to it.
func (g *Guest) serveCompanionTerm(st net.Conn, br *bufio.Reader) error {
	var req agentproto.MCPCompanionRef
	if err := agentproto.ReadJSONLineLimit(br, &req, 4<<10); err != nil {
		return err
	}
	fail := func(err error) error {
		agentproto.WriteFrame(st, agentproto.FrameData, []byte("\x1b[2m["+err.Error()+"]\x1b[0m\r\n"))
		return agentproto.WriteFrame(st, agentproto.FrameExit, []byte("0"))
	}
	if err := req.Check(true); err != nil {
		return fail(err)
	}
	v := &companionView{out: make(chan []byte, 256)}
	g.mu.Lock()
	c, err := g.companionLocked(req.Server, req.Name)
	if err != nil {
		g.mu.Unlock()
		return fail(err)
	}
	screen := slices.Clone(c.out)
	c.views[v] = struct{}{}
	g.mu.Unlock()
	detach := func() {
		g.mu.Lock()
		delete(c.views, v)
		g.mu.Unlock()
		v.close()
	}
	defer detach()
	go func() {
		for {
			typ, p, err := agentproto.ReadFrame(br)
			if err != nil {
				detach()
				return
			}
			if typ == agentproto.FrameData {
				g.mu.Lock()
				g.typeCompanionLocked(c, p)
				g.mu.Unlock()
			}
		}
	}()
	if err := agentproto.WriteFrame(st, agentproto.FrameData, screen); err != nil {
		return err
	}
	for p := range v.out {
		if err := agentproto.WriteFrame(st, agentproto.FrameData, p); err != nil {
			return err
		}
	}
	g.mu.Lock()
	stopped := c.stopped
	g.mu.Unlock()
	if stopped {
		return agentproto.WriteFrame(st, agentproto.FrameExit, []byte("0"))
	}
	return st.Close()
}

// awaitCompanions waits, as the real guest does before it starts a server's process, until
// the server's companions with a ready port are ready, or says which isn't.
func (g *Guest) awaitCompanions(server string) error {
	g.mu.Lock()
	var waits []*CompanionProc
	for _, c := range g.companions {
		if c.Server == server && c.ReadyPort != 0 {
			waits = append(waits, c)
		}
	}
	g.mu.Unlock()
	for _, c := range waits {
		deadline := time.Now().Add(time.Duration(c.readyWait) * time.Second)
		for {
			g.mu.Lock()
			state, stopped := c.State, c.stopped
			g.mu.Unlock()
			if state == agentproto.CompanionRunning || stopped {
				break
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("companion %s isn't ready after %d seconds: nothing answers on 127.0.0.1:%d", c.Name, c.readyWait, c.ReadyPort)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	return nil
}

// companionStateLocked lists the companions, for the control API.
func (g *Guest) companionStateLocked() []CompanionProc {
	out := []CompanionProc{}
	for _, c := range g.companions {
		cp := *c
		cp.Lines = slices.Clone(c.Lines)
		cp.views, cp.out, cp.line = nil, nil, nil
		out = append(out, cp)
	}
	return out
}
