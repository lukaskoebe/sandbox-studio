package doctor

import (
	"errors"
	"strings"
	"testing"
)

func TestOOMKillers(t *testing.T) {
	desktop := `^(gnome-shell|Xwayland|systemd|sshd|studio)$`
	for _, tc := range []struct {
		name    string
		killers []OOMKiller
		mem     MemInfo
		status  Status
		msg     []string
		fix     []string
	}{
		{name: "none", status: OK, msg: []string{"No out-of-memory killer"}},
		{name: "earlyoom that ends the VMs first", killers: []OOMKiller{{Name: "earlyoom", Args: []string{"-m", "10", "--avoid", desktop, "--prefer", "^(chrome)$"}}},
			status: Warn, msg: []string{"would end a computer first", `"libkrun VM"`, "nor its --avoid pattern names them"},
			fix: []string{`--ignore '^(libkrun VM)$'`, "/etc/default/earlyoom", "older than 1.8", `--avoid '^(gnome-shell|Xwayland|systemd|sshd|studio|libkrun VM)$' makes it less likely`, "oom_score_adj"}},
		{name: "earlyoom without patterns", killers: []OOMKiller{{Name: "earlyoom", Args: []string{"-m", "5"}}},
			status: Warn, msg: []string{"has no --ignore or --avoid pattern"}, fix: []string{`--ignore '^(libkrun VM)$'`}},
		{name: "earlyoom that avoids them", killers: []OOMKiller{{Name: "earlyoom", Args: []string{"--avoid=^(sshd|libkrun VM)$"}}},
			status: OK, msg: []string{"less likely to end", "may still go first"}, fix: []string{`--ignore '^(libkrun VM)$'`}},
		{name: "earlyoom that ignores them", killers: []OOMKiller{{Name: "earlyoom", Args: []string{"--ignore", "^(sshd|libkrun VM)$"}}},
			status: OK, msg: []string{"never ends the computers' VMs"}},
		{name: "earlyoom that prefers them", killers: []OOMKiller{{Name: "earlyoom", Args: []string{"--prefer", "^libkrun", "--ignore", "^(sshd)$"}}},
			status: Warn, msg: []string{"prefers to end"}, fix: []string{"--prefer", `--ignore '^(sshd|libkrun VM)$'`}},
		{name: "systemd-oomd", killers: []OOMKiller{{Name: "systemd-oomd"}}, status: OK, msg: []string{"systemd-oomd runs", "journalctl -u systemd-oomd"}},
		{name: "swap pressure", mem: MemInfo{Total: 14 << 30, Available: 2 << 30, SwapTotal: 1 << 30, SwapFree: 100 << 20},
			status: Warn, msg: []string{"Memory has run short: 90% of 1.0 GB of swap"}, fix: []string{"fewer computers"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := Probes{OOMKillers: func() ([]OOMKiller, error) { return tc.killers, nil }, MemInfo: func() (MemInfo, error) { return tc.mem, nil }}
			c := checkOOM(p)
			if c.Status != tc.status {
				t.Errorf("status %s: %s / %s", c.Status, c.Message, c.Fix)
			}
			for _, want := range tc.msg {
				if !strings.Contains(c.Message, want) {
					t.Errorf("message lacks %q: %s", want, c.Message)
				}
			}
			for _, want := range tc.fix {
				if !strings.Contains(c.Fix, want) {
					t.Errorf("fix lacks %q: %s", want, c.Fix)
				}
			}
		})
	}
	c := checkOOM(Probes{OOMKillers: func() ([]OOMKiller, error) { return nil, errors.New("no /proc") }})
	if c.Status != Warn || !strings.Contains(c.Message, "no /proc") {
		t.Errorf("unknown: %+v", c)
	}
}
