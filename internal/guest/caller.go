//go:build linux

package guest

import (
	"errors"
	"maps"
	"net"
	"strconv"

	"golang.org/x/sys/unix"
)

// callerChat is the chat whose agent made the call on c, or "" when no chat's did: a terminal,
// a service, or a daemon that left its agent's session. The caller's PID comes from the
// kernel (SO_PEERCRED), so nothing it sends can claim another chat. Each agent leads a
// session and process group of its own (command's Setsid), which the tools it runs stay in
// even when their parent exits; a tool that started a session of its own is still found
// through its ancestors while they run.
func (a *Agent) callerChat(c net.Conn) string {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return ""
	}
	leaders := a.acp.leaders()
	if len(leaders) == 0 {
		return ""
	}
	return chatOfProcess(peerPID(uc), leaders, readFamily)
}

// peerPID is the PID of the process at the other end of c, 0 if it can't be told.
func peerPID(c *net.UnixConn) int {
	raw, err := c.SyscallConn()
	if err != nil {
		return 0
	}
	var cred *unix.Ucred
	if err := raw.Control(func(fd uintptr) {
		cred, err = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil || cred == nil {
		return 0
	}
	return int(cred.Pid)
}

// family is what callerChat reads of a process: its parent, process group and session.
type family struct{ ppid, pgrp, session int }

// readFamily reads a process's family from /proc.
func readFamily(pid int) (family, bool) {
	f, ok := procStat("/proc", pid) // state ppid pgrp session …
	if !ok {
		return family{}, false
	}
	var fam family
	var errs [3]error
	fam.ppid, errs[0] = strconv.Atoi(f[1])
	fam.pgrp, errs[1] = strconv.Atoi(f[2])
	fam.session, errs[2] = strconv.Atoi(f[3])
	return fam, errors.Join(errs[:]...) == nil
}

// maxAncestors bounds the walk up a caller's parents.
const maxAncestors = 64

// chatOfProcess walks from pid up its parents to the first process that is an agent, or is
// in an agent's session or process group, and returns that agent's chat.
func chatOfProcess(pid int, leaders map[int]string, family func(int) (family, bool)) string {
	for range maxAncestors {
		if pid <= 1 {
			return ""
		}
		if chat, ok := leaders[pid]; ok {
			return chat
		}
		st, ok := family(pid)
		if !ok {
			return ""
		}
		if chat, ok := leaders[st.session]; ok {
			return chat
		}
		if chat, ok := leaders[st.pgrp]; ok {
			return chat
		}
		pid = st.ppid
	}
	return ""
}

// callerMCP is the MCP server process that made the call on c in a broker VM, as
// "server/computer", or "" when none did; a companion's program is "server/companion:<name>".
// Each process leads a session of its own, as an agent does, so it is found the same way.
func (a *Agent) callerMCP(c net.Conn) string {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return ""
	}
	leaders := a.mcp.leaders()
	maps.Copy(leaders, a.companions().leaders())
	if len(leaders) == 0 {
		return ""
	}
	return chatOfProcess(peerPID(uc), leaders, readFamily)
}
