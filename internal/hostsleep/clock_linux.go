package hostsleep

import (
	"time"

	"golang.org/x/sys/unix"
)

// systemClock reads CLOCK_BOOTTIME, which counts a suspend, against CLOCK_MONOTONIC, which
// doesn't. Their difference is the time asleep since boot.
func systemClock() Reading {
	var boot, mono unix.Timespec
	if unix.ClockGettime(unix.CLOCK_BOOTTIME, &boot) != nil || unix.ClockGettime(unix.CLOCK_MONOTONIC, &mono) != nil {
		return fallback.read()
	}
	return Reading{Wall: time.Now(), Asleep: time.Duration(boot.Nano() - mono.Nano())}
}
