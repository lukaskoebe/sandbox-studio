//go:build linux

package guest

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestStopPortHelper is the program the tests stop: it listens on a loopback port, prints it,
// and waits. STOP_PORT_HELPER=stubborn ignores SIGTERM.
func TestStopPortHelper(t *testing.T) {
	mode := os.Getenv("STOP_PORT_HELPER")
	if mode == "" {
		t.Skip("run by the other tests")
	}
	if mode == "stubborn" {
		signal.Ignore(syscall.SIGTERM)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	fmt.Println(l.Addr().(*net.TCPAddr).Port)
	time.Sleep(time.Minute)
}

// listener starts TestStopPortHelper in a process of its own and returns it and its port.
func listener(t *testing.T, mode string) (*exec.Cmd, int) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestStopPortHelper$")
	cmd.Env = append(os.Environ(), "STOP_PORT_HELPER="+mode)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil {
		t.Fatalf("helper printed %q", line)
	}
	return cmd, port
}

func exitSignal(t *testing.T, cmd *exec.Cmd) syscall.Signal {
	t.Helper()
	err := cmd.Wait()
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		t.Fatalf("helper exited with %v, want a signal", err)
	}
	return exit.Sys().(syscall.WaitStatus).Signal()
}

func TestStopListenersStopsTheProgramOnThePort(t *testing.T) {
	cmd, port := listener(t, "polite")
	names, err := stopListeners("/proc", port, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if want := procName(os.Args[0]); len(names) != 1 || names[0] != want {
		t.Errorf("stopped %q, want [%s]", names, want)
	}
	if sig := exitSignal(t, cmd); sig != syscall.SIGTERM {
		t.Errorf("helper ended by %v, want SIGTERM", sig)
	}
	if left := listenInodes("/proc", port); len(left) != 0 {
		t.Errorf("port %d still listens: %v", port, left)
	}
}

func TestStopListenersKillsAProgramThatKeepsListening(t *testing.T) {
	cmd, port := listener(t, "stubborn")
	if _, err := stopListeners("/proc", port, 200*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if sig := exitSignal(t, cmd); sig != syscall.SIGKILL {
		t.Errorf("helper ended by %v, want SIGKILL", sig)
	}
}

func TestStopListenersStopsNothingWithoutAListener(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	for _, p := range []int{port, 0, 70000} {
		if _, err := stopListeners("/proc", p, time.Second); err == nil {
			t.Errorf("stopListeners(%d) = nil, want an error", p)
		}
	}
}

// A program run as root, such as Docker's proxy, stays: a fake /proc says root holds 8080.
func TestStopListenersLeavesRootsPrograms(t *testing.T) {
	proc := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(proc, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(proc, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	header := "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n"
	write("net/tcp", header+"   0: 00000000:1F90 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 4242 1 0000000000000000 100 0 0 10 0\n")
	write("net/tcp6", header)
	// A PID that can't be a real process here, so nothing could be signalled by mistake.
	pid := "999999999"
	write(pid+"/comm", "docker-proxy\n")
	write(pid+"/status", "Name:\tdocker-proxy\nUid:\t0\t0\t0\t0\n")
	if err := os.MkdirAll(filepath.Join(proc, pid, "fd"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("socket:[4242]", filepath.Join(proc, pid, "fd", "3")); err != nil {
		t.Fatal(err)
	}

	_, err := stopListeners(proc, 8080, time.Second)
	if err == nil || !strings.Contains(err.Error(), "docker-proxy holds port 8080 and runs as root") {
		t.Fatalf("stopListeners = %v, want docker-proxy left alone", err)
	}
}

// procName is the name the kernel gives a program: its file's name, cut to 15 bytes.
func procName(path string) string {
	name := filepath.Base(path)
	if len(name) > 15 {
		name = name[:15]
	}
	return name
}
