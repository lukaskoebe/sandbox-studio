//go:build e2e

package e2e

import (
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/lukaskoebe/sandbox-studio/internal/webui"
)

// serveNextWorker answers the web app's service worker as the next version of Studio would have
// it: another version, whose files leave out the script named by entry, the open page's. A
// test registers it in place of /sw.js, as Playwright can't answer a worker's update.
func serveNextWorker(w http.ResponseWriter, req *http.Request) {
	entry := req.URL.Query().Get("entry")
	rec := httptest.NewRecorder()
	webui.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/sw.js", nil))
	js := rec.Body.String()
	next := strings.Replace(js, `"version":"`, `"version":"next`, 1)
	next = strings.Replace(next, `"`+entry+`",`, "", 1)
	if entry == "" || len(next) != len(js)+len("next")-len(entry)-3 {
		http.Error(w, "the built worker has no such file", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Service-Worker-Allowed", "/")
	_, _ = w.Write([]byte(next))
}
