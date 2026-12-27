//go:build !linux

package oomkill

import (
	"context"
	"time"
)

// Killed is false: only Linux's journal is known to say it.
func Killed(context.Context, string, time.Time) bool { return false }
