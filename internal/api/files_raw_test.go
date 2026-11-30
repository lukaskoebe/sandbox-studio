package api

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/acp/acptest"
)

func TestRawFile(t *testing.T) {
	h, s, _, env := newChatServer(t, &acptest.Agent{SessionID: "ses_1"})
	prov := createProvider(t, h, env, `{"name":"Anthropic","kind":"anthropic_api","apiKey":"`+providerKey+`"}`)
	sb := newChatSandbox(t, h, s, env, prov.ID, "claude")
	raw := testOrigin + "/api/environments/" + env.ID + "/sandboxes/" + sb.ID + "/files/raw?path="

	rec := do(h, "GET", raw+"big.bin", "")
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), rangeFiles["big.bin"]) {
		t.Fatalf("big: %d %d bytes", rec.Code, rec.Body.Len())
	}
	if got := rec.Header(); got.Get("Content-Type") != "application/octet-stream" || got.Get("Content-Disposition") != `attachment; filename=big.bin` ||
		got.Get("Content-Length") != "327680" || got.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("big headers: %v", got)
	}
	// A picture is shown where it's linked, unless it's downloaded.
	rec = do(h, "GET", raw+"shots/a%20b.png", "")
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" || rec.Header().Get("Content-Disposition") != `inline; filename="a b.png"` {
		t.Fatalf("picture: %d %v", rec.Code, rec.Header())
	}
	rec = do(h, "GET", raw+"shots/a%20b.png&download=1", "")
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/octet-stream" || !strings.HasPrefix(rec.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("picture download: %d %v", rec.Code, rec.Header())
	}
	if rec := do(h, "GET", raw+"locked.bin", ""); rec.Code != http.StatusForbidden {
		t.Fatalf("locked: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "GET", raw+"etc/passwd&root=fs", ""); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "restart the sandbox") {
		t.Fatalf("older guest: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "GET", raw, ""); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("no path: %d %s", rec.Code, rec.Body)
	}

	// A file that shrinks while it is sent fails the download rather than end short.
	srv := httptest.NewServer(h)
	defer srv.Close()
	req, _ := http.NewRequest("GET", srv.URL+strings.TrimPrefix(raw, testOrigin)+"shrinks.bin", nil)
	req.Header.Set("Origin", testOrigin)
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusOK || err == nil || len(body) != 200<<10 {
		t.Fatalf("shrinks: %d, %d bytes, %v", res.StatusCode, len(body), err)
	}
}
