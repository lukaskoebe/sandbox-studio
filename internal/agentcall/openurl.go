package agentcall

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// RunOpenURL is `studio-agent open-url <address>`, which an MCP server's process in a broker VM
// runs as xdg-open or $BROWSER (agentproto.MCPOpenBin). There is no browser in the VM: Studio
// asks the user to open the page on a card, and the command returns at once. Like xdg-open it
// prints nothing when it worked; it exits 1, saying why on stderr, when Studio refused.
func RunOpenURL(ctx context.Context, c Caller, args []string, stderr io.Writer) int {
	if len(args) != 1 || strings.TrimSpace(args[0]) == "" {
		fmt.Fprintln(stderr, "usage: studio-agent open-url <address>")
		return 1
	}
	var reply struct {
		Message string `json:"message"`
	}
	if err := c.Call(ctx, agentproto.MCPOpenURLMethod, agentproto.MCPOpenURL{URL: strings.TrimSpace(args[0])}, &reply); err != nil {
		fmt.Fprintf(stderr, "studio-agent: open-url: %v\n", err)
		return 1
	}
	return 0
}
