package connected

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// TestOpenSSH goes through the system's own ssh and sshd, with keys and a config of the test's: the
// options are ones ssh knows, the forward to a socket works, and its messages read as expected.
func TestOpenSSH(t *testing.T) {
	const sshd = "/usr/sbin/sshd"
	if _, err := os.Stat(sshd); err != nil || runtime.GOOS != "linux" || os.Getuid() == 0 {
		t.Skip("needs a Linux user and an installed sshd")
	}
	dir := t.TempDir()
	file := func(name, text string, mode os.FileMode) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(text), mode); err != nil {
			t.Fatal(err)
		}
		return p
	}
	for _, k := range []string{"host", "user"} {
		if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", filepath.Join(dir, k)).CombinedOutput(); err != nil {
			t.Fatalf("ssh-keygen: %v %s", err, out)
		}
	}
	pub, _ := os.ReadFile(filepath.Join(dir, "user.pub"))
	keys := file("authorized", string(pub), 0o600)
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(l.Addr().String())
	l.Close()
	conf := file("sshd_config", fmt.Sprintf("ListenAddress 127.0.0.1\nPort %s\nHostKey %s\nAuthorizedKeysFile %s\nStrictModes no\nUsePAM no\nPasswordAuthentication no\nKbdInteractiveAuthentication no\nPidFile none\n",
		port, filepath.Join(dir, "host"), keys), 0o600)
	server := exec.Command(sshd, "-D", "-e", "-f", conf)
	var said tail
	server.Stderr = &said
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Process.Kill(); _ = server.Wait() })
	up := false
	for range 100 {
		if c, err := net.Dial("tcp4", "127.0.0.1:"+port); err == nil {
			c.Close()
			up = true
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !up {
		t.Skipf("sshd doesn't run here: %s", said.String())
	}

	known := filepath.Join(dir, "known")
	client := file("ssh_config", fmt.Sprintf("Host nas\n  HostName 127.0.0.1\n  Port %s\n  IdentityFile %s\n  IdentitiesOnly yes\n  IdentityAgent none\n  UserKnownHostsFile %s\n  GlobalKnownHostsFile none\n",
		port, filepath.Join(dir, "user"), known), 0o600)
	f, n := newFar(t), newNear(t)
	n.SSH, n.SSHArgs = "ssh", []string{"-F", client}
	studio := file("studio", "#!/bin/sh\necho Hello\necho \"http://$2/#studio-login=ticket\"\n", 0o700)
	add := func(program string) error {
		_, err := n.Add(t.Context(), New{Host: "nas", Port: portOf(f), Program: program})
		return err
	}

	var p *Problem
	if err := add(studio); !errors.As(err, &p) || !p.Wait || !strings.Contains(p.Text, "host key yet") {
		t.Fatalf("an unknown host: %v", err)
	}
	hostKey, _ := os.ReadFile(filepath.Join(dir, "host.pub"))
	file("known", "[127.0.0.1]:"+port+" "+string(hostKey), 0o600)
	if err := add(filepath.Join(dir, "none")); !errors.As(err, &p) || !strings.Contains(p.Text, "wasn't found") {
		t.Errorf("no studio command: %v", err)
	}
	if err := add(studio); err != nil {
		t.Fatal(err)
	}
	cookie := n.open("nas")
	if resp, body := n.do("GET", "nas", "/api/things", map[string]string{"Cookie": cookie}); resp.StatusCode != http.StatusOK {
		t.Errorf("through ssh: %d %s", resp.StatusCode, body)
	}

	// The key is taken back: the connection that is up stays, and the next one is refused.
	file("authorized", "", 0o600)
	k, _ := n.conn("nas")
	k.up().stop()
	until(t, func() bool { return k.view().State == StateDown })
	if v, _ := n.Connect(t.Context(), "nas"); !v.Waits || !strings.Contains(v.Problem, "SSH key") {
		t.Errorf("with the key taken back: %+v", v)
	}

}
