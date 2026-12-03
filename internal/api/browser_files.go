package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"

	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/agentchan"
	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/browser"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// maxComputerFiles is how many files of a computer one request gives a page, as many as the
// live view passes on in one answer.
const maxComputerFiles = 32

// ComputerFilesInput names files of a computer for a page of the teammate's browser.
type ComputerFilesInput struct {
	Session   string         `json:"session,omitempty" maxLength:"32" doc:"An ephemeral session's ID; empty for the persistent profile"`
	SandboxID string         `json:"sandboxId" minLength:"1" doc:"The computer the files are on"`
	Files     []ComputerFile `json:"files" minItems:"1" maxItems:"32"`
}

// ComputerFile is one file of a computer, as Files names it.
type ComputerFile struct {
	Path string `json:"path" minLength:"1" maxLength:"4096" doc:"The file's path: relative to /workspace, to /tmp with root tmp, or to / with root fs"`
	Root string `json:"root,omitempty" enum:"tmp,fs" doc:"The folder path is in; none for /workspace"`
}

// ComputerFilesOutput is where the files went in the browser's VM.
type ComputerFilesOutput struct {
	Paths []string `json:"paths" doc:"The files' paths in the browser's VM, in the order asked, for the live view to give the page"`
}

func (s *Server) registerBrowserComputerFiles(api huma.API) {
	type in struct {
		Env      string `path:"env" doc:"Environment ID"`
		Teammate string `path:"teammate" doc:"Teammate ID"`
		Body     ComputerFilesInput
	}
	huma.Register(api, huma.Operation{
		OperationID: "giveBrowserComputerFiles", Method: http.MethodPost,
		Path: "/api/environments/{env}/teammates/{teammate}/browser/files/from-computer", Tags: []string{"browser"},
		DefaultStatus: http.StatusCreated,
		Description: "Copies files of a computer into " + agentproto.PasteDir + " of the teammate's browser VM, for the live view to give a page " +
			"that asks for files, as POST …/browser/files does for a file of the user's (docs/browser.md#files-from-your-computer). " +
			"The files go from the computer to the browser's VM through Studio, as bytes, and never through the user's device. " +
			"The user must be driving the session (409 otherwise). " +
			fmt.Sprintf("A file is at most %d MiB.", agentproto.MaxPasteBytes>>20),
	}, func(ctx context.Context, in *in) (*struct{ Body ComputerFilesOutput }, error) {
		if s.Browser == nil {
			return nil, huma.Error503ServiceUnavailable("the browser broker is not running")
		}
		ctx, cancel := context.WithTimeout(ctx, uploadTimeout)
		defer cancel()
		out := ComputerFilesOutput{Paths: []string{}}
		for _, f := range in.Body.Files[:min(len(in.Body.Files), maxComputerFiles)] {
			p, err := s.giveComputerFile(ctx, in.Env, in.Teammate, in.Body.Session, in.Body.SandboxID, f)
			if err != nil {
				return nil, err
			}
			out.Paths = append(out.Paths, p)
		}
		return &struct{ Body ComputerFilesOutput }{out}, nil
	})
}

// giveComputerFile copies one file of a computer into the browser's VM, a range at a time,
// and returns its path there.
func (s *Server) giveComputerFile(ctx context.Context, envID, teammateID, session, sandboxID string, f ComputerFile) (string, error) {
	read := func(offset int64) (agentproto.FilesReply, error) {
		return s.workspaceFiles(ctx, envID, sandboxID, agentproto.FilesRequest{Op: agentproto.FilesReadRange, Path: f.Path,
			Root: filesRoot(f.Root), Offset: offset, Limit: agentproto.MaxRangeBytes})
	}
	first, err := read(0)
	switch {
	case err != nil:
		return "", olderGuest(err, "give its files to a page")
	case first.Unreadable:
		return "", huma.Error403Forbidden("the computer's agent user can't read " + f.Path)
	case first.Size > agentproto.MaxPasteBytes:
		return "", huma.NewError(http.StatusRequestEntityTooLarge, fmt.Sprintf("%s is %s; a file for a page is at most %d MiB",
			path.Base(f.Path), agentproto.FormatBytes(first.Size), agentproto.MaxPasteBytes>>20))
	}
	body := &rangeReader{read: read, size: first.Size, buf: first.Data}
	p, err := s.Browser.PasteFile(ctx, envID, teammateID, session, path.Base(f.Path), first.Size, body)
	var taken agentchan.NameTakenError
	switch {
	case err == nil:
		return p, nil
	case body.err != nil:
		// The computer's side failed, or the file shrank, while it was copied.
		return "", fmt.Errorf("reading %s: %w", f.Path, body.err)
	case errors.As(err, &taken):
		return "", huma.Error409Conflict(err.Error())
	case errors.Is(err, agentchan.ErrNotConnected), errors.Is(err, store.ErrNotFound), ctx.Err() != nil:
		return "", apiError(err)
	case errors.Is(err, browser.ErrFilesNeedTakeover), errors.Is(err, browser.ErrNoSession), errors.Is(err, browser.ErrNotLive):
		return "", s.browserError(err)
	}
	// The guest's refusal: a name that isn't one file name.
	return "", huma.Error422UnprocessableEntity(err.Error())
}

// rangeReader reads a file of a computer a range at a time, as large as it was at the start: a
// file that grows is cut there, and one that shrinks fails the read.
type rangeReader struct {
	read      func(offset int64) (agentproto.FilesReply, error)
	size, off int64
	buf       []byte
	err       error
}

func (r *rangeReader) Read(p []byte) (int, error) {
	if r.off >= r.size {
		return 0, io.EOF
	}
	if r.err != nil {
		return 0, r.err
	}
	if len(r.buf) == 0 {
		reply, err := r.read(r.off)
		switch {
		case err != nil:
			r.err = err
			return 0, err
		case len(reply.Data) == 0:
			r.err = io.ErrUnexpectedEOF
			return 0, r.err
		}
		r.buf = reply.Data
	}
	n := copy(p, r.buf[:min(int64(len(r.buf)), r.size-r.off)])
	r.buf = r.buf[n:]
	r.off += int64(n)
	if r.off >= r.size {
		r.buf = nil
	}
	return n, nil
}
