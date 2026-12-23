package api

import (
	"net/http"
	"strings"
	"testing"
)

// Every route of one Studio takes its ID from the path: an input that embeds another drops it.
func TestStudioRoutesTakeTheID(t *testing.T) {
	doc := OpenAPI()
	seen := 0
	for path, item := range doc.Paths {
		if !strings.HasPrefix(path, "/api/studios/{id}") {
			continue
		}
		for method, op := range operations(item) {
			if op == nil {
				continue
			}
			seen++
			if len(op.Parameters) != 1 || op.Parameters[0].Name != "id" {
				t.Errorf("%s %s has no id", method, path)
			}
		}
	}
	if seen != 4 {
		t.Errorf("%d routes, want 4 (%s included)", seen, http.MethodPatch)
	}
}
