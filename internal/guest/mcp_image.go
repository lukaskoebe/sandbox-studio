//go:build linux

package guest

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// An MCP server published as a container image (agentproto/mcpimage.go). The install pulls the
// image by its digest into the VM's Docker, removes the server's older ones, and records
// Docker's ID of it. A process is one container of the image, from what the VM holds: a run
// never asks the registry.

const (
	// dockerWait bounds the wait for a booting VM's Docker.
	dockerWait = 90 * time.Second
	// dockerDisk is the disk that holds Docker's images and volumes.
	dockerDisk = "/var/lib/docker"
)

// imageRoom is about what an image that downloads size bytes takes on Docker's disk: its
// layers, packed and unpacked.
func imageRoom(size int64) int64 { return size * 4 }

// diskFree is the free space of the disk path is on, for processes that aren't root.
func diskFree(path string) (int64, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return 0, err
	}
	return int64(st.Bavail) * int64(st.Bsize), nil
}

// docker runs one docker command and returns its output.
func (m *mcpInstaller) docker(ctx context.Context, args ...string) (string, error) {
	var out bytes.Buffer
	err := m.run(ctx, agentproto.MCPStep{Args: append([]string{"docker"}, args...)}, nil, "/", &out)
	if err != nil {
		err = fmt.Errorf("docker %s: %w: %s", args[0], err, tail(strings.TrimSpace(out.String()), 512))
	}
	return out.String(), err
}

// awaitDocker waits for the VM's Docker to answer, which takes a moment after the VM booted.
func (m *mcpInstaller) awaitDocker(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, dockerWait)
	defer cancel()
	for {
		_, err := m.docker(ctx, "version", "--format", "{{.Server.Version}}")
		if err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("the VM's Docker doesn't answer: %w", err)
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// dockerImage is what Studio reads of `docker image inspect`.
type dockerImage struct {
	ID           string   `json:"Id"`
	RepoDigests  []string `json:"RepoDigests"`
	OS           string   `json:"Os"`
	Architecture string   `json:"Architecture"`
}

func (m *mcpInstaller) inspect(ctx context.Context, ref string) (dockerImage, error) {
	var img dockerImage
	out, err := m.docker(ctx, "image", "inspect", "--format", "{{json .}}", ref)
	if err != nil {
		return img, err
	}
	if err := json.Unmarshal([]byte(out), &img); err != nil || img.ID == "" {
		return img, errors.New("docker describes the image in a way Studio can't read")
	}
	return img, nil
}

// removeImages removes every image of the VM's Docker but keep, and the containers Studio left,
// which no process uses: the host ends a server's processes before an install.
func (m *mcpInstaller) removeImages(ctx context.Context, keep string) error {
	if err := m.removeContainers(ctx); err != nil {
		return err
	}
	out, err := m.docker(ctx, "image", "ls", "--quiet", "--no-trunc")
	if err != nil {
		return err
	}
	ids := slices.DeleteFunc(slices.Compact(slices.Sorted(strings.FieldsSeq(out))), func(id string) bool { return id == keep })
	if len(ids) == 0 {
		return nil
	}
	_, err = m.docker(ctx, append([]string{"image", "rm", "--force"}, ids...)...)
	return err
}

// removeContainers removes the containers of MCP servers.
func (m *mcpInstaller) removeContainers(ctx context.Context) error {
	out, err := m.docker(ctx, "container", "ls", "--all", "--quiet", "--no-trunc", "--filter", "label="+agentproto.MCPImageLabel)
	if err != nil {
		return err
	}
	ids := strings.Fields(out)
	if len(ids) == 0 {
		return nil
	}
	_, err = m.docker(ctx, append([]string{"container", "rm", "--force"}, ids...)...)
	return err
}

// removeVolumes removes the volumes that keep what server's containers wrote.
func (m *mcpInstaller) removeVolumes(ctx context.Context, server string) error {
	if err := m.removeContainers(ctx); err != nil {
		return err
	}
	out, err := m.docker(ctx, "volume", "ls", "--quiet")
	if err != nil {
		return err
	}
	names := slices.DeleteFunc(strings.Fields(out), func(n string) bool { return !strings.HasPrefix(n, agentproto.MCPVolumePrefix(server)) })
	if len(names) == 0 {
		return nil
	}
	_, err = m.docker(ctx, append([]string{"volume", "rm", "--force"}, names...)...)
	return err
}

// installImage pulls the image of in and records it. What was installed before stays until the
// new image is there, unless the disk can't hold both.
func (m *mcpInstaller) installImage(ctx context.Context, in agentproto.MCPInstall, out *mcpLog) agentproto.MCPInstalled {
	dir := filepath.Join(m.prefix, in.Server)
	_, err := os.Stat(filepath.Join(dir, agentproto.MCPInstallFile))
	kept := err == nil
	fail := func(err error) agentproto.MCPInstalled {
		if ctx.Err() != nil {
			err = fmt.Errorf("the install took longer than %d minutes", agentproto.MCPInstallTimeout/60)
		}
		return agentproto.MCPInstalled{Log: out.String(), Failure: err.Error(), Kept: kept}
	}
	if err := m.awaitDocker(ctx); err != nil {
		return fail(err)
	}
	ref := agentproto.MCPImageProgram(in.Package, in.Version)
	free, err := m.free()
	if err != nil {
		return fail(fmt.Errorf("the VM's Docker disk: %w", err))
	}
	// The same image again, as a reinstall asks for, needs no download.
	_, missing := m.inspect(ctx, ref)
	if missing != nil && free < imageRoom(in.Size) && kept {
		fmt.Fprintf(out, "The disk has %s free: removing the image before to make room\n", size(free))
		if err := os.RemoveAll(dir); err != nil {
			return fail(err)
		}
		kept = false
		if err := m.removeImages(ctx, ""); err != nil {
			return fail(err)
		}
		if free, err = m.free(); err != nil {
			return fail(err)
		}
	}
	// Packed and unpacked, an image never takes less than twice its download.
	if missing != nil && free < 2*in.Size {
		return fail(fmt.Errorf("the image is too big for the VM's Docker disk: it is %s to download and takes about %s there, and the disk has %s free",
			size(in.Size), size(imageRoom(in.Size)), size(free)))
	}
	steps := agentproto.MCPInstallSteps(in)
	if missing == nil {
		fmt.Fprintf(out, "The VM has %s already\n", ref)
		steps = nil
	}
	for _, step := range steps {
		fmt.Fprintf(out, "$ %s\n", strings.Join(step.Args, " "))
		if err := m.run(ctx, step, nil, "/", out); err != nil {
			if strings.Contains(out.String(), "no space left on device") {
				return fail(errors.New("the image is too big for the VM's Docker disk: no space left on it"))
			}
			return fail(fmt.Errorf("docker couldn't pull the image: %w", err))
		}
	}
	img, err := m.inspect(ctx, ref)
	if err != nil {
		return fail(err)
	}
	// Docker checks each layer and manifest against its digest as it pulls; this checks that
	// what it names by the digest is the image Studio pinned.
	if img.ID != in.Version && !slices.ContainsFunc(img.RepoDigests, func(d string) bool { return strings.HasSuffix(d, "@"+in.Version) }) {
		return fail(fmt.Errorf("docker has another image than %s", ref))
	}
	rec, err := json.Marshal(agentproto.MCPRecord{Registry: in.Registry, Package: in.Package, Version: in.Version, Program: ref, Integrity: in.Version, ImageID: img.ID})
	if err != nil {
		return fail(err)
	}
	if err := os.RemoveAll(dir); err != nil {
		return fail(err)
	}
	kept = false
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fail(err)
	}
	if _, err := writeIfChanged(filepath.Join(dir, agentproto.MCPInstallFile), rec); err != nil {
		return fail(err)
	}
	if err := m.removeImages(ctx, img.ID); err != nil {
		// The new image works; the old one only takes space until the next install.
		fmt.Fprintf(out, "Removing older images: %v\n", err)
	}
	fmt.Fprintf(out, "Installed %s\n", ref)
	return agentproto.MCPInstalled{Program: ref, Integrity: in.Version, Log: out.String()}
}

// size is n bytes for a message.
func size(n int64) string {
	if n < 1<<30 {
		return fmt.Sprintf("%d MiB", n>>20)
	}
	return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
}

// checkImage reports whether the VM's Docker still has exactly the image the install recorded.
func (m *mcpInstaller) checkImage(ctx context.Context, rec agentproto.MCPRecord) error {
	if err := m.awaitDocker(ctx); err != nil {
		return err
	}
	img, err := m.inspect(ctx, rec.Program)
	if err != nil {
		return fmt.Errorf("the VM has no image %s any more: reinstall the server (%w)", rec.Program, err)
	}
	if img.ID != rec.ImageID {
		return fmt.Errorf("the VM's image %s isn't the one the install recorded: reinstall the server", rec.Program)
	}
	return nil
}

// serveMCPImage runs an image server's process for one computer: a container of the recorded
// image, whose stdio st carries. The container goes when the stream does, whatever it makes of
// the signal docker passes on.
func (a *Agent) serveMCPImage(st net.Conn, br *bufio.Reader, req agentproto.StartMCP, rec agentproto.MCPRecord) error {
	m := a.mcpInstaller()
	ctx, cancel := context.WithTimeout(context.Background(), dockerWait+30*time.Second)
	defer cancel()
	if err := m.checkImage(ctx, rec); err != nil {
		return replyError(st, err)
	}
	// Containers a guest agent before this one left run for nobody.
	var stale error
	a.mcpImageOnce.Do(func() { stale = m.removeContainers(ctx) })
	if stale != nil {
		a.log.Warn("removing old containers of an MCP server", "err", stale)
	}
	if out, err := a.run("mkdir", "-p", agentproto.MCPFilesDir); err != nil {
		return replyError(st, fmt.Errorf("the folder of the server's files: %v: %s", err, tail(string(out), 512)))
	}
	if err := os.MkdirAll(filepath.Join(mcpLogDir, req.Server), 0o700); err != nil {
		return replyError(st, err)
	}
	name := "studio-mcp-" + req.Server + "-" + randomSuffix()
	line := agentproto.MCPImageCommand(req, name)
	cmd := a.command(line[0], line[1:]...)
	cmd.Env = append(cmd.Env, mcpEnv(req.Env)...)
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		// No error says it is gone already, as after a normal exit.
		_, _ = m.docker(ctx, "container", "rm", "--force", name)
	}()
	return runACP(&a.mcp, st, br, cmd, req.Server+"/"+req.Computer, filepath.Join(mcpLogDir, req.Server, req.Computer+".log"))
}

func randomSuffix() string {
	b := make([]byte, 6)
	_, _ = io.ReadFull(rand.Reader, b)
	return hex.EncodeToString(b)
}
