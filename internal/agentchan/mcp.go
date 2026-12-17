package agentchan

import (
	"bufio"
	"bytes"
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

// PutMCPFile writes a file for an MCP server's tools into broker VM id, in the folder dir of
// agentproto.MCPFilesDir. One of that name there is written again, which renews the folder's age.
func (h *Hub) PutMCPFile(ctx context.Context, id, dir, name string, data []byte) error {
	_, err := h.upload(ctx, id, agentproto.KindMCPFile, agentproto.UploadRequest{Dir: dir, Name: name, Size: int64(len(data)), CreateDir: true, Conflict: agentproto.ConflictReplace}, bytes.NewReader(data))
	return err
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

// SetCompanions has broker VM id run exactly req's companions (agentproto.KindMCPCompanions),
// and returns how they stand.
func (h *Hub) SetCompanions(ctx context.Context, id string, req agentproto.MCPCompanions) (agentproto.MCPCompanionStates, error) {
	var out agentproto.MCPCompanionStates
	err := h.requestLimit(ctx, id, agentproto.Header{Kind: agentproto.KindMCPCompanions}, req, &out, 1<<20)
	return out, err
}

// RestartCompanion starts a companion in broker VM id again at once.
func (h *Hub) RestartCompanion(ctx context.Context, id string, ref agentproto.MCPCompanionRef) error {
	var out struct{}
	return h.requestLimit(ctx, id, agentproto.Header{Kind: agentproto.KindMCPCompanionRestart}, ref, &out, 4096)
}

// CompanionLog returns the tail of a companion's output in broker VM id, as plain text.
func (h *Hub) CompanionLog(ctx context.Context, id string, ref agentproto.MCPCompanionRef) (string, error) {
	var out agentproto.MCPCompanionLog
	err := h.requestLimit(ctx, id, agentproto.Header{Kind: agentproto.KindMCPCompanionLog}, ref, &out, 1<<20)
	return out.Output, err
}

// WatchCompanions calls each with how the companions of server in broker VM id stand: at once,
// then on each change, until ctx ends or the VM stops.
func (h *Hub) WatchCompanions(ctx context.Context, id, server string, each func(agentproto.MCPCompanionStates)) error {
	st, err := h.open(ctx, id, agentproto.Header{Kind: agentproto.KindMCPCompanionWatch})
	if err != nil {
		return err
	}
	defer st.Close()
	stop := context.AfterFunc(ctx, func() { st.Close() })
	defer stop()
	if err := agentproto.WriteJSONLine(st, agentproto.MCPCompanionRef{Server: server}); err != nil {
		return err
	}
	br := bufio.NewReader(st)
	for {
		var line json.RawMessage
		if err := agentproto.ReadJSONLineLimit(br, &line, 1<<20); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		var e agentproto.Error
		if json.Unmarshal(line, &e) == nil && e.Error != "" {
			return errors.New(e.Error)
		}
		var out agentproto.MCPCompanionStates
		if err := json.Unmarshal(line, &out); err != nil {
			return err
		}
		each(out)
	}
}

// OpenCompanionTerminal attaches to a companion's terminal in broker VM id: its program's
// screen, never a shell (agentproto.KindMCPCompanionTerm).
func (h *Hub) OpenCompanionTerminal(ctx context.Context, id string, ref agentproto.MCPCompanionRef, cols, rows uint16) (*PTY, error) {
	st, err := h.open(ctx, id, agentproto.Header{Kind: agentproto.KindMCPCompanionTerm, Cols: cols, Rows: rows})
	if err != nil {
		return nil, err
	}
	if err := agentproto.WriteJSONLine(st, ref); err != nil {
		st.Close()
		return nil, err
	}
	return &PTY{st: st, exit: make(chan string, 1)}, nil
}
