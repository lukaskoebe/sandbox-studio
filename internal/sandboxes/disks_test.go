package sandboxes

import (
	"bufio"
	"context"
	"testing"
	"time"

	"github.com/hashicorp/yamux"

	"github.com/lukaskoebe/sandbox-studio/internal/agentchan"
	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/runtime"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/version"
)

// diskGuest connects a guest agent of the version given that answers KindDisk with reply: a
// []agentproto.Disk, or an agentproto.Error as a guest older than KindDisk answers.
func diskGuest(t *testing.T, f *checkpointFixture, guestVersion string, reply any) {
	t.Helper()
	answeringGuest(t, f, guestVersion, func(kind string) any {
		if kind == agentproto.KindDisk {
			return reply
		}
		return nil
	})
}

// answeringGuest connects a guest agent of the version given that answers each kind of stream with
// what answer returns, and closes it for nil.
func answeringGuest(t *testing.T, f *checkpointFixture, guestVersion string, answer func(kind string) any) {
	t.Helper()
	if err := f.manager.Hub.Listen(f.sandbox.ID, f.paths.AgentSocket(f.sandbox.ID)); err != nil {
		t.Fatal(err)
	}
	nc, err := agentchan.Dial(context.Background(), f.paths.AgentSocket(f.sandbox.ID))
	if err != nil {
		t.Fatal(err)
	}
	sess, err := yamux.Client(nc, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	hello, err := sess.Open()
	if err != nil {
		t.Fatal(err)
	}
	_ = agentproto.WriteJSONLine(hello, agentproto.Header{Kind: agentproto.KindHello})
	_ = agentproto.WriteJSONLine(hello, agentproto.Hello{Version: guestVersion, Arch: "amd64"})
	_ = hello.Close()
	go func() {
		for {
			st, err := sess.Accept()
			if err != nil {
				return
			}
			var h agentproto.Header
			if agentproto.ReadJSONLine(bufio.NewReader(st), &h) == nil {
				if reply := answer(h.Kind); reply != nil {
					_ = agentproto.WriteJSONLine(st, reply)
				}
			}
			st.Close()
		}
	}()
	ctx, cancel := context.WithTimeout(f.ctx, 5*time.Second)
	defer cancel()
	if err := f.manager.Hub.WaitConnected(ctx, f.sandbox.ID); err != nil {
		t.Fatal(err)
	}
}

func diskNames(u DiskUsage) []string {
	var names []string
	for _, d := range u.Disks {
		names = append(names, d.Name)
	}
	return names
}

func TestDisksOfASandboxThatDoesNotRunHaveTheirSizes(t *testing.T) {
	f := newCheckpointFixture(t)
	got, err := f.manager.Disks(f.ctx, f.env.ID, f.sandbox.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := []DiskUse{
		{Name: "workspace", Path: "/workspace", SizeMiB: 1024},
		{Name: "home", Path: "/home/agent", SizeMiB: DefaultHomeMiB},
		{Name: "docker", Path: "/var/lib/docker", SizeMiB: 1024},
		{Name: "root", Path: "/", SizeMiB: runtime.DefaultRootMiB},
	}
	if len(got.Disks) != len(want) || got.Outdated {
		t.Fatalf("disks = %+v", got)
	}
	for i := range want {
		if got.Disks[i] != want[i] {
			t.Errorf("disk %d = %+v, want %+v", i, got.Disks[i], want[i])
		}
	}
}

func TestDisksSayHowFullEachIs(t *testing.T) {
	f := newCheckpointFixture(t)
	diskGuest(t, f, version.Version, []agentproto.Disk{
		{Name: "home", Used: 1 << 30, Free: 3 << 30, Total: 4 << 30},
		{Name: "workspace", Used: 900 << 20, Free: 100 << 20, Total: 1 << 30},
		{Name: "docker", Used: 1 << 20, Free: 1000 << 20, Total: 1 << 30},
		{Name: "root", Used: 2 << 30, Free: 6 << 30, Total: 8 << 30},
	})
	got, err := f.manager.Disks(f.ctx, f.env.ID, f.sandbox.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Outdated {
		t.Error("a guest of this Studio is outdated")
	}
	byName := map[string]DiskUse{}
	for _, d := range got.Disks {
		if !d.Measured {
			t.Errorf("%s not measured", d.Name)
		}
		byName[d.Name] = d
	}
	if d := byName["root"]; d.Used != 2<<30 || d.Free != 6<<30 || d.Total != 8<<30 || d.Low {
		t.Errorf("root = %+v", d)
	}
	if d := byName["workspace"]; !d.Low || d.SizeMiB != 1024 {
		t.Errorf("workspace = %+v, want low", d)
	}
	// The nearly full workspace is the sandbox's low disk now, without waiting for the watch.
	if low := f.manager.LowDisks(f.sandbox.ID); len(low) != 1 || low[0].Name != "workspace" {
		t.Errorf("low disks = %+v", low)
	}
}

// A nearly full root disk is one Studio warns about, as it can be enlarged.
func TestAFullRootDiskIsLow(t *testing.T) {
	f := newCheckpointFixture(t)
	diskGuest(t, f, version.Version, []agentproto.Disk{
		{Name: "home", Used: 1 << 30, Free: 3 << 30, Total: 4 << 30},
		{Name: "root", Used: 8 << 30, Free: 1 << 20, Total: 8 << 30},
	})
	got, err := f.manager.Disks(f.ctx, f.env.ID, f.sandbox.ID)
	if err != nil {
		t.Fatal(err)
	}
	if d := got.Disks[len(got.Disks)-1]; d.Name != "root" || !d.Low {
		t.Errorf("root = %+v, want low", d)
	}
	if low := f.manager.LowDisks(f.sandbox.ID); len(low) != 1 || low[0].Name != "root" {
		t.Errorf("low disks = %+v, want the root disk", low)
	}
}

// Without a home disk the home is on the root disk, and the one full disk is told once.
func TestAFullRootDiskWithTheHomeOnItIsToldAsTheHome(t *testing.T) {
	f := newCheckpointFixture(t)
	setHomeMiB(t, f, 0)
	diskGuest(t, f, version.Version, []agentproto.Disk{
		{Name: "home", Used: 4 << 30, Free: 1 << 20, Total: 4 << 30},
		{Name: "root", Used: 4 << 30, Free: 1 << 20, Total: 4 << 30},
	})
	if _, err := f.manager.Disks(f.ctx, f.env.ID, f.sandbox.ID); err != nil {
		t.Fatal(err)
	}
	if low := f.manager.LowDisks(f.sandbox.ID); len(low) != 1 || low[0].Name != "home" {
		t.Errorf("low disks = %+v, want the home alone", low)
	}
}

// A guest from an older Studio leaves out the root disk and what is used, or doesn't know the
// request at all. Its disks keep their sizes, and the answer says to restart.
func TestDisksOfAnOlderGuest(t *testing.T) {
	t.Run("without the root disk", func(t *testing.T) {
		f := newCheckpointFixture(t)
		diskGuest(t, f, "v0.33.0", []agentproto.Disk{{Name: "home", Free: 3 << 30, Total: 4 << 30}})
		got, err := f.manager.Disks(f.ctx, f.env.ID, f.sandbox.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !got.Outdated {
			t.Error("not outdated")
		}
		for _, d := range got.Disks {
			if d.Measured != (d.Name == "home") {
				t.Errorf("%s measured %v", d.Name, d.Measured)
			}
			// Without Used, what isn't free is used.
			if d.Name == "home" && d.Used != 1<<30 {
				t.Errorf("home used %d", d.Used)
			}
		}
	})
	t.Run("without KindDisk", func(t *testing.T) {
		f := newCheckpointFixture(t)
		diskGuest(t, f, "v0.10.0", agentproto.Error{Error: "unknown stream kind \"disk\""})
		got, err := f.manager.Disks(f.ctx, f.env.ID, f.sandbox.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !got.Outdated || len(got.Disks) != 4 {
			t.Fatalf("disks = %+v", got)
		}
		for _, d := range got.Disks {
			if d.Measured {
				t.Errorf("%s measured", d.Name)
			}
		}
	})
}

// Without a home disk the home is on the root disk: the guest names that disk home as well as
// root, and the answer has it once, as root.
func TestDisksWithoutAHomeDisk(t *testing.T) {
	f := newCheckpointFixture(t)
	sb, err := f.store.CreateSandbox(f.ctx, store.Sandbox{EnvironmentID: f.env.ID, Name: "homeless", CPUs: 1, MemoryMiB: 512, WorkspaceMiB: 1024, DockerMiB: 1024})
	if err != nil {
		t.Fatal(err)
	}
	f.sandbox = sb
	diskGuest(t, f, version.Version, []agentproto.Disk{
		{Name: "home", Used: 2 << 30, Free: 6 << 30, Total: 8 << 30},
		{Name: "root", Used: 2 << 30, Free: 6 << 30, Total: 8 << 30},
	})
	got, err := f.manager.Disks(f.ctx, f.env.ID, f.sandbox.ID)
	if err != nil {
		t.Fatal(err)
	}
	if names := diskNames(got); len(names) != 3 || names[0] != "workspace" || names[1] != "docker" || names[2] != "root" {
		t.Fatalf("disks = %v", names)
	}
	if !got.Disks[2].Measured {
		t.Error("root not measured")
	}
}
