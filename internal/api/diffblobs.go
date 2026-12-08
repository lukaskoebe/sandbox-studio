package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/gitreview"
)

// FileVersion is one version of a file a diff shows, whole, for the diff to show the lines
// between its hunks.
type FileVersion struct {
	Content string `json:"content"`
}

// registerDiffBlobs registers the versions of the files diffs show: a sandbox's changes,
// read by its guest, and a push's, read from Studio's staging repository. Both are fetched
// by the object IDs of the diff's index lines, when the user expands a diff.
func (s *Server) registerDiffBlobs(api huma.API) {
	type gitBlobIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		ID   string `path:"id" doc:"Sandbox ID"`
		Repo string `query:"repo" maxLength:"4096" doc:"The repository, relative to /workspace; empty for /workspace itself"`
		OID  string `query:"oid" required:"true" pattern:"^([0-9a-f]{40}|[0-9a-f]{64})$" doc:"The version's object ID, as the diff's index line names it"`
		Path string `query:"path" maxLength:"4096" doc:"The file, relative to the repository: the working tree's version of a change not staged is read from it while it still has that ID"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "gitBlob", Method: http.MethodGet, Path: "/api/environments/{env}/sandboxes/{id}/git/blob", Tags: []string{"chats"},
		Summary: "One version of a changed file",
		Description: "One version of a file that a change's diff (gitDiff) names by object ID in its index line, whole, for the diff to show " +
			"the lines between its hunks. Git has the committed and staged versions; the working tree's is read from the file " +
			"while it still has that ID, else 422. 422 for files larger than 1 MiB or not text. A sandbox whose agent is from " +
			"an older Studio answers 409.",
	}, func(ctx context.Context, in *gitBlobIn) (*struct{ Body FileVersion }, error) {
		r, err := s.workspaceFiles(ctx, in.Env, in.ID, agentproto.FilesRequest{Op: agentproto.FilesGitBlob, Path: in.Repo, Blob: in.OID, File: in.Path})
		if err != nil {
			return nil, olderGuest(err, "expand its diffs")
		}
		switch {
		case r.TooLarge:
			return nil, huma.Error422UnprocessableEntity("the file is larger than " + strconv.Itoa(agentproto.MaxReadBytes>>20) + " MiB")
		case r.Binary:
			return nil, huma.Error422UnprocessableEntity("the file isn't text")
		case r.Unreadable:
			return nil, huma.Error422UnprocessableEntity("the sandbox's user can't read the file")
		}
		return &struct{ Body FileVersion }{FileVersion{Content: string(r.Data)}}, nil
	})

	type pushBlobIn struct {
		Env string `path:"env" doc:"Environment ID"`
		ID  string `path:"id" doc:"Approval ID of a git push"`
		OID string `path:"oid" pattern:"^[0-9a-f]{40}$" doc:"The version's object ID, as an index line of the push's diff or of one of its commits names it"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "getPushBlob", Method: http.MethodGet, Path: "/api/environments/{env}/approvals/{id}/blobs/{oid}", Tags: []string{"git"},
		Summary: "One version of a file a push changes",
		Description: "One version of a file that the push's diff, or the diff of one of the commits it lists, names by object ID in an " +
			"index line, whole, for the diff to show the lines between its hunks. 404 for other objects and when Studio no " +
			"longer keeps the push's repository; 422 for files larger than its diffs show or not text.",
	}, func(ctx context.Context, in *pushBlobIn) (*struct{ Body FileVersion }, error) {
		if s.Git == nil {
			return nil, huma.Error503ServiceUnavailable("git review is not available")
		}
		data, err := s.Git.PushBlob(ctx, in.Env, in.ID, in.OID)
		if errors.Is(err, gitreview.ErrNotShown) {
			return nil, huma.Error422UnprocessableEntity(err.Error())
		}
		if err != nil {
			return nil, apiError(err)
		}
		return &struct{ Body FileVersion }{FileVersion{Content: string(data)}}, nil
	})
}
