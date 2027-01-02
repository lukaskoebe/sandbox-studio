//go:build linux

package guest

import (
	"bytes"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// The VM's host process keeps each page of guest memory resident once the guest touched it,
// until the guest's kernel reports the page free (the balloon's free page reporting). Two things
// keep a long-running VM large on the host: the kernel never frees the page cache while it has
// room, and it reports free blocks of 2 MiB and up only, while dropped cache leaves mostly
// smaller ones. So freeing memory drops the cache and has the kernel report single pages for a
// while. It doesn't always: each page reported costs a fault when it is used again.

// reportSmallFor is how long the kernel reports single pages after the cache was dropped. It
// works through the free blocks in rounds of 2 s, a part of them in each.
const reportSmallFor = time.Minute

// Files of the guest's kernel, under the root.
const (
	dropCachesFile  = "proc/sys/vm/drop_caches"
	reportOrderFile = "sys/module/page_reporting/parameters/page_reporting_order"
	memInfoFile     = "proc/meminfo"
)

// memoryFreer drops the guest's page cache and has the kernel report the memory to the host.
type memoryFreer struct {
	mu      sync.Mutex
	normal  []byte      // the reporting order to put back; nil while it is in place
	restore *time.Timer // puts it back
}

// free drops the caches of the kernel at root, and returns what they held before and after.
// Files not written to the disk yet stay cached.
func (f *memoryFreer) free(root string, small time.Duration, log *slog.Logger) (agentproto.FreedMemory, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	before, err := cachedMemory(root)
	if err != nil {
		return agentproto.FreedMemory{}, err
	}
	// A kernel without the setting still reports the large blocks.
	f.reportSmall(filepath.Join(root, reportOrderFile), small, log)
	if err := os.WriteFile(filepath.Join(root, dropCachesFile), []byte("3\n"), 0o200); err != nil {
		return agentproto.FreedMemory{}, fmt.Errorf("dropping the page cache: %w", err)
	}
	after, err := cachedMemory(root)
	return agentproto.FreedMemory{Before: before, After: after}, err
}

// reportSmall has the kernel report single pages for d; called again meanwhile, for d from then.
func (f *memoryFreer) reportSmall(path string, d time.Duration, log *slog.Logger) {
	if f.normal != nil {
		f.restore.Reset(d)
		return
	}
	order, err := os.ReadFile(path)
	if err != nil {
		return
	}
	if order = bytes.TrimSpace(order); string(order) == "0" {
		return
	}
	if err := os.WriteFile(path, []byte("0\n"), 0o644); err != nil {
		log.Warn("reporting small free blocks to the host", "err", err)
		return
	}
	f.normal = order
	f.restore = time.AfterFunc(d, func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.normal == nil {
			return
		}
		if err := os.WriteFile(path, append(f.normal, '\n'), 0o644); err != nil {
			log.Warn("putting the size of the free blocks reported back", "err", err)
		}
		f.normal = nil
	})
}

// cachedMemory is how much memory the kernel at root can drop without losing anything: cached
// files, without tmpfs's, and the reclaimable part of the slab.
func cachedMemory(root string) (uint64, error) {
	b, err := os.ReadFile(filepath.Join(root, memInfoFile))
	if err != nil {
		return 0, err
	}
	var cached, shmem uint64
	for line := range strings.Lines(string(b)) {
		key, rest, _ := strings.Cut(line, ":")
		switch key {
		case "Buffers", "Cached", "SReclaimable", "Shmem":
		default:
			continue
		}
		kib, err := strconv.ParseUint(strings.TrimSuffix(strings.TrimSpace(rest), " kB"), 10, 64)
		if err != nil {
			return 0, fmt.Errorf("meminfo: %s: %w", key, err)
		}
		if key == "Shmem" {
			shmem = kib << 10
		} else {
			cached += kib << 10
		}
	}
	return cached - min(shmem, cached), nil
}

// freeMemory answers agentproto.KindFreeMemory.
func (a *Agent) freeMemory(st net.Conn) error {
	freed, err := a.memory.free("/", reportSmallFor, a.log)
	if err != nil {
		return agentproto.WriteJSONLine(st, agentproto.Error{Error: err.Error()})
	}
	return agentproto.WriteJSONLine(st, freed)
}
