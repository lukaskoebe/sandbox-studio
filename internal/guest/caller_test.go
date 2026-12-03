//go:build linux

package guest

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestChatOfProcess(t *testing.T) {
	leaders := map[int]string{100: "a", 700: "b"}
	procs := map[int]family{
		150: {ppid: 100, pgrp: 100, session: 100},
		200: {ppid: 150, pgrp: 200, session: 200}, // started a session of its own: its parent tells
		400: {ppid: 1, pgrp: 400, session: 100},   // reparented, still in the agent's session
		450: {ppid: 1, pgrp: 700, session: 9},     // reparented, in the agent's process group
		500: {ppid: 1, pgrp: 500, session: 500},   // a daemon of its own
		600: {ppid: 601, pgrp: 600, session: 600}, // a loop, which /proc can't hold, ends
		601: {ppid: 600, pgrp: 601, session: 601},
	}
	read := func(pid int) (family, bool) { f, ok := procs[pid]; return f, ok }
	for pid, want := range map[int]string{100: "a", 150: "a", 200: "a", 400: "a", 450: "b", 500: "", 600: "", 999: "", 0: ""} {
		if got := chatOfProcess(pid, leaders, read); got != want {
			t.Errorf("pid %d: %q; want %q", pid, got, want)
		}
	}
}

// TestCallerChatHelper is a process an agent starts in TestCallerChat: it connects to the
// socket and says which chat it was started for.
func TestCallerChatHelper(t *testing.T) {
	path := os.Getenv("GUEST_TEST_DIAL")
	if path == "" {
		t.Skip("started by TestCallerChat")
	}
	c, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintln(c, os.Getenv("GUEST_TEST_CHAT"))
	_, _ = io.Copy(io.Discard, c)
}

// A call names the chat whose agent made it, from its own process or one that outlived its
// parent, and no chat from a process of no agent's.
func TestCallerChat(t *testing.T) {
	var a Agent
	sock := filepath.Join(t.TempDir(), "call.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	helper := func(chat string) string {
		return fmt.Sprintf("GUEST_TEST_DIAL=%s GUEST_TEST_CHAT=%s %s -test.run='^TestCallerChatHelper$'", sock, chat, os.Args[0])
	}
	// c1's helper is its agent's child; c2's is left behind by a subshell that exited.
	for chat, script := range map[string]string{
		"c1": helper("c1") + " & read line",
		"c2": "(" + helper("c2") + " &); read line",
	} {
		host, _, done, _ := startACP(t, &a.acp, chat, script)
		t.Cleanup(func() { host.Close(); <-done })
	}
	if err := ln.(*net.UnixListener).SetDeadline(time.Now().Add(30 * time.Second)); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		c, err := ln.Accept()
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		want, err := bufio.NewReader(c).ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if got := a.callerChat(c); got+"\n" != want {
			t.Errorf("call from %q's helper named chat %q", want, got)
		}
	}
	// The test itself runs no agent's process.
	go func() {
		if c, err := net.Dial("unix", sock); err == nil {
			defer c.Close()
			_, _ = io.Copy(io.Discard, c)
		}
	}()
	c, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if got := a.callerChat(c); got != "" {
		t.Errorf("the test's own call named chat %q", got)
	}
}
