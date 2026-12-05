package hostsleep

import (
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Go's monotonic clock on Windows is the interrupt time, which counts sleep and hibernation
// (runtime time·now reads KUSER_SHARED_DATA.InterruptTime). QueryUnbiasedInterruptTime is
// the same count without them, so how much more the first advanced than the second since
// Studio started is the time asleep.
var queryUnbiased = windows.NewLazySystemDLL("kernel32.dll").NewProc("QueryUnbiasedInterruptTime")

type unbiasedBase struct {
	mono     time.Time
	unbiased uint64 // in 100 ns
	ok       bool
}

var base = func() unbiasedBase {
	b := unbiasedBase{mono: time.Now()}
	b.unbiased, b.ok = unbiased()
	return b
}()

func unbiased() (uint64, bool) {
	if queryUnbiased.Find() != nil {
		return 0, false
	}
	var t uint64
	r, _, _ := queryUnbiased.Call(uintptr(unsafe.Pointer(&t)))
	return t, r != 0
}

func systemClock() Reading {
	now := time.Now()
	t, ok := unbiased()
	if !base.ok || !ok {
		// Without the count no sleep is noticed: on Windows the fallback's monotonic clock
		// runs on through a sleep too.
		return Reading{Wall: now}
	}
	awake := time.Duration(t-base.unbiased) * 100
	return Reading{Wall: now, Asleep: now.Sub(base.mono) - awake}
}
