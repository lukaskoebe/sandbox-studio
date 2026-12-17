package agentcall

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"unicode"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// RunOpenURL is `studio-agent open-url <address>`, which programs run as xdg-open or a kin of it
// (agentproto.MCPOpenCommands), as there is no browser in the VM. In a terminal of a computer the
// terminal asks the user to open the page (openInTerminal). Everywhere else Studio answers: for
// an MCP server's process in a broker VM it asks the user on a card, and anything else hears that
// nobody sees the page. The command returns at once. Like xdg-open it prints nothing when it
// worked; it exits 1, saying why on stderr, when nobody was asked.
func RunOpenURL(ctx context.Context, c Caller, args []string, stderr io.Writer) int {
	if len(args) != 1 || strings.TrimSpace(args[0]) == "" {
		fmt.Fprintln(stderr, "usage: studio-agent open-url <address>")
		return 1
	}
	address := strings.TrimSpace(args[0])
	if os.Getenv("TMUX") != "" {
		ttys, err := tmuxClients(ctx)
		if err == nil {
			err = openInTerminal(ttys, address)
		}
		if err != nil {
			fmt.Fprintf(stderr, "studio-agent: open-url: %v\n", err)
			return 1
		}
		return 0
	}
	var reply struct {
		Message string `json:"message"`
	}
	if err := c.Call(ctx, agentproto.MCPOpenURLMethod, agentproto.MCPOpenURL{URL: address}, &reply); err != nil {
		fmt.Fprintf(stderr, "studio-agent: open-url: %v\n", err)
		return 1
	}
	return 0
}

// tmuxClients are the terminals that show the tmux session this process runs in: Studio's
// terminals are tmux sessions, and each web terminal on one is a client of it.
func tmuxClients(ctx context.Context) ([]string, error) {
	args := []string{"list-clients", "-F", "#{client_tty}"}
	if pane := os.Getenv("TMUX_PANE"); pane != "" {
		args = append(args, "-t", pane)
	}
	out, err := exec.CommandContext(ctx, "tmux", args...).Output()
	if err != nil {
		return nil, fmt.Errorf("asking tmux who sees this terminal: %w", err)
	}
	return strings.Fields(string(out)), nil
}

// openInTerminal has each of the terminals ttys ask its user to open address, with
// agentproto.OpenURLOSC. It goes around tmux, which would drop a sequence it doesn't know.
// Terminals other than Studio's ignore it too.
func openInTerminal(ttys []string, address string) error {
	u, err := url.Parse(address)
	switch {
	case err != nil:
		return errors.New("the address doesn't parse")
	case (u.Scheme != "http" && u.Scheme != "https") || u.Host == "":
		return errors.New("only http and https pages open")
	case len(address) > agentproto.MaxOpenURL || strings.ContainsFunc(address, unicode.IsControl):
		return errors.New("the address is too long or holds control characters")
	}
	asked := false
	for _, tty := range ttys {
		f, err := os.OpenFile(tty, os.O_WRONLY, 0)
		if err != nil {
			continue
		}
		_, err = fmt.Fprintf(f, "\x1b]%d;open;%s\x07", agentproto.OpenURLOSC, address)
		asked = f.Close() == nil && err == nil || asked
	}
	if !asked {
		return errors.New("nobody has this terminal open to open the page")
	}
	return nil
}
