package hostsleep

import (
	"time"

	"golang.org/x/sys/unix"
)

// systemClock reads CLOCK_MONOTONIC_RAW (mach_continuous_time), which counts sleep, against
// CLOCK_UPTIME_RAW (mach_absolute_time), which doesn't. Their difference is the time asleep
// since boot.
func systemClock() Reading {
	var cont, up unix.Timespec
	if unix.ClockGettime(unix.CLOCK_MONOTONIC_RAW, &cont) != nil || unix.ClockGettime(unix.CLOCK_UPTIME_RAW, &up) != nil {
		return fallback.read()
	}
	return Reading{Wall: time.Now(), Asleep: time.Duration(cont.Nano() - up.Nano())}
}
