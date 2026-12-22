package sandboxes

import (
	"context"
	"slices"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/runtime"
	"github.com/lukaskoebe/sandbox-studio/internal/version"
)

// disksEvery is how often WatchDisks asks the guests how full their disks are, unless
// Manager.DisksEvery says.
const disksEvery = time.Minute

// WatchDisks asks the guests of running sandboxes how full their disks are every
// disksEvery while a UI tab is open, and publishes events.TopicSandboxes when one becomes
// nearly full or has room again: the view's LowDisks.
func (m *Manager) WatchDisks(ctx context.Context) {
	if m.Bus == nil {
		return
	}
	every := m.DisksEvery
	if every <= 0 {
		every = disksEvery
	}
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if !m.Bus.Watched() {
			continue
		}
		connected := map[string]bool{}
		for _, id := range m.Hub.ConnectedIDs() {
			connected[id] = true
		}
		recs, err := m.Store.AllSandboxes(ctx)
		if err != nil {
			continue
		}
		for _, rec := range recs {
			if Public(rec) && connected[rec.ID] {
				m.checkDisks(ctx, rec.EnvironmentID, rec.ID)
			} else {
				m.lowDisks.Delete(rec.ID)
			}
		}
	}
}

// checkDisks asks a sandbox's guest how full its disks are and keeps the low ones for
// its view. A guest that can't say, such as one older than KindDisk, has none.
func (m *Manager) checkDisks(ctx context.Context, envID, id string) {
	ctx, cancel := context.WithTimeout(ctx, terminalsAsk)
	defer cancel()
	disks, err := m.Hub.Disks(ctx, id)
	if err != nil {
		disks = nil
	}
	m.noteDisks(envID, id, disks)
}

// noteDisks keeps the sandbox's nearly full disks for its view, and publishes a change. In a
// sandbox without a home disk the home and the root disk are one, which the guest reports
// twice: it is told as the home, whose filling stops the agents.
func (m *Manager) noteDisks(envID, id string, disks []agentproto.Disk) {
	home := slices.IndexFunc(disks, func(d agentproto.Disk) bool { return d.Name == agentproto.DiskHome })
	low := slices.DeleteFunc(slices.Clone(disks), func(d agentproto.Disk) bool {
		return !d.Low() || d.Name == agentproto.DiskRoot && home >= 0 && d.Total == disks[home].Total && d.Free == disks[home].Free
	})
	var before []agentproto.Disk
	if v, ok := m.lowDisks.Load(id); ok {
		before = v.([]agentproto.Disk)
	}
	if len(low) == 0 {
		m.lowDisks.Delete(id)
	} else {
		m.lowDisks.Store(id, low)
	}
	// Free space changes all the time; a change of which disks are low, or of how full a
	// low one is to the nearest 16 MiB, is news.
	if !slices.EqualFunc(before, low, func(a, b agentproto.Disk) bool {
		return a.Name == b.Name && a.Free>>24 == b.Free>>24
	}) {
		m.publish(envID, id)
	}
}

// forgetLowDisk drops one disk from the nearly full ones, once it has been given room; the next
// look at the disks says how full it is.
func (m *Manager) forgetLowDisk(id, name string) {
	low := slices.DeleteFunc(slices.Clone(m.LowDisks(id)), func(d agentproto.Disk) bool { return d.Name == name })
	if len(low) == 0 {
		m.lowDisks.Delete(id)
		return
	}
	m.lowDisks.Store(id, low)
}

// LowDisks are the sandbox's disks that were nearly full when Studio last asked.
func (m *Manager) LowDisks(id string) []agentproto.Disk {
	if v, ok := m.lowDisks.Load(id); ok {
		return v.([]agentproto.Disk)
	}
	return nil
}

// DiskUse is one of a sandbox's disks: where it is mounted, the size Studio made it with, and
// how full it is when its guest said.
type DiskUse struct {
	Name     string `json:"name" enum:"workspace,home,docker,root"`
	Path     string `json:"path" doc:"Where the sandbox mounts it"`
	SizeMiB  int    `json:"sizeMiB,omitempty" doc:"The size it was given"`
	Measured bool   `json:"measured" doc:"The guest said how full it is just now, in the bytes below"`
	Used     int64  `json:"used,omitempty" doc:"Bytes in use"`
	Free     int64  `json:"free,omitempty" doc:"Bytes free to the terminal user, or to root for Docker's disk"`
	Total    int64  `json:"total,omitempty" doc:"The size of its filesystem in bytes, a little under SizeMiB"`
	Low      bool   `json:"low,omitempty" doc:"Nearly full: under a tenth of it, up to 512 MiB, is free"`
}

// DiskUsage is how a sandbox's disks are used.
type DiskUsage struct {
	Disks []DiskUse `json:"disks" nullable:"false"`
	// Outdated: a guest from an older Studio answers without the root disk, or not at all,
	// until the sandbox restarts with the current agent.
	Outdated bool `json:"outdated,omitempty" doc:"The sandbox's guest agent is from an older Studio and leaves out what it doesn't know: restart the sandbox to see all of it"`
}

// diskUseAsk is the longest Disks waits for the guest; a page asks again soon.
const diskUseAsk = 3 * time.Second

// Disks lists the sandbox's disks with their sizes and, while its guest is connected, how full
// each one is. It answers for a sandbox that doesn't run too, with the sizes alone.
func (m *Manager) Disks(ctx context.Context, envID, id string) (DiskUsage, error) {
	rec, err := m.PublicSandbox(ctx, envID, id)
	if err != nil {
		return DiskUsage{}, err
	}
	// The disks people fill first come first, and the root disk, which holds the rest, last.
	out := DiskUsage{Disks: []DiskUse{{Name: agentproto.DiskWorkspace, Path: runtime.WorkspacePath, SizeMiB: rec.WorkspaceMiB}}}
	// Without a home disk the home is on the root disk, which the guest names home too.
	if rec.HomeMiB > 0 {
		out.Disks = append(out.Disks, DiskUse{Name: agentproto.DiskHome, Path: runtime.HomePath, SizeMiB: rec.HomeMiB})
	}
	out.Disks = append(out.Disks, DiskUse{Name: agentproto.DiskDocker, Path: runtime.DockerPath, SizeMiB: rec.DockerMiB},
		DiskUse{Name: agentproto.DiskRoot, Path: "/", SizeMiB: rootMiB(rec)})
	hello, connected := m.Hub.Connected(id)
	if !connected {
		return out, nil
	}
	ctx, cancel := context.WithTimeout(ctx, diskUseAsk)
	defer cancel()
	reported, err := m.Hub.Disks(ctx, id)
	if err == nil {
		m.noteDisks(envID, id, reported)
	}
	for i, d := range out.Disks {
		j := slices.IndexFunc(reported, func(r agentproto.Disk) bool { return r.Name == d.Name })
		if j < 0 {
			continue
		}
		r := reported[j]
		out.Disks[i].Measured, out.Disks[i].Used, out.Disks[i].Free, out.Disks[i].Total, out.Disks[i].Low = true, r.InUse(), r.Free, r.Total, r.Low()
	}
	out.Outdated = !out.Disks[len(out.Disks)-1].Measured && hello.Version != version.Version
	return out, nil
}
