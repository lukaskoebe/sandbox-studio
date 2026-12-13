package doctor

import (
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

func hostVirtualization(p *Probes) {
	p.Access = func(path string) error { return unix.Access(path, unix.R_OK|unix.W_OK) }
	p.KVMGroup = kvmGroup
	p.OOMKillers = oomKillers
	p.MemInfo = memInfo
}

// oomKillers finds earlyoom and systemd-oomd among the host's processes, by the name in
// /proc/<pid>/comm, with earlyoom's arguments from its command line.
func oomKillers() ([]OOMKiller, error) {
	dirs, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	var out []OOMKiller
	seen := map[string]bool{}
	for _, d := range dirs {
		if _, err := strconv.Atoi(d.Name()); err != nil {
			continue
		}
		comm, err := os.ReadFile(filepath.Join("/proc", d.Name(), "comm"))
		if err != nil {
			continue // gone, or not ours to read
		}
		name := strings.TrimSpace(string(comm))
		if (name != "earlyoom" && name != "systemd-oomd") || seen[name] {
			continue
		}
		seen[name] = true
		k := OOMKiller{Name: name}
		if cmd, err := os.ReadFile(filepath.Join("/proc", d.Name(), "cmdline")); err == nil {
			if args := strings.Split(strings.TrimRight(string(cmd), "\x00"), "\x00"); len(args) > 1 {
				k.Args = args[1:]
			}
		}
		out = append(out, k)
	}
	return out, nil
}

// memInfo reads MemTotal, MemAvailable, SwapTotal and SwapFree from /proc/meminfo.
func memInfo() (MemInfo, error) {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return MemInfo{}, err
	}
	var m MemInfo
	for line := range strings.SplitSeq(string(b), "\n") {
		key, rest, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		f := strings.Fields(rest)
		if len(f) == 0 {
			continue
		}
		kb, err := strconv.ParseUint(f[0], 10, 64)
		if err != nil {
			continue
		}
		switch key {
		case "MemTotal":
			m.Total = kb << 10
		case "MemAvailable":
			m.Available = kb << 10
		case "SwapTotal":
			m.SwapTotal = kb << 10
		case "SwapFree":
			m.SwapFree = kb << 10
		}
	}
	return m, nil
}

// kvmGroup reports whether the current user is listed in the kvm group and whether this
// process already carries it. A user added with usermod gets it only in new sessions.
func kvmGroup() (member, active bool, err error) {
	g, err := user.LookupGroup("kvm")
	if err != nil {
		return false, false, err
	}
	u, err := user.Current()
	if err != nil {
		return false, false, err
	}
	ids, err := u.GroupIds()
	if err != nil {
		return false, false, err
	}
	member = slices.Contains(ids, g.Gid)
	gid, err := strconv.Atoi(g.Gid)
	if err != nil {
		return member, false, err
	}
	groups, err := os.Getgroups()
	if err != nil {
		return member, false, err
	}
	return member, slices.Contains(groups, gid) || os.Getegid() == gid, nil
}

// hostMemory is the host's total memory, MemTotal in /proc/meminfo.
func hostMemory() (uint64, error) {
	var info unix.Sysinfo_t
	if err := unix.Sysinfo(&info); err != nil {
		return 0, err
	}
	return uint64(info.Totalram) * uint64(info.Unit), nil
}
