//go:build !e2e

package main

import "github.com/lukaskoebe/sandbox-studio/internal/remote"

// remoteHooks leaves remote access on the host's own interfaces, names and resolver.
func remoteHooks(*remote.Server) {}
