package agenthook

import (
	"reflect"
	"strings"
	"testing"
)

// The payloads are Claude Code 2.1.357's, shortened.
func TestPicturesOfHooks(t *testing.T) {
	claude, _ := Lookup("claude")
	for _, c := range []struct {
		name, event, in string
		want            []Picture
	}{
		{"a prompt's", UserPrompt, `{"session_id":"s","hook_event_name":"UserPromptSubmit","prompt":"[Image #1] the total is wrong with a voucher","attachments":[{"type":"image","media_type":"image/png","file_path":"/home/agent/.claude/projects/-workspace/s/tool-results/image-9d4c.png"}]}`,
			[]Picture{{Path: "/home/agent/.claude/projects/-workspace/s/tool-results/image-9d4c.png", How: PicturePasted, N: 1}}},
		{"a prompt's, before attachments", UserPrompt, `{"session_id":"s","hook_event_name":"UserPromptSubmit","prompt":"compare [Image #2] with [Image #3]"}`,
			[]Picture{{How: PicturePasted, N: 2}, {How: PicturePasted, N: 3}}},
		{"a prompt's, out of order and twice", UserPrompt, `{"session_id":"s","hook_event_name":"UserPromptSubmit","prompt":"[Image #3] is [Image #2], not [Image #3]","attachments":[{"type":"image","file_path":"/2.png"},{"type":"image","file_path":"/3.png"}]}`,
			[]Picture{{Path: "/2.png", How: PicturePasted, N: 2}, {Path: "/3.png", How: PicturePasted, N: 3}}},
		{"a prompt without one", UserPrompt, `{"session_id":"s","hook_event_name":"UserPromptSubmit","prompt":"see a.png"}`, nil},
		{"a read", ToolEnd, `{"session_id":"s","hook_event_name":"PostToolUse","tool_name":"Read","tool_input":{"file_path":"/workspace/looked.PNG"},"tool_response":{"type":"image","file":{"base64":"iVBO","type":"image/png"}}}`,
			[]Picture{{Path: "/workspace/looked.PNG", How: PictureRead}}},
		{"a read of text", ToolEnd, `{"session_id":"s","hook_event_name":"PostToolUse","tool_name":"Read","tool_input":{"file_path":"/workspace/a.ts"},"tool_response":{"file":{"content":"import x from './b.png'"}}}`, nil},
		{"a command's", ToolEnd, `{"session_id":"s","hook_event_name":"PostToolUse","tool_name":"Bash","tool_input":{"command":"shot --out shots/a.png"},"tool_response":{"stdout":"wrote\nshots/a.png and (/tmp/b.jpeg), not c.png.bak or d.pngx","stderr":"","isImage":false}}`,
			[]Picture{{Path: "shots/a.png", How: PictureMade}, {Path: "/tmp/b.jpeg", How: PictureMade}, {Path: "c.png", How: PictureMade}}},
		{"an edit's", ToolEnd, `{"session_id":"s","hook_event_name":"PostToolUse","tool_name":"Edit","tool_input":{"new_string":"src='/a.png'"},"tool_response":{}}`, nil},
	} {
		ev, err := claude.Parse(c.event, []byte(c.in))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if !reflect.DeepEqual(ev.Pictures, c.want) {
			t.Errorf("%s: %+v, want %+v", c.name, ev.Pictures, c.want)
		}
	}
}

func TestCleanPicturesTrustsNoGuest(t *testing.T) {
	in := []Picture{{Path: "/etc/passwd", How: PictureRead}, {Path: "/a\n.png", How: PictureRead}, {Path: "/a.png", How: "x"}, {How: PictureMade},
		{Path: "/" + strings.Repeat("a", MaxString) + ".png", How: PictureRead}, {Path: "/b.png", How: PictureRead, N: 4}}
	if got, want := CleanPictures(in), []Picture{{Path: "/b.png", How: PictureRead}}; !reflect.DeepEqual(got, want) {
		t.Errorf("%+v, want %+v", got, want)
	}
	many := make([]Picture, 30)
	for i := range many {
		many[i] = Picture{Path: "/a.png", How: PictureRead}
	}
	if got := CleanPictures(many); len(got) != MaxPictures {
		t.Errorf("%d pictures", len(got))
	}
}
