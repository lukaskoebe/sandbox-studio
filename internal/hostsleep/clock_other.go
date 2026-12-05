//go:build !linux && !darwin && !windows

package hostsleep

func systemClock() Reading { return fallback.read() }
