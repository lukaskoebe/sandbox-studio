package api

import (
	"mime"
	"net/http"
	"path"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// shownImages are the picture types rawFile serves inline: the ones the Files viewer and the
// chat show. Anything else is served as a download.
var shownImages = map[string]bool{"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true}

// registerRawFile adds the streamed download of a sandbox's file. It is a plain handler, so its
// bytes go to the client as the guest hands them over; its documentation is added here.
func (s *Server) registerRawFile(api huma.API, mux *http.ServeMux) {
	mux.HandleFunc("GET /api/environments/{env}/sandboxes/{id}/files/raw", s.rawFile)
	query := func(name, doc string, schema *huma.Schema) *huma.Param {
		return &huma.Param{Name: name, In: "query", Description: doc, Schema: schema}
	}
	api.OpenAPI().AddOperation(&huma.Operation{
		OperationID: "downloadFile", Method: http.MethodGet,
		Path: "/api/environments/{env}/sandboxes/{id}/files/raw", Tags: []string{"chats"},
		Summary: "Download a file of a sandbox",
		Description: "Streams a file of the sandbox's workspace, its /tmp or anywhere on the computer, of any size and type, in parts of 128 KiB. " +
			"A PNG, JPEG, GIF or WebP picture is served inline unless download is set; anything else is an attachment. " +
			"A file that grows while it is sent is cut at the size it had when the download began; one that shrinks ends the response early.",
		Parameters: []*huma.Param{
			{Name: "env", In: "path", Required: true, Description: "Environment ID", Schema: &huma.Schema{Type: "string"}},
			{Name: "id", In: "path", Required: true, Description: "Sandbox ID", Schema: &huma.Schema{Type: "string"}},
			query("path", "Relative to the root", &huma.Schema{Type: "string", MaxLength: new(4096)}),
			query("root", "The folder path is relative to: /workspace (the default), /tmp, or / (fs, the whole computer)",
				&huma.Schema{Type: "string", Enum: []any{"workspace", "tmp", "fs"}}),
			query("download", "Serve the file as an attachment, also a picture", &huma.Schema{Type: "boolean"}),
		},
		Responses: map[string]*huma.Response{
			"200": {Description: "The file", Content: map[string]*huma.MediaType{
				"application/octet-stream": {Schema: &huma.Schema{Type: "string", Format: "binary"}},
			}},
			"default": {Description: "Error", Content: map[string]*huma.MediaType{
				"application/problem+json": {Schema: &huma.Schema{Ref: "#/components/schemas/ErrorModel"}},
			}},
		},
	})
}

func (s *Server) rawFile(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	env, id, q := r.PathValue("env"), r.PathValue("id"), r.URL.Query()
	p := q.Get("path")
	if p == "" || len(p) > 4096 {
		s.writeProblem(w, "", huma.Error422UnprocessableEntity("path is required, at most 4096 bytes"))
		return
	}
	download, _ := strconv.ParseBool(q.Get("download"))
	part := func(offset int64) (agentproto.FilesReply, error) {
		return s.workspaceFiles(ctx, env, id, agentproto.FilesRequest{Op: agentproto.FilesReadRange, Path: p,
			Root: filesRoot(q.Get("root")), Offset: offset, Limit: agentproto.MaxRangeBytes})
	}
	first, err := part(0)
	switch {
	case err != nil:
		s.writeProblem(w, "download file", olderGuest(err, "download its files"))
		return
	case first.Unreadable:
		s.writeProblem(w, "", huma.Error403Forbidden("the sandbox's agent user can't read "+p))
		return
	}
	h := w.Header()
	mediaType := http.DetectContentType(first.Data)
	inline := !download && shownImages[mediaType]
	if !inline {
		mediaType = "application/octet-stream"
	}
	disposition := "attachment"
	if inline {
		disposition = "inline"
	}
	h.Set("Content-Type", mediaType)
	h.Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": path.Base(p)}))
	h.Set("Content-Length", strconv.FormatInt(first.Size, 10))
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	size, sent := first.Size, int64(0)
	for reply := first; ; {
		data := reply.Data
		if int64(len(data)) > size-sent {
			data = data[:size-sent] // the file grew: it is sent as large as it was at the start
		}
		if _, err := w.Write(data); err != nil {
			return // the client went away
		}
		sent += int64(len(data))
		if flusher != nil {
			flusher.Flush()
		}
		if sent == size {
			return
		}
		if len(reply.Data) == 0 {
			break // the file shrank
		}
		if reply, err = part(sent); err != nil {
			s.Log.Warn("file download failed", "sandbox", id, "err", err)
			break
		}
	}
	// The status line is sent; abort the response so the client sees a failed download.
	panic(http.ErrAbortHandler)
}
