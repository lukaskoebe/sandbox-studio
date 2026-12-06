package main

import (
	"log/slog"

	"github.com/lukaskoebe/sandbox-studio/internal/events"
	"github.com/lukaskoebe/sandbox-studio/internal/remote"
	"github.com/lukaskoebe/sandbox-studio/internal/secrets"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// newRemote builds remote access (docs/design/remote-access.md). It is off until the owner ticks a
// network in Settings → Remote access, and off for the run with -remote=off. Its default port
// is -addr's port + 3; Studio's other ports are refused.
func newRemote(st *store.Store, vault *secrets.Vault, bus *events.Bus, log *slog.Logger, addr string, off bool) *remote.Server {
	var reserved []int // Studio's own: -addr's, the gateway's and the registry's
	if p := remotePort(addr); p > 0 {
		reserved = []int{p - 3, p - 2, p - 1}
	}
	s := remote.New(st, vault, bus, log.With("component", "remote"))
	s.DefaultPort, s.Reserved, s.Off = remotePort(addr), reserved, off
	remoteHooks(s)
	return s
}
