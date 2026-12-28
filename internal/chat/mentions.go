package chat

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/lukaskoebe/sandbox-studio/internal/acp"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

const (
	// MaxChatMentions caps the chats one prompt mentions.
	MaxChatMentions = 5
	// maxChatDigest is the most of a mentioned chat's conversation the agent gets: its end.
	maxChatDigest = 24 << 10
	// maxChatDigests is the most of all the chats one message mentions together. Five whole
	// digests would put 120 KiB into one prompt, which then stays in the session's context; a
	// short digest leaves its share to the others (shareDigests).
	maxChatDigests = 48 << 10
	// maxChatDigestItems is the most items read for it, the newest.
	maxChatDigestItems = 400
	// maxDigestLine is the most of a tool call's or question's line.
	maxDigestLine = 200
)

// chatMentions is the text the agent gets for the chats a prompt in chat c mentions, one block
// each: what the chat is, and the end of its conversation (chatDigest). A chat must be another
// one of c's environment.
func (s *Service) chatMentions(ctx context.Context, c store.Chat, ms []Mention) ([]acp.ContentBlock, error) {
	type mentioned struct {
		chat store.Chat
		m    Mention
	}
	var chats []mentioned
	var digests []string
	var cuts []bool
	seen := map[string]bool{}
	for _, m := range ms {
		if m.Chat == "" || seen[m.Chat] {
			continue
		}
		seen[m.Chat] = true
		switch {
		case len(seen) > MaxChatMentions:
			return nil, fmt.Errorf("%w: a message mentions at most %d chats", ErrInvalid, MaxChatMentions)
		case m.Path != "" || m.Start != 0 || m.End != 0:
			return nil, fmt.Errorf("%w: a mention is of a file or of a chat, not both", ErrInvalid)
		case m.Chat == c.ID:
			return nil, fmt.Errorf("%w: a chat can't mention itself", ErrInvalid)
		}
		other, err := s.Store.Chat(ctx, c.EnvironmentID, m.Chat)
		if errors.Is(err, store.ErrNotFound) {
			return nil, fmt.Errorf("%w: the message mentions a chat that was deleted", ErrInvalid)
		}
		if err != nil {
			return nil, err
		}
		items, err := s.Store.ChatItemsAfter(ctx, other.ID, 0, maxChatDigestItems)
		if err != nil {
			return nil, err
		}
		digest, cut := chatDigest(items)
		chats, digests, cuts = append(chats, mentioned{other, m}), append(digests, digest), append(cuts, cut)
	}
	shareDigests(digests, cuts, maxChatDigests)
	var blocks []acp.ContentBlock
	for i, x := range chats {
		blocks = append(blocks, acp.ContentBlock{Type: "text", Text: s.mentionedChat(ctx, c, x.chat, x.m, digests[i], cuts[i])})
	}
	return blocks, nil
}

// shareDigests cuts the digests to total bytes together, each to its end: the shortest keep
// what they have, and what they leave is shared by the longer ones. cuts marks the digests cut.
func shareDigests(digests []string, cuts []bool, total int) {
	order := make([]int, len(digests))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int { return len(digests[a]) - len(digests[b]) })
	left := total
	for k, i := range order {
		if share := left / (len(order) - k); len(digests[i]) > share {
			digests[i], cuts[i] = keepEnd(digests[i], share), true
		}
		left -= len(digests[i])
	}
}

// keepEnd is the end of a digest, at most n bytes of it, from a line's start.
func keepEnd(digest string, n int) string {
	if len(digest) <= n {
		return digest
	}
	out := digest[len(digest)-n:]
	if i := strings.IndexByte(out, '\n'); i >= 0 {
		return out[i+1:]
	}
	for out != "" && !utf8.RuneStart(out[0]) {
		out = out[1:]
	}
	return out
}

// mentionedChat is a mentioned chat as the agent reads it: which @ of the message it is, its
// title, teammate, computer and state, then its conversation.
func (s *Service) mentionedChat(ctx context.Context, from, c store.Chat, m Mention, digest string, cut bool) string {
	var b strings.Builder
	label := m.Title
	if label == "" {
		label = c.Title
	}
	title := c.Title
	if title == "" {
		title = "(untitled)"
	}
	who := c.TeammateID
	if tm, err := s.Store.Teammate(ctx, c.EnvironmentID, c.TeammateID); err == nil {
		who = tm.Name
	}
	computer := c.SandboxID
	if sb, err := s.Store.Sandbox(ctx, c.EnvironmentID, c.SandboxID); err == nil {
		computer = sb.Name
	}
	b.WriteString("<studio-chat>\n")
	fmt.Fprintf(&b, "The message's @%s is this other chat of Sandbox Studio:\n", quoteLabel(label))
	fmt.Fprintf(&b, "Title: %s\n", oneLine(title, maxDigestLine))
	fmt.Fprintf(&b, "Agent: %s, %s's, on the computer %s", c.Harness, who, computer)
	if c.SandboxID != from.SandboxID {
		b.WriteString(" (another computer than yours: its files aren't on yours)")
	}
	b.WriteString("\n")
	state := c.State
	if state == store.ChatRunning {
		state = "running now, so the conversation may go on"
	}
	fmt.Fprintf(&b, "State: %s; started %s, last active %s\n", state, c.CreatedAt.UTC().Format(time.DateTime+" UTC"),
		c.UpdatedAt.UTC().Format(time.DateTime+" UTC"))
	switch {
	case digest == "":
		b.WriteString("Its conversation is empty.\n")
	case cut:
		b.WriteString("The end of its conversation, condensed (user's messages and the agent's replies, each tool call as one line; the start is cut):\n\n")
	default:
		b.WriteString("Its conversation, condensed (user's messages and the agent's replies, each tool call as one line):\n\n")
	}
	b.WriteString(digest)
	b.WriteString("</studio-chat>")
	return b.String()
}

// injectedContext is what Studio added to a message, not what the user wrote.
var injectedContext = regexp.MustCompile(`(?s)<studio-(memory|chat|handoff)>.*?</studio-(memory|chat|handoff)>`)

// chatDigest condenses a chat's items as "user:" and "assistant:" lines, continuation lines
// indented: the messages in full, each tool call, question and ask as one line, thoughts and
// tool output left out. A long conversation keeps its end, from a line's start, and cut says so.
func chatDigest(items []store.ChatItem) (digest string, cut bool) {
	var b strings.Builder
	write := func(role, text string) {
		text = strings.TrimSpace(injectedContext.ReplaceAllString(text, ""))
		if text != "" {
			b.WriteString(role + ": " + strings.ReplaceAll(text, "\n", "\n  ") + "\n")
		}
	}
	for _, raw := range items {
		it := ItemView(raw)
		switch {
		case it.User != nil:
			write("user", it.User.Text)
		case it.Kind == KindAgent && it.Text != nil:
			write("assistant", it.Text.Text)
		case it.Tool != nil && it.Tool.Title != "":
			line := "[tool] " + oneLine(it.Tool.Title, maxDigestLine)
			if it.Tool.Status == "failed" {
				line += " (failed)"
			}
			write("assistant", line)
		case it.Question != nil:
			write("assistant", "[question] "+oneLine(it.Question.Message, maxDigestLine))
		case it.Permission != nil:
			write("assistant", "[asks to run] "+oneLine(it.Permission.ToolCall.Title, maxDigestLine))
		}
	}
	out := b.String()
	cut = len(items) >= maxChatDigestItems && len(items) > 0 && items[0].Seq > 1
	if len(out) > maxChatDigest {
		out, cut = keepEnd(out, maxChatDigest), true
	}
	return out, cut
}

// oneLine is text on one line, at most n bytes of it.
func oneLine(text string, n int) string {
	text = strings.Join(strings.Fields(text), " ")
	if len(text) > n {
		return clip(text, n-len("…")) + "…"
	}
	return text
}

// quoteLabel is a mention's label as the text has it after the @: quoted when it has spaces.
func quoteLabel(label string) string {
	if strings.ContainsFunc(label, unicode.IsSpace) || strings.Contains(label, `"`) {
		return `"` + strings.ReplaceAll(label, `"`, "") + `"`
	}
	return label
}
