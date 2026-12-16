package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/lukaskoebe/sandbox-studio/internal/agentchan"
	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// Files for a server's tools (docs/mcp.md#files). A local server runs in a VM of its own, where
// a path of the agent's computer names nothing: `studio mcp put` copies the file there and
// answers its path. The path has the content's hash and nothing writes it again, so what a card
// names is what the user allows.

// CallFile is a file a call's arguments name, on its card.
type CallFile struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	Source string `json:"source" doc:"The file on the computer it was copied from, which may have changed since"`
	Path   string `json:"path" doc:"The copy on the server's machine, as the arguments name it"`
}

// agentInstructions are what a harness tells its agent about a local server.
func (s *Service) agentInstructions(sb store.Sandbox, slug string) string {
	m, err := s.assigned(context.Background(), sb, slug)
	if err != nil || !IsPackage(m) {
		return ""
	}
	return fmt.Sprintf("This server runs on a machine of its own, which has none of your files. For a tool that takes a file's path, as for an attachment, "+
		"run `studio mcp put %s <file>` and give the tool the path it prints.", slug)
}

// putFile is mcp_put.
func (s *Service) putFile(ctx context.Context, sb store.Sandbox, params json.RawMessage) (any, error) {
	var in struct {
		Server string `json:"server"`
		Path   string `json:"path"`
	}
	if err := json.Unmarshal(params, &in); err != nil {
		return nil, integrations.ToolError("invalid arguments: %v", err)
	}
	m, err := s.assigned(ctx, sb, strings.TrimSpace(in.Server))
	if err != nil {
		return nil, toolErr(err)
	}
	if err := usable(m); err != nil {
		return nil, toolErr(err)
	}
	if !IsPackage(m) {
		return nil, integrations.ToolError("%s runs at its provider, not on a machine of Studio's, so no file can be copied to it: its tools take a file's content or a link, if they take files", m.Slug)
	}
	if s.Brokers == nil || s.Guest == nil {
		return nil, errNoBrokers
	}
	if !path.IsAbs(in.Path) {
		return nil, integrations.ToolError("give the file's absolute path, not %q", in.Path)
	}
	in.Path = path.Clean(in.Path)
	name := path.Base(in.Path)
	if name == "/" || len(name) > agentproto.MaxUploadName || !utf8.ValidString(name) || strings.ContainsFunc(name, hidden) {
		return nil, integrations.ToolError("%q is no name for a file the user is shown: rename it", name)
	}
	data, err := s.readGuestFile(ctx, sb.ID, in.Path)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	dir := hex.EncodeToString(sum[:16])
	broker, err := s.broker(ctx, m)
	if err != nil {
		return nil, integrations.ToolError("the machine %s runs on didn't start: %v", m.Slug, err)
	}
	var taken agentchan.NameTakenError
	if err := s.Guest.PutMCPFile(ctx, broker.ID, dir, name, data); err != nil && !errors.As(err, &taken) { // taken: it's there already
		if strings.Contains(err.Error(), "unknown stream kind") {
			return nil, integrations.ToolError("the machine %s runs on is of an earlier Studio: ask the user to choose Stop now on the server's page, and try again", m.Slug)
		}
		return nil, integrations.ToolError("the file couldn't be copied to %s: %v", m.Slug, err)
	}
	f := store.MCPFile{MCPID: m.ID, SandboxID: sb.ID, Path: path.Join(agentproto.MCPFilesDir, dir, name), Name: name, Size: int64(len(data)), Source: in.Path, CreatedAt: s.now()}
	if err := s.Store.PutMCPFile(ctx, f); err != nil {
		return nil, err
	}
	return CallFile{Name: f.Name, Size: f.Size, Source: f.Source, Path: f.Path}, nil
}

// hidden are the characters that would have a name read as another on the card.
func hidden(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) }

// readGuestFile reads a file of a computer whole, at most MaxMCPFile.
func (s *Service) readGuestFile(ctx context.Context, sandboxID, p string) ([]byte, error) {
	var data []byte
	for {
		r, err := s.Guest.Files(ctx, sandboxID, agentproto.FilesRequest{Op: agentproto.FilesReadRange, Root: agentproto.FilesRootFS, Path: strings.TrimPrefix(p, "/"),
			Offset: int64(len(data)), Limit: agentproto.MaxRangeBytes})
		switch {
		case err != nil:
			return nil, integrations.ToolError("%s couldn't be read: %v", p, err)
		case r.Unreadable:
			return nil, integrations.ToolError("%s can't be read by your account", p)
		case r.Size > agentproto.MaxMCPFile:
			return nil, integrations.ToolError("%s is %s; a file for an MCP server is at most %d MiB", p, agentproto.FormatBytes(r.Size), agentproto.MaxMCPFile>>20)
		}
		data = append(data, r.Data...)
		if int64(len(data)) >= r.Size {
			return data[:r.Size], nil
		}
		if len(r.Data) == 0 {
			return nil, integrations.ToolError("%s changed while it was read: try again", p)
		}
	}
}

// callFiles are the copies sb's agent made for m that args name, in their order there.
func (s *Service) callFiles(ctx context.Context, m store.MCPServer, sb store.Sandbox, args json.RawMessage) []CallFile {
	if !IsPackage(m) || !strings.Contains(string(args), agentproto.MCPFilesDir+"/") {
		return nil
	}
	list, err := s.Store.MCPFiles(ctx, m.ID, sb.ID)
	if err != nil {
		s.log().Warn("reading the files a call names", "mcp", m.Slug, "err", err)
		return nil
	}
	var v any
	if json.Unmarshal(args, &v) != nil {
		return nil
	}
	var out []CallFile
	var walk func(v any)
	walk = func(v any) {
		switch v := v.(type) {
		case string:
			for _, f := range list {
				// A tool may take a file: URL, or several paths in one string.
				if strings.Contains(v, f.Path) && !slices.ContainsFunc(out, func(c CallFile) bool { return c.Path == f.Path }) {
					out = append(out, CallFile{Name: f.Name, Size: f.Size, Source: f.Source, Path: f.Path})
				}
			}
		case []any:
			for _, e := range v {
				walk(e)
			}
		case map[string]any:
			for _, e := range v {
				walk(e)
			}
		}
	}
	walk(v)
	return out
}

// ErrNoCallFile is a file that isn't on the call's card.
var ErrNoCallFile = errors.New("the call names no such file")

// CallFileReader starts the server's VM and reads file n of an mcp.call card from it: the copy
// the call sends, which the user looks at before they allow it.
func (s *Service) CallFileReader(ctx context.Context, envID, approvalID string, n int) (CallFile, func(offset int64) (agentproto.FilesReply, error), error) {
	a, err := s.Store.Approval(ctx, envID, approvalID)
	if err != nil {
		return CallFile{}, nil, err
	}
	var p CallPayload
	if a.Kind != KindCall || json.Unmarshal(a.Payload, &p) != nil || n < 0 || n >= len(p.Files) {
		return CallFile{}, nil, ErrNoCallFile
	}
	m, err := s.Store.MCPServer(ctx, envID, p.MCPID)
	if err != nil {
		return CallFile{}, nil, err
	}
	if s.Brokers == nil || s.Guest == nil {
		return CallFile{}, nil, errNoBrokers
	}
	broker, err := s.broker(ctx, m)
	if err != nil {
		return CallFile{}, nil, err
	}
	f := p.Files[n]
	return f, func(offset int64) (agentproto.FilesReply, error) {
		return s.Guest.Files(ctx, broker.ID, agentproto.FilesRequest{Op: agentproto.FilesReadRange, Root: agentproto.FilesRootFS, Path: strings.TrimPrefix(f.Path, "/"),
			Offset: offset, Limit: agentproto.MaxRangeBytes})
	}, nil
}
