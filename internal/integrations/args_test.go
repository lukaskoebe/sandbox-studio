package integrations

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDecodeArgs(t *testing.T) {
	type args struct {
		TaskID string `json:"task_id"`
		Note   string `json:"note" also:"content, text"`
	}
	for _, tc := range []struct {
		name, params string
		want         args
		err          string
	}{
		{name: "its own names", params: `{"task_id":"t1","note":"done"}`, want: args{"t1", "done"}},
		{name: "the text under another name", params: `{"task_id":"t1","content":"done"}`, want: args{"t1", "done"}},
		{name: "its own name wins", params: `{"note":"mine","text":"other"}`, err: `unknown argument "text": this tool takes task_id, note`},
		{name: "an argument it doesn't take", params: `{"task_id":"t1","body":"done"}`, err: `unknown argument "body": this tool takes task_id, note`},
		{name: "not an object", params: `[1]`, err: "cannot unmarshal"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got args
			err := DecodeArgs(json.RawMessage(tc.params), &got)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("err %v, want %q", err, tc.err)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("got %+v %v", got, err)
			}
		})
	}
}
