//go:build linux

package guest

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// A server's process signs in by opening a browser, which a broker VM doesn't have: xdg-open
// and its kin are links to the guest agent, first on the process's PATH, and $BROWSER names
// one. Run by those names the agent is `studio-agent open-url`, which hands the address to
// Studio (docs/mcp.md#signing-in-to-a-local-server). What the server then keeps of the sign-in
// stays in the agent user's home, which KindMCPForget clears.

// linkOpenCommands makes dir, owned by root, with a link to self for each open command.
func linkOpenCommands(dir, self string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for _, name := range agentproto.MCPOpenCommands {
		if err := linkCommand(filepath.Join(dir, name), self); err != nil {
			return err
		}
	}
	return nil
}

// linkBrowserStandIns links the open commands in dir to self for a computer's own programs, such
// as a harness whose user clicked a link in its terminal (agentcall.RunOpenURL). One installed in
// system keeps working: a link made before it was is removed.
func linkBrowserStandIns(dir, system, self string) error {
	for _, name := range agentproto.MCPOpenCommands {
		if _, err := os.Lstat(filepath.Join(system, name)); err == nil {
			link := filepath.Join(dir, name)
			if target, err := os.Readlink(link); err == nil && filepath.Base(target) == "studio-agent" {
				if err := os.Remove(link); err != nil {
					return err
				}
			}
			continue
		}
		if err := linkCommand(filepath.Join(dir, name), self); err != nil {
			return err
		}
	}
	return nil
}

// openEnv is env with dir first on PATH and $BROWSER set to its xdg-open.
func openEnv(env []string, dir string) []string {
	path := "/usr/local/bin:/usr/bin:/bin"
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			path = v // the last one counts, as exec takes it
		}
	}
	return append(env, "PATH="+dir+":"+path, "BROWSER="+filepath.Join(dir, "xdg-open"))
}

// forgetMCP answers KindMCPForget.
func (a *Agent) forgetMCP(st net.Conn, br *bufio.Reader) error {
	var req agentproto.MCPForget
	if err := readBody(br, 64<<10, &req); err != nil {
		return replyError(st, err)
	}
	if err := req.Check(); err != nil {
		return replyError(st, err)
	}
	for _, p := range a.mcp.leaders() {
		if strings.HasPrefix(p, req.Server+"/") {
			return replyError(st, errors.New("a process of the server still runs"))
		}
	}
	for _, p := range a.companions().leaders() {
		if strings.HasPrefix(p, req.Server+"/") {
			return replyError(st, errors.New("a companion of the server still runs"))
		}
	}
	if err := forgetHome(a.run, a.user.home, HomeSkel, req); err != nil {
		return replyError(st, err)
	}
	// An image server keeps nothing in the home: its containers write to their volumes.
	var rec agentproto.MCPRecord
	if req.Reset && readJSONFile(filepath.Join(agentproto.MCPDir(req.Server), agentproto.MCPInstallFile), &rec) == nil && rec.Registry == agentproto.RegistryOCI {
		ctx, cancel := context.WithTimeout(context.Background(), dockerWait+time.Minute)
		defer cancel()
		m := a.mcpInstaller()
		if err := m.awaitDocker(ctx); err != nil {
			return replyError(st, err)
		}
		if err := m.removeVolumes(ctx, req.Server); err != nil {
			return replyError(st, fmt.Errorf("removing the server's volumes: %w", err))
		}
	}
	return agentproto.WriteJSONLine(st, struct{}{})
}

// forgetHome removes req's files below home, or with Reset empties home and copies skel into
// it. run runs as the agent user, so a link in the home leads nowhere the user couldn't go.
func forgetHome(run func(name string, args ...string) ([]byte, error), home, skel string, req agentproto.MCPForget) error {
	if req.Reset {
		if out, err := run("find", home, "-mindepth", "1", "-delete"); err != nil {
			return fmt.Errorf("emptying the home: %v: %s", err, tail(string(out), 512))
		}
		if _, err := os.Stat(skel); err != nil {
			return nil
		}
		if out, err := run("cp", "-a", skel+"/.", home); err != nil {
			return fmt.Errorf("seeding the home: %v: %s", err, tail(string(out), 512))
		}
		return nil
	}
	for _, name := range req.Files {
		rel, err := agentproto.SignInFile(name)
		if err != nil {
			return err
		}
		if out, err := run("rm", "-rf", "--", filepath.Join(home, rel)); err != nil {
			return fmt.Errorf("removing ~/%s: %v: %s", rel, err, tail(string(out), 512))
		}
	}
	return nil
}
