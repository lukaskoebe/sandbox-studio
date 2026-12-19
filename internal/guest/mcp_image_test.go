//go:build linux

package guest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

const (
	digestA = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	digestB = "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

// fakeDocker answers the docker commands an image server's install runs, with the images it
// holds by reference.
type fakeDocker struct {
	images     map[string]dockerImage
	containers []string
	volumes    []string
	pullErr    string // what a failed pull writes
	free       int64
	ran        []string
}

func (d *fakeDocker) run(_ context.Context, step agentproto.MCPStep, _ []string, _ string, out io.Writer) error {
	a := step.Args
	d.ran = append(d.ran, strings.Join(a[1:], " "))
	switch line := strings.Join(a[1:min(len(a), 3)], " "); {
	case a[1] == "version":
		fmt.Fprintln(out, "29.0.0")
	case a[1] == "pull":
		if d.pullErr != "" {
			fmt.Fprintln(out, d.pullErr)
			return errors.New("exit status 1")
		}
		_, dig, _ := strings.Cut(a[2], "@")
		d.images[a[2]] = dockerImage{ID: "sha256:id-" + dig[7:10], RepoDigests: []string{a[2]}, OS: "linux"}
	case line == "image inspect":
		img, ok := d.images[a[len(a)-1]]
		if !ok {
			fmt.Fprintln(out, "Error: No such image")
			return errors.New("exit status 1")
		}
		return json.NewEncoder(out).Encode(img)
	case line == "image ls":
		for _, i := range d.images {
			fmt.Fprintln(out, i.ID)
		}
	case line == "image rm":
		for ref, i := range d.images {
			if slices.Contains(a[4:], i.ID) {
				delete(d.images, ref)
			}
		}
	case line == "container ls":
		fmt.Fprintln(out, strings.Join(d.containers, "\n"))
	case line == "container rm":
		d.containers = nil
	case line == "volume ls":
		fmt.Fprintln(out, strings.Join(d.volumes, "\n"))
	case line == "volume rm":
		d.volumes = slices.DeleteFunc(d.volumes, func(v string) bool { return slices.Contains(a[4:], v) })
	default:
		return fmt.Errorf("unexpected docker command %v", a)
	}
	return nil
}

func imageInstaller(t *testing.T) (*mcpInstaller, *fakeDocker) {
	d := &fakeDocker{images: map[string]dockerImage{}, free: 8 << 30}
	return &mcpInstaller{prefix: t.TempDir(), run: d.run, own: func(string, bool) error { return nil }, free: func() (int64, error) { return d.free, nil }}, d
}

func imageInstall(digest string) agentproto.MCPInstall {
	return agentproto.MCPInstall{Server: "notes", Registry: agentproto.RegistryOCI, Package: "ghcr.io/acme/mcp", Version: digest, Size: 100 << 20}
}

func TestInstallImage(t *testing.T) {
	m, d := imageInstaller(t)
	res := m.install(context.Background(), imageInstall(digestA))
	if res.Failure != "" || res.Program != "ghcr.io/acme/mcp@"+digestA || res.Integrity != digestA {
		t.Fatalf("install = %+v", res)
	}
	start := agentproto.StartMCP{Server: "notes", Computer: "s1", Command: []string{res.Program, "--x"}, Image: &agentproto.MCPImage{}}
	rec, err := checkStartMCP(m.prefix, start)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.checkImage(context.Background(), rec); err != nil {
		t.Fatal(err)
	}
	// A start that names another image, or no container, is refused.
	other := start
	other.Command = []string{"ghcr.io/acme/mcp@" + digestB}
	if _, err := checkStartMCP(m.prefix, other); err == nil {
		t.Error("another digest starts")
	}
	other = start
	other.Image = nil
	if _, err := checkStartMCP(m.prefix, other); err == nil || !strings.Contains(err.Error(), "disagree") {
		t.Errorf("a start without a container: %v", err)
	}

	// A newer image replaces the old one, whose space is free again.
	d.containers = []string{"c1"}
	res = m.install(context.Background(), imageInstall(digestB))
	if res.Failure != "" || len(d.images) != 1 || d.images["ghcr.io/acme/mcp@"+digestB].ID == "" || len(d.containers) != 0 {
		t.Fatalf("update = %+v, images %v, containers %v", res, d.images, d.containers)
	}
	// The same one again downloads nothing.
	d.ran = nil
	d.pullErr = "no network"
	if res = m.install(context.Background(), imageInstall(digestB)); res.Failure != "" || slices.ContainsFunc(d.ran, func(s string) bool { return strings.HasPrefix(s, "pull") }) {
		t.Errorf("reinstall = %+v, ran %v", res, d.ran)
	}
	// Docker names another image by the digest than the install recorded.
	d.images["ghcr.io/acme/mcp@"+digestB] = dockerImage{ID: "sha256:other"}
	if rec, err = checkStartMCP(m.prefix, agentproto.StartMCP{Server: "notes", Computer: "s1", Command: []string{res.Program}, Image: &agentproto.MCPImage{}}); err != nil {
		t.Fatal(err)
	}
	if err := m.checkImage(context.Background(), rec); err == nil || !strings.Contains(err.Error(), "isn't the one") {
		t.Errorf("a swapped image: %v", err)
	}
	d.images = nil
	if err := m.checkImage(context.Background(), rec); err == nil || !strings.Contains(err.Error(), "reinstall the server") {
		t.Errorf("a missing image: %v", err)
	}
}

func TestInstallImageFailures(t *testing.T) {
	m, d := imageInstaller(t)
	d.pullErr = "write /var/lib/docker/x: no space left on device"
	res := m.install(context.Background(), imageInstall(digestA))
	if !strings.Contains(res.Failure, "too big for the VM's Docker disk") || res.Kept {
		t.Errorf("a full disk: %+v", res)
	}
	d.pullErr = ""
	if res = m.install(context.Background(), imageInstall(digestA)); res.Failure != "" {
		t.Fatal(res.Failure)
	}
	// A newer image that can't be pulled leaves the one there.
	d.pullErr = "connection refused"
	res = m.install(context.Background(), imageInstall(digestB))
	if !strings.Contains(res.Failure, "couldn't pull") || !res.Kept || len(d.images) != 1 {
		t.Errorf("a failed update: %+v, images %v", res, d.images)
	}
	if _, err := checkStartMCP(m.prefix, agentproto.StartMCP{Server: "notes", Computer: "s1", Command: []string{"ghcr.io/acme/mcp@" + digestA}, Image: &agentproto.MCPImage{}}); err != nil {
		t.Errorf("the old image after a failed update: %v", err)
	}
	// Without room for both, the old one goes first.
	d.pullErr, d.free = "", 300<<20
	res = m.install(context.Background(), imageInstall(digestB))
	if res.Failure != "" || !strings.Contains(res.Log, "make room") {
		t.Errorf("an update on a small disk: %+v", res)
	}
	d.free = 10 << 20
	res = m.install(context.Background(), imageInstall(digestA))
	if !strings.Contains(res.Failure, "100 MiB to download and takes about 400 MiB there, and the disk has 10 MiB free") || res.Kept {
		t.Errorf("no room at all: %+v", res)
	}
	if _, err := os.Stat(filepath.Join(m.prefix, "notes")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a record of an image that is gone: %v", err)
	}
}

func TestRemoveVolumes(t *testing.T) {
	m, d := imageInstaller(t)
	mine := agentproto.MCPVolume("notes", "/data")
	d.volumes = []string{mine, "studio-notes2-aa", "other"}
	if err := m.removeVolumes(context.Background(), "notes"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(d.volumes, []string{"studio-notes2-aa", "other"}) {
		t.Errorf("volumes left = %v", d.volumes)
	}
}
