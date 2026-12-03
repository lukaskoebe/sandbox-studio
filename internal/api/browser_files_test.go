package api

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/acp/acptest"
	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/browser"
)

// A computer's files go to a page only while the user drives, from a computer of the
// environment that the agent user can read; the e2e suite gives one to a page.
func TestComputerFilesForAPage(t *testing.T) {
	h, s, _, env := newChatServer(t, &acptest.Agent{SessionID: "ses_1"})
	prov := createProvider(t, h, env, `{"name":"Anthropic","kind":"anthropic_api","apiKey":"`+providerKey+`"}`)
	sb := newChatSandbox(t, h, s, env, prov.ID, "claude")
	s.Browser = &browser.Service{Store: s.Store, VMs: browserVMs{s.Store}, Runner: noRunner{}, Dir: t.TempDir()}
	give := testOrigin + "/api/environments/" + env.ID + "/teammates/" + sb.TeammateID + "/browser/files/from-computer"
	body := func(sandbox string, paths ...string) string {
		var files []string
		for _, p := range paths {
			files = append(files, `{"path":"`+p+`"}`)
		}
		return `{"sandboxId":"` + sandbox + `","files":[` + strings.Join(files, ",") + `]}`
	}
	for _, c := range []struct {
		what, body string
		code       int
	}{
		{"without driving", body(sb.ID, "big.bin"), http.StatusConflict},
		{"a file the agent user can't read", body(sb.ID, "locked.bin"), http.StatusForbidden},
		{"an unknown computer", body("nope", "big.bin"), http.StatusNotFound},
		{"no file", body(sb.ID), http.StatusUnprocessableEntity},
		{"too many files", body(sb.ID, strings.Split(strings.Repeat("a,", 33), ",")[:33]...), http.StatusUnprocessableEntity},
		{"an unknown root", `{"sandboxId":"` + sb.ID + `","files":[{"path":"a","root":"etc"}]}`, http.StatusUnprocessableEntity},
	} {
		if rec := do(h, "POST", give, c.body); rec.Code != c.code {
			t.Errorf("%s: %d %s", c.what, rec.Code, rec.Body)
		}
	}
}

// A file is read a range at a time, as large as it was at the start; one that shrinks fails.
func TestRangeReader(t *testing.T) {
	reader := func(name string) *rangeReader {
		read := func(offset int64) (agentproto.FilesReply, error) {
			data := rangeFiles[name]
			if name == "shrinks.bin" && offset > 0 {
				data = data[:200<<10]
			}
			from := min(offset, int64(len(data)))
			to := min(from+agentproto.MaxRangeBytes, int64(len(data)))
			return agentproto.FilesReply{Size: int64(len(data)), Data: data[from:to]}, nil
		}
		first, _ := read(0)
		return &rangeReader{read: read, size: first.Size, buf: first.Data}
	}
	got, err := io.ReadAll(reader("big.bin"))
	if err != nil || !bytes.Equal(got, rangeFiles["big.bin"]) {
		t.Fatalf("big: %d bytes, %v", len(got), err)
	}
	r := reader("shrinks.bin")
	if _, err := io.ReadAll(r); !errors.Is(err, io.ErrUnexpectedEOF) || !errors.Is(r.err, io.ErrUnexpectedEOF) {
		t.Fatalf("shrinks: %v", err)
	}
}
