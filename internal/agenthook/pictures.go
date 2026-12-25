package agenthook

import (
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// How a picture came into a terminal's conversation.
const (
	PicturePasted = "pasted" // the user put it in a prompt
	PictureRead   = "read"   // the agent looked at it
	PictureMade   = "made"   // a tool call wrote it, such as a screenshot
)

// Picture is a picture file of a conversation in a terminal.
type Picture struct {
	Path string `json:"path,omitempty"` // empty for one in a prompt whose file the hook doesn't name
	How  string `json:"how"`
	// N is a pasted picture's number in the prompt: 1 for "[Image #1]".
	N int `json:"n,omitempty"`
}

// MaxPictures is the most pictures one event carries.
const MaxPictures = 20

// maxScanned bounds the text of a tool call that is searched for picture files.
const maxScanned = 64 << 10

type attachment struct {
	Type     string `json:"type"`
	FilePath string `json:"file_path"`
}

var (
	pictureName = regexp.MustCompile(`(?i)\.(png|jpe?g|gif|webp)$`)
	// pictureRef finds file names in a tool call's text. One with a space is cut at it, and
	// then isn't a file.
	pictureRef = regexp.MustCompile("(?i)[^\\s\"'`<>()\\[\\]{}|=,;:*?]+\\.(?:png|jpe?g|gif|webp)\\b")
	imageRef   = regexp.MustCompile(`\[Image #(\d{1,6})\]`)
)

// IsPicture reports whether path is named as a picture Studio shows.
func IsPicture(path string) bool { return pictureName.MatchString(path) }

// CleanPictures bounds pictures a guest or a harness names: it trusts neither.
func CleanPictures(list []Picture) []Picture {
	var out []Picture
	for _, p := range list {
		if len(out) == MaxPictures {
			break
		}
		if len(p.Path) > MaxString || !utf8.ValidString(p.Path) || strings.ContainsFunc(p.Path, isControl) {
			continue
		}
		switch {
		case p.Path != "" && !IsPicture(p.Path), p.Path == "" && p.N <= 0:
			continue
		case p.How != PicturePasted && p.How != PictureRead && p.How != PictureMade:
			continue
		}
		if p.N < 0 || p.How != PicturePasted {
			p.N = 0
		}
		out = append(out, p)
	}
	return out
}

// promptPictures are the pictures of a prompt, which Claude Code writes as "[Image #1]". The
// files are known where there is one for each, in the order of the numbers. Of too many, the
// ones pasted last are kept.
func promptPictures(prompt string, attached []attachment) []Picture {
	var files []string
	for _, a := range attached {
		if a.Type == "image" {
			files = append(files, a.FilePath)
		}
	}
	var numbers []int
	for _, m := range imageRef.FindAllStringSubmatch(prompt, -1) {
		if n, _ := strconv.Atoi(m[1]); n > 0 {
			numbers = append(numbers, n)
		}
	}
	slices.Sort(numbers)
	numbers = slices.Compact(numbers) // one may be mentioned twice
	var out []Picture
	for i, n := range numbers {
		p := Picture{How: PicturePasted, N: n}
		if len(files) == len(numbers) {
			p.Path = files[i]
		}
		out = append(out, p)
	}
	return out[max(0, len(out)-MaxPictures):]
}

// toolPictures are the files a finished tool call may have shown the agent or written: the
// picture it read, or every picture its input and output name.
func toolPictures(tool string, input, output json.RawMessage) []Picture {
	switch tool {
	case "Read":
		var in struct {
			FilePath string `json:"file_path"`
		}
		_ = json.Unmarshal(input, &in)
		if IsPicture(in.FilePath) {
			return []Picture{{Path: in.FilePath, How: PictureRead}}
		}
		return nil
	case "Edit", "Write", "NotebookEdit", "Grep", "Glob": // text, which only names pictures
		return nil
	}
	left := maxScanned
	seen := map[string]bool{}
	var out []Picture
	var walk func(v any)
	walk = func(v any) {
		switch v := v.(type) {
		case string:
			if len(v) > left {
				v = v[:left]
			}
			left -= len(v)
			for _, path := range pictureRef.FindAllString(v, -1) {
				if !seen[path] && len(seen) < 64 {
					seen[path] = true
					out = append(out, Picture{Path: path, How: PictureMade})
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
	for _, raw := range []json.RawMessage{output, input} {
		var v any
		if json.Unmarshal(raw, &v) == nil {
			walk(v)
		}
	}
	return out
}
