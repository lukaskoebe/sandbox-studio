package oomkill

import (
	"context"
	"fmt"
	"os/exec"
	"time"
)

// journalTimeout bounds one look into the journal.
const journalTimeout = 3 * time.Second

// Killed reports whether earlyoom or the kernel ended the VM vm since then, by the system's
// journal, which users in the adm, wheel or systemd-journal group may read. _COMM and
// _TRANSPORT are fields journald sets itself: another program can't claim them.
func Killed(ctx context.Context, vm string, since time.Time) bool {
	ctx, cancel := context.WithTimeout(ctx, journalTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "journalctl", "--no-pager", "-q", "-o", "cat",
		fmt.Sprintf("--since=@%d", since.Unix()), "_COMM=earlyoom", "+", "_TRANSPORT=kernel").Output()
	return err == nil && names(string(out), vm)
}
