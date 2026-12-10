//go:build e2e

package e2e

import (
	"bytes"
	_ "embed"
	"errors"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"path"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// workspace is every e2e sandbox's /workspace as the file browser sees it: a few files in
// the languages Files highlights.
var workspace = map[string]string{
	"README.md":           "# Webshop\n\nA *small* shop with coupons.\n",
	"wiki/launch-plan.md": "# Launch plan\n\n1. Coupons\n2. Checkout\n",
	"main.go":             "package main\n\nimport \"fmt\"\n\n// main greets.\nfunc main() {\n\tfmt.Println(\"hello\", 3)\n}\n",
	"web/package.json": `{
  "name": "web",
  "private": true
}
`,
	"web/src/checkout/coupon.ts": `import type { Cart } from "./cart"

// A code applies once per cart, before shipping.
export function applyCoupon(cart: Cart, percent: number) {
  if (cart.subtotal < 20) return cart
  return { ...cart, discount: (cart.subtotal * percent) / 100 }
}
`,
	"web/src/checkout/checkout.tsx": "export function Checkout() {\n  return <form className=\"checkout\" />\n}\n",
}

// gitRepo is /workspace as git sees it in every e2e sandbox, and gitDiffs its changes' diffs.
var gitRepo = agentproto.GitRepo{
	Branch: "fix-coupon", Head: "3f2a9c1d8e7b6a5f4e3d2c1b0a9f8e7d6c5b4a39", Upstream: "origin/main", Ahead: 2,
	Changes: []agentproto.GitChange{
		{Path: "web/src/checkout/coupon.ts", Area: agentproto.GitStaged, Status: "modified", Added: 2, Removed: 1},
		{Path: "web/src/checkout/coupon.test.ts", Area: agentproto.GitStaged, Status: "added", Added: 3},
		{Path: "main.go", Area: agentproto.GitUnstaged, Status: "modified", Added: 1, Removed: 1},
		{Path: "docs/old.md", Area: agentproto.GitUnstaged, Status: "deleted", Removed: 2},
		cartChange,
		{Path: "notes.txt", Area: agentproto.GitUntracked, Status: "added"},
	},
}

var gitDiffs = map[string]string{
	"staged web/src/checkout/coupon.ts": `diff --git a/web/src/checkout/coupon.ts b/web/src/checkout/coupon.ts
--- a/web/src/checkout/coupon.ts
+++ b/web/src/checkout/coupon.ts
@@ -3,5 +3,6 @@ import type { Cart } from "./cart"
 // A code applies once per cart, before shipping.
 export function applyCoupon(cart: Cart, percent: number) {
-  if (cart.subtotal < 20) return cart
+  if (cart.subtotal < 20 || percent <= 0) return cart
+  if (cart.discount) return cart
   return { ...cart, discount: (cart.subtotal * percent) / 100 }
 }
`,
	"staged web/src/checkout/coupon.test.ts": `diff --git a/web/src/checkout/coupon.test.ts b/web/src/checkout/coupon.test.ts
new file mode 100644
--- /dev/null
+++ b/web/src/checkout/coupon.test.ts
@@ -0,0 +1,3 @@
+import { applyCoupon } from "./coupon"
+
+test("once per cart", () => {})
`,
	"unstaged main.go": `diff --git a/main.go b/main.go
--- a/main.go
+++ b/main.go
@@ -5,4 +5,4 @@ import "fmt"
 // main greets.
 func main() {
-	fmt.Println("hello", 3)
+	fmt.Println("hello, shop", 3)
 }
`,
	"unstaged docs/old.md": `diff --git a/docs/old.md b/docs/old.md
deleted file mode 100644
--- a/docs/old.md
+++ /dev/null
@@ -1,2 +0,0 @@
-# Old
-Gone.
`,
	"unstaged web/src/checkout/cart.ts": cartDiff,
	"untracked notes.txt": `diff --git a/notes.txt b/notes.txt
new file mode 100644
--- /dev/null
+++ b/notes.txt
@@ -0,0 +1 @@
+Ask about free shipping.
`,
}

// tmp is every e2e sandbox's /tmp.
var tmp = map[string]string{
	"build.log":            "vite v6 building for production...\n✓ 42 modules transformed.\n",
	"vite-cache/deps.json": "{}\n",
}

// checkoutShot is the screenshot the scripted agent shows (ACPPicture).
//
//go:embed checkout.png
var checkoutShot string

// widePicture is a picture larger than a file read carries (agentproto.MaxReadBytes), which
// Files shows from the stream instead.
var widePicture = sync.OnceValue(func() string {
	img := image.NewNRGBA(image.Rect(0, 0, 720, 480))
	seed := uint32(1)
	for i := range img.Pix {
		seed = seed*1664525 + 1013904223 // noise doesn't compress, so the file stays large
		img.Pix[i] = byte(seed >> 24)
	}
	for x := range 720 {
		img.Set(x, 240, color.NRGBA{A: 255})
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		panic(err)
	}
	return b.String()
})

// computer is every e2e sandbox's whole file system: /workspace, /tmp and a few more.
func computer() map[string]string {
	all := map[string]string{
		"etc/hostname":                  "shop\n",
		"etc/os-release":                "PRETTY_NAME=\"Ubuntu 24.04 LTS\"\n",
		"home/agent/.bashrc":            "export EDITOR=vi\n",
		"home/agent/shots/checkout.png": checkoutShot,
		"home/agent/shots/wide.png":     widePicture(),
		"usr/local/bin/shop":            "\x7fELF\x02\x01\x01\x00" + strings.Repeat("\x00\x01", 512),
	}
	for p, data := range workspace {
		all["workspace/"+p] = data
	}
	for p, data := range tmp {
		all["tmp/"+p] = data
	}
	return all
}

// gitWorktrees are what a computer with worktrees lists after its repository: one of that
// repository, and one of a repository outside /workspace.
var gitWorktrees = func() []agentproto.GitRepo {
	ofWorkspace, elsewhere := "", "/home/agent/tools"
	return []agentproto.GitRepo{
		{Path: "trees/review", WorktreeOf: &ofWorkspace, Branch: "review-coupon", Head: "5d0c9a1e77b2", Changes: []agentproto.GitChange{}},
		{Path: "tools-port", WorktreeOf: &elsewhere, Branch: "port", Head: "81aa02c4d9e0", Changes: []agentproto.GitChange{}},
	}
}()

// AddWorktrees makes the computer's git status list linked worktrees too.
func (g *Guest) AddWorktrees() {
	g.mu.Lock()
	g.worktrees = true
	g.mu.Unlock()
}

func (g *Guest) hasWorktrees() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.worktrees
}

var workspaceTime = time.Date(2026, 10, 27, 12, 0, 0, 0, time.UTC).Unix()

// browse answers a KindFiles request from workspace, as the guest agent does from disk.
func browse(req agentproto.FilesRequest) (agentproto.FilesReply, error) {
	reply, err := browseIn(req)
	reply.Root = req.Root
	return reply, err
}

func browseIn(req agentproto.FilesRequest) (agentproto.FilesReply, error) {
	name := path.Clean("/" + req.Path)[1:]
	workspace := workspace
	switch req.Root {
	case agentproto.FilesRootTmp:
		workspace = tmp
	case agentproto.FilesRootFS:
		workspace = computer()
	}
	switch req.Op {
	case agentproto.FilesList:
		if _, ok := workspace[name]; ok {
			return agentproto.FilesReply{}, errors.New("not a directory")
		}
		prefix := ""
		if name != "" {
			prefix = name + "/"
		}
		seen := map[string]bool{}
		reply := agentproto.FilesReply{Entries: []agentproto.FileEntry{}}
		for p, data := range workspace {
			rest, ok := strings.CutPrefix(p, prefix)
			if !ok {
				continue
			}
			child, _, dir := strings.Cut(rest, "/")
			if seen[child] {
				continue
			}
			seen[child] = true
			e := agentproto.FileEntry{Name: child, Type: "file", Size: int64(len(data)), ModTime: workspaceTime}
			if dir {
				e.Type, e.Size = "dir", 0
			}
			reply.Entries = append(reply.Entries, e)
		}
		if len(reply.Entries) == 0 && name != "" {
			return agentproto.FilesReply{}, errors.New("no such file or directory")
		}
		slices.SortFunc(reply.Entries, func(a, b agentproto.FileEntry) int {
			if (a.Type == "dir") != (b.Type == "dir") {
				if a.Type == "dir" {
					return -1
				}
				return 1
			}
			return strings.Compare(a.Name, b.Name)
		})
		return reply, nil
	case agentproto.FilesIndex:
		reply := agentproto.FilesReply{Changed: []string{"web/src/checkout/coupon.ts"}}
		for p := range workspace {
			reply.Paths = append(reply.Paths, p)
		}
		slices.Sort(reply.Paths)
		return reply, nil
	case agentproto.FilesGit:
		return agentproto.FilesReply{Repos: []agentproto.GitRepo{gitRepo}}, nil
	case agentproto.FilesGitDiff:
		for _, c := range gitRepo.Changes {
			if c.Path == req.File && c.Area == req.Area {
				return agentproto.FilesReply{Diff: gitDiffs[c.Area+" "+c.Path]}, nil
			}
		}
		return agentproto.FilesReply{}, errors.New("no such change")
	case agentproto.FilesGitBlob:
		return gitBlob(req)
	case agentproto.FilesSpace:
		return agentproto.FilesReply{Free: 20 << 30}, nil
	case agentproto.FilesRead:
		data, ok := workspace[name]
		if !ok {
			return agentproto.FilesReply{}, errors.New("no such file or directory")
		}
		return readReply(data), nil
	case agentproto.FilesReadRange:
		data, ok := workspace[name]
		if !ok {
			return agentproto.FilesReply{}, errors.New("no such file or directory")
		}
		from := min(int(req.Offset), len(data))
		to := min(from+int(min(req.Limit, agentproto.MaxRangeBytes)), len(data))
		return agentproto.FilesReply{Size: int64(len(data)), Data: []byte(data[from:to])}, nil
	}
	return agentproto.FilesReply{}, errors.New("unknown files op")
}

// readReply is a FilesRead's reply for a file, as the guest sorts files (guest/files.go).
func readReply(data string) agentproto.FilesReply {
	reply := agentproto.FilesReply{Size: int64(len(data))}
	if len(data) > agentproto.MaxReadBytes {
		reply.TooLarge = true
		return reply
	}
	reply.MimeType = http.DetectContentType([]byte(data))
	switch {
	case utf8.ValidString(data) && !strings.ContainsRune(data, 0):
		reply.MimeType = "text/plain; charset=utf-8"
		reply.Data = []byte(data)
	case slices.Contains([]string{"image/png", "image/jpeg", "image/gif", "image/webp"}, reply.MimeType):
		reply.Data = []byte(data)
	default:
		reply.Binary = true
	}
	return reply
}
