package tui

import (
	"context"
	"os"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
)

// Options are what the terminal UI needs to reach a running Studio.
type Options struct {
	Addr    string // the loopback address of the running Studio, such as 127.0.0.1:7878
	Control string // the control credential of this installation (webauth.ControlToken)
	// Client, when set, is a session opened already, such as a paired device's with another
	// computer's Studio (ConnectRemote); Addr and Control are then unused.
	Client *Client
}

// Run shows the terminal UI until the user quits, then ends its session. It returns an error
// wrapping ErrNotRunning when no Studio answers at opts.Addr.
func Run(ctx context.Context, opts Options) error {
	client := opts.Client
	if client == nil {
		var err error
		if client, err = Connect(ctx, opts.Addr, opts.Control); err != nil {
			return err
		}
	}
	defer client.Close(context.WithoutCancel(ctx))
	addr := opts.Addr
	if opts.Client != nil {
		addr = strings.TrimPrefix(strings.TrimPrefix(client.URL(), "https://"), "http://")
	}
	m := newApp(ctx, client, addr)
	// The program reports the profile again once it runs; reading it here spares the first frame
	// a switch of look.
	m.setLook(lookFor(colorprofile.Detect(os.Stdout, os.Environ()), plainSetting(os.Getenv("STUDIO_TUI")), false))
	_, err := tea.NewProgram(m, tea.WithContext(ctx)).Run()
	return err
}
