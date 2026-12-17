package relay

import (
	"syscall"
	"time"
)

func processCPU() time.Duration {
	p, err := syscall.GetCurrentProcess()
	if err != nil {
		return 0
	}
	var start, end, kernel, user syscall.Filetime
	if syscall.GetProcessTimes(p, &start, &end, &kernel, &user) != nil {
		return 0
	}
	ticks := func(t syscall.Filetime) uint64 { return uint64(t.HighDateTime)<<32 | uint64(t.LowDateTime) }
	return time.Duration(ticks(kernel)+ticks(user)) * 100 * time.Nanosecond
}
