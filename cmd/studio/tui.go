package main

import (
	"context"
	"errors"
	"os"

	"golang.org/x/term"

	"github.com/lukaskoebe/sandbox-studio/internal/tui"
)

// runTUI is `studio tui`: the terminal client of the running Studio, reached on its loopback
// address the way `login-url` reaches it (docs/tui.md), or of another computer's Studio this
// one paired with, when remote names it.
func runTUI(ctx context.Context, addr, remote string) error {
	if !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd())) {
		return errors.New("studio tui needs an interactive terminal")
	}
	if remote != "" {
		client, err := connectRemote(ctx, remote)
		if err != nil {
			return err
		}
		return tui.Run(ctx, tui.Options{Client: client})
	}
	control, err := controlCredential(ctx)
	if err != nil {
		return err
	}
	return tui.Run(ctx, tui.Options{Addr: addr, Control: control})
}

// connectCLI signs the command line in to the Studio at addr as the local owner, as the TUI does,
// or to another computer's Studio as its paired device, when remote names it.
func connectCLI(ctx context.Context, addr, remote string) (*tui.Client, error) {
	if remote != "" {
		return connectRemote(ctx, remote)
	}
	control, err := controlCredential(ctx)
	if err != nil {
		return nil, err
	}
	return tui.Connect(ctx, addr, control)
}
