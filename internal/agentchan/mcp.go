package agentchan

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// InstallMCP installs an MCP server's package in broker VM id. A failed install is a reply
// with Failure set and the log, not an error; the error is for the channel.
func (h *Hub) InstallMCP(ctx context.Context, id string, req agentproto.MCPInstall) (agentproto.MCPInstalled, error) {
	var out agentproto.MCPInstalled
	err := h.requestLimit(ctx, id, agentproto.Header{Kind: agentproto.KindMCPInstall}, req, &out, 1<<20)
	return out, err
}

// MCPLog returns the tail of each process log of an MCP server in broker VM id.
func (h *Hub) MCPLog(ctx context.Context, id, server string) (agentproto.MCPLog, error) {
	var out agentproto.MCPLog
	err := h.requestLimit(ctx, id, agentproto.Header{Kind: agentproto.KindMCPLog}, agentproto.MCPLogRequest{Server: server}, &out, 1<<20)
	return out, err
}

// ForgetMCP removes an MCP server's sign-in from the home of broker VM id: the files req names,
// or the whole home with req.Reset. No process of the server may run.
func (h *Hub) ForgetMCP(ctx context.Context, id string, req agentproto.MCPForget) error {
	var out struct{}
	return h.requestLimit(ctx, id, agentproto.Header{Kind: agentproto.KindMCPForget}, req, &out, 4096)
}

// ErrMCPFull is OpenMCP's error when the broker runs as many server processes as it takes.
var ErrMCPFull = errors.New("no room for another MCP server process")

// OpenMCP starts an MCP server's process for one computer in broker VM id and returns its
// stdio, as OpenACP does an agent's. A broker that runs agentproto.MaxMCPProcesses already is
// ErrMCPFull.
func (h *Hub) OpenMCP(ctx context.Context, id string, req agentproto.StartMCP) (io.ReadWriteCloser, error) {
	st, err := h.open(ctx, id, agentproto.Header{Kind: agentproto.KindMCP})
	if err != nil {
		return nil, err
	}
	if dl, ok := ctx.Deadline(); ok {
		st.SetDeadline(dl)
	}
	stop := context.AfterFunc(ctx, func() { st.SetDeadline(time.Now()) })
	err = agentproto.WriteJSONLine(st, req)
	var br *bufio.Reader
	var line json.RawMessage
	if err == nil {
		br = bufio.NewReader(st)
		err = agentproto.ReadJSONLineLimit(br, &line, 64<<10)
	}
	stop()
	if err == nil && ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil {
		st.Close()
		return nil, err
	}
	var e agentproto.Error
	if json.Unmarshal(line, &e) == nil && e.Error != "" {
		st.Close()
		if e.Code == agentproto.CodeFull {
			return nil, fmt.Errorf("%w: %s", ErrMCPFull, e.Error)
		}
		return nil, errors.New(e.Error)
	}
	st.SetDeadline(time.Time{})
	return &acpStream{Conn: st, r: br}, nil
}
