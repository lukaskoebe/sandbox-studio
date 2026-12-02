//go:build linux

package guest

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// stopGrace is how long a program gets to stop on SIGTERM before it is killed.
const stopGrace = 5 * time.Second

// stopPort stops what listens on a TCP port, as closing a preview in Studio does
// (agentproto.KindStopPort).
func stopPort(st net.Conn, port int) error {
	programs, err := stopListeners("/proc", port, stopGrace)
	if err != nil {
		return agentproto.WriteJSONLine(st, agentproto.Error{Error: err.Error()})
	}
	return agentproto.WriteJSONLine(st, agentproto.StoppedPort{Programs: programs})
}

// stopListeners sends SIGTERM to the programs listening on port, and SIGKILL to them if the
// port still listens after grace. It returns their names. A program run as root, such as
// Docker's proxy for a container's port or the guest agent, is left alone, and then nothing
// is stopped: the error says to stop it in a terminal.
func stopListeners(proc string, port int, grace time.Duration) ([]string, error) {
	if port <= 0 || port > 65535 {
		return nil, fmt.Errorf("invalid port %d", port)
	}
	inodes := listenInodes(proc, port)
	if len(inodes) == 0 {
		return nil, fmt.Errorf("nothing listens on port %d", port)
	}
	pids := socketOwners(proc, inodes)
	if len(pids) == 0 {
		return nil, fmt.Errorf("no program holds port %d", port)
	}
	var names []string
	for _, pid := range pids {
		name := procComm(proc, pid)
		if uid, ok := procUID(proc, pid); !ok || uid == 0 {
			return nil, fmt.Errorf("%s holds port %d and runs as root: stop it in a terminal", name, port)
		}
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	signalAll(pids, syscall.SIGTERM)
	if !portFreed(proc, port, inodes, grace) {
		signalAll(pids, syscall.SIGKILL)
		portFreed(proc, port, inodes, time.Second)
	}
	return names, nil
}

func signalAll(pids []int, sig syscall.Signal) {
	for _, pid := range pids {
		_ = syscall.Kill(pid, sig)
	}
}

// portFreed waits up to wait for none of the sockets to listen on port any more.
func portFreed(proc string, port int, inodes []uint64, wait time.Duration) bool {
	deadline := time.Now().Add(wait)
	for {
		left := listenInodes(proc, port)
		if !slices.ContainsFunc(inodes, func(i uint64) bool { return slices.Contains(left, i) }) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// listenInodes are the inodes of the TCP sockets listening on port, from proc's net/tcp and
// net/tcp6.
func listenInodes(proc string, port int) []uint64 {
	var out []uint64
	for _, table := range []string{"net/tcp", "net/tcp6"} {
		b, err := os.ReadFile(filepath.Join(proc, table))
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(b), "\n")[1:] {
			f := strings.Fields(line)
			if len(f) < 10 || f[3] != "0A" {
				continue
			}
			_, hexPort, ok := strings.Cut(f[1], ":")
			if p, err := strconv.ParseInt(hexPort, 16, 32); !ok || err != nil || int(p) != port {
				continue
			}
			if inode, err := strconv.ParseUint(f[9], 10, 64); err == nil && inode != 0 && !slices.Contains(out, inode) {
				out = append(out, inode)
			}
		}
	}
	return out
}

// socketOwners are the processes with one of the sockets open, by their file descriptors.
func socketOwners(proc string, inodes []uint64) []int {
	entries, err := os.ReadDir(proc)
	if err != nil {
		return nil
	}
	var pids []int
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 0 {
			continue
		}
		fdDir := filepath.Join(proc, e.Name(), "fd")
		fds, err := os.ReadDir(fdDir)
		if err != nil {
			continue
		}
		for _, fd := range fds {
			target, err := os.Readlink(filepath.Join(fdDir, fd.Name()))
			if err != nil {
				continue
			}
			inode, ok := strings.CutPrefix(target, "socket:[")
			if !ok {
				continue
			}
			n, err := strconv.ParseUint(strings.TrimSuffix(inode, "]"), 10, 64)
			if err == nil && slices.Contains(inodes, n) {
				pids = append(pids, pid)
				break
			}
		}
	}
	return pids
}

// procComm is a process's program name, or its PID when that can't be read.
func procComm(proc string, pid int) string {
	b, err := os.ReadFile(filepath.Join(proc, strconv.Itoa(pid), "comm"))
	if name := strings.TrimSpace(string(b)); err == nil && name != "" {
		return name
	}
	return "process " + strconv.Itoa(pid)
}

// procUID is the user a process runs as.
func procUID(proc string, pid int) (int, bool) {
	b, err := os.ReadFile(filepath.Join(proc, strconv.Itoa(pid), "status"))
	if err != nil {
		return 0, false
	}
	for _, line := range strings.Split(string(b), "\n") {
		if rest, ok := strings.CutPrefix(line, "Uid:"); ok {
			f := strings.Fields(rest)
			if len(f) == 0 {
				return 0, false
			}
			uid, err := strconv.Atoi(f[0])
			return uid, err == nil
		}
	}
	return 0, false
}
