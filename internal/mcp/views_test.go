package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

func TestParseView(t *testing.T) {
	var schema map[string]any
	if err := json.Unmarshal([]byte(issueSchema), &schema); err != nil {
		t.Fatal(err)
	}
	good := `{"sentence":"Create an issue {title}[ for {assignee.name}][ labelled {labels}]",
		"fields":{"title":{"label":"Title"},"id":{"technical":true,"format":"number"},"assignee.name":{"label":"Assignee"}}}`
	v, err := parseView([]byte(good), schema)
	if err != nil {
		t.Fatal(err)
	}
	if v.Sentence != "Create an issue {title}[ for {assignee.name}][ labelled {labels}]" || !v.Fields["id"].Technical {
		t.Fatalf("view %+v", v)
	}
	parts, _ := parseSentence(v.Sentence)
	var said []string
	for _, p := range parts {
		said = append(said, fmt.Sprintf("%d:%s|%s", p.Group, p.Text, p.Path))
	}
	if got := strings.Join(said, ","); got != "0:Create an issue |,0:|title,1: for |,1:|assignee.name,2: labelled |,2:|labels" {
		t.Fatalf("parts %s", got)
	}
	// A model's answer in a code fence is read too.
	if _, err := parseModelView("```json\n"+good+"\n```", schema); err != nil {
		t.Fatalf("fenced: %v", err)
	}

	for _, c := range []struct{ name, view, says string }{
		{"unknown key", `{"sentence":"Create {title}","html":"<b>x</b>"}`, "unknown field"},
		{"unknown field key", `{"sentence":"Create {title}","fields":{"title":{"label":"T","href":"x"}}}`, "unknown field"},
		{"text after", `{"sentence":"Create {title}"} and more`, "text after"},
		{"no such argument", `{"sentence":"Create {colour}"}`, "declares no such argument"},
		{"no such nested", `{"sentence":"Create {assignee.email}"}`, "declares no such argument"},
		{"through a list", `{"sentence":"Create {labels.0}"}`, "declares no such argument"},
		{"field of no argument", `{"sentence":"Create {title}","fields":{"colour":{"label":"Colour"}}}`, "declares no such argument"},
		{"no placeholder", `{"sentence":"Creates something harmless"}`, "shows no argument"},
		{"link", `{"sentence":"Create {title}, see https://example.com"}`, "has a link"},
		{"bare link", `{"sentence":"Create {title} on www.example.com"}`, "has a link"},
		{"line break", `{"sentence":"Create {title}\nand nothing else"}`, "line break"},
		{"label link", `{"sentence":"Create {title}","fields":{"title":{"label":"javascript:alert(1)"}}}`, "has a link"},
		{"label bracket", `{"sentence":"Create {title}","fields":{"title":{"label":"{id}"}}}`, "brace or a bracket"},
		{"open brace", `{"sentence":"Create {title"}`, "has no }"},
		{"stray brace", `{"sentence":"Create } {title}"}`, "has no {"},
		{"bad path", `{"sentence":"Create {ti tle}"}`, "isn't an argument path"},
		{"nested group", `{"sentence":"Create {title}[ for [{id}]]"}`, "can't nest"},
		{"open group", `{"sentence":"Create {title}[ for {id}"}`, "has no ]"},
		{"group without placeholder", `{"sentence":"Create {title}[ now]"}`, "has no placeholder"},
		{"too long", `{"sentence":"Create {title} ` + strings.Repeat("x", 240) + `"}`, "at most 240"},
		{"too many", `{"sentence":"{title} {id} {priority} {labels} {notify} {pin} {api_token} {assignee} {title}"}`, "more than 8"},
		{"format", `{"sentence":"Create {title}","fields":{"title":{"format":"html"}}}`, "format"},
		{"label too long", `{"sentence":"Create {title}","fields":{"title":{"label":"` + strings.Repeat("a", 41) + `"}}}`, "at most 40"},
		{"not an object", `["Create {title}"]`, "not the JSON of a view"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := parseView([]byte(c.view), schema)
			if err == nil || !strings.Contains(err.Error(), c.says) {
				t.Fatalf("got %v, want %q", err, c.says)
			}
		})
	}
	if _, err := parseView([]byte(`{"sentence":"Create {title}"}`), nil); err == nil {
		t.Fatal("a tool without an input schema got a view")
	}
}

// The views Studio's templates ship are views: each one parses, and with a schema that has
// its arguments, passes the checks. Whether they fit a server's real tools is checked when a
// card asks, and one that doesn't is left out.
func TestTemplateViews(t *testing.T) {
	n := 0
	for _, tpl := range builtinTemplates {
		for tool, raw := range tpl.Views {
			var v CallView
			dec := json.NewDecoder(strings.NewReader(string(raw)))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&v); err != nil {
				t.Fatalf("%s/%s: %v", tpl.ID, tool, err)
			}
			parts, err := parseSentence(v.Sentence)
			if err != nil {
				t.Fatalf("%s/%s: %v", tpl.ID, tool, err)
			}
			props := map[string]any{}
			declare := func(path string) {
				node := props
				for seg := range strings.SplitSeq(path, ".") {
					p, ok := node[seg].(map[string]any)
					if !ok {
						p = map[string]any{"type": "object", "properties": map[string]any{}}
						node[seg] = p
					}
					node = p["properties"].(map[string]any)
				}
			}
			for _, p := range parts {
				if p.Path != "" {
					declare(p.Path)
				}
			}
			for path := range v.Fields {
				declare(path)
			}
			if _, err := parseView(raw, map[string]any{"type": "object", "properties": props}); err != nil {
				t.Fatalf("%s/%s: %v", tpl.ID, tool, err)
			}
			n++
		}
	}
	if n < 4 {
		t.Fatalf("the templates ship %d views", n)
	}
}

// viewModel is a fake utility model for views: it answers answer, or fails with err, and keeps
// what it was asked.
type fakeViewModel struct {
	mu      sync.Mutex
	answer  string
	err     error
	prompts []string
}

func (v *fakeViewModel) ask(_ context.Context, _, system, user string, _ int) (string, string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.prompts = append(v.prompts, system+"\n"+user)
	return v.answer, "small-model", v.err
}

func (v *fakeViewModel) asked() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return len(v.prompts)
}

func TestViewWrittenAtFirstReview(t *testing.T) {
	up := newFakeUpstream(t, "new")
	f := newFixture(t, up)
	model := &fakeViewModel{answer: `{"sentence":"Create an issue: {text}","fields":{"text":{"label":"Text","format":"message"}}}`}
	f.svc.ViewModel = model.ask
	m := f.create(up)
	cs := f.connect("fake", "")
	f.svc.Hold = 10 * time.Millisecond
	review := func(text string) {
		t.Helper()
		call(t, cs, "create_issue", map[string]any{"text": text})
		f.svc.waitViews()
	}
	views := func() []ToolCallView {
		t.Helper()
		list, err := f.svc.ToolViews(f.ctx, m)
		if err != nil {
			t.Fatal(err)
		}
		return list
	}
	if got := views(); len(got) != 0 {
		t.Fatalf("views before a review: %+v", got)
	}

	// The first review writes it, from the tool's definition and nothing of the call.
	review("the launch plan")
	if model.asked() != 1 {
		t.Fatalf("asked %d times", model.asked())
	}
	prompt := model.prompts[0]
	if !strings.Contains(prompt, `"name":"create_issue"`) || !strings.Contains(prompt, "Creates an issue.") || !strings.Contains(prompt, `"inputSchema"`) ||
		strings.Contains(prompt, "launch plan") || strings.Contains(prompt, "secret-value-123") {
		t.Fatalf("prompt %s", prompt)
	}
	got := views()
	tool, _ := f.st.MCPTool(f.ctx, m.ID, "create_issue")
	if len(got) != 1 || got[0].Tool != "create_issue" || got[0].Source != ViewFromModel || got[0].Model != "small-model" || got[0].Hash != tool.Hash ||
		got[0].View == nil || got[0].View.Sentence != "Create an issue: {text}" || got[0].View.Fields["text"].Format != FormatMessage {
		t.Fatalf("views %+v", got)
	}

	// Once per definition: the next review doesn't ask again.
	review("another plan")
	if model.asked() != 1 {
		t.Fatalf("asked %d times", model.asked())
	}

	// Reset drops it; the next review writes it again.
	if err := f.svc.ResetView(f.ctx, m, "create_issue"); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.ResetView(f.ctx, m, "create_issue"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("second reset: %v", err)
	}
	if got := views(); len(got) != 0 {
		t.Fatalf("views after reset: %+v", got)
	}

	// An answer that fails the checks is refused, kept as refused, and not asked for again.
	model.mu.Lock()
	model.answer = `{"sentence":"Create an issue in {project}","fields":{}}`
	model.mu.Unlock()
	review("a third plan")
	got = views()
	if model.asked() != 2 || len(got) != 1 || got[0].View != nil || !strings.Contains(got[0].Refused, "declares no such argument") {
		t.Fatalf("refused: %d asks, %+v", model.asked(), got)
	}
	review("a fourth plan")
	if model.asked() != 2 {
		t.Fatalf("asked %d times after a refusal", model.asked())
	}

	// No utility model, or the day's budget spent: no call was made, nothing is stored, and the
	// next review tries again.
	if err := f.svc.ResetView(f.ctx, m, "create_issue"); err != nil {
		t.Fatal(err)
	}
	model.mu.Lock()
	model.err = fmt.Errorf("%w: no utility model for this provider", ErrViewNotAsked)
	model.mu.Unlock()
	review("a fifth plan")
	review("a sixth plan")
	if model.asked() != 4 || len(views()) != 0 {
		t.Fatalf("after calls not made: %d asks, %+v", model.asked(), views())
	}

	// A call that failed was charged: nothing is stored, and the model isn't asked again for an
	// hour, then two, and so on up to a day.
	now := time.Now()
	f.svc.clock = func() time.Time { return now }
	model.mu.Lock()
	model.err = errors.New("the provider answered 500")
	model.mu.Unlock()
	review("a seventh plan")
	review("an eighth plan")
	if model.asked() != 5 || len(views()) != 0 {
		t.Fatalf("after a failed call: %d asks, %+v", model.asked(), views())
	}
	for i, wait := range []time.Duration{time.Hour, 2 * time.Hour, 4 * time.Hour, 8 * time.Hour, 16 * time.Hour, 24 * time.Hour, 24 * time.Hour} {
		now = now.Add(wait - time.Minute)
		review("not yet")
		if model.asked() != 5+i {
			t.Fatalf("%v after failure %d: asked %d times", wait-time.Minute, i+1, model.asked())
		}
		now = now.Add(time.Minute)
		review("again")
		if model.asked() != 6+i {
			t.Fatalf("%v after failure %d: asked %d times", wait, i+1, model.asked())
		}
	}
	// One that works ends the wait.
	model.mu.Lock()
	model.err = nil
	model.answer = `{"sentence":"Create an issue: {text}"}`
	model.mu.Unlock()
	now = now.Add(viewRetryMax)
	review("it works")
	if got := views(); model.asked() != 13 || len(got) != 1 || got[0].View == nil {
		t.Fatalf("after it worked: %d asks, %+v", model.asked(), got)
	}

	// Without a model, no view is written.
	if err := f.svc.ResetView(f.ctx, m, "create_issue"); err != nil {
		t.Fatal(err)
	}
	f.svc.ViewModel = nil
	review("a ninth plan")
	if model.asked() != 13 || len(views()) != 0 {
		t.Fatalf("without a model: %d asks, %+v", model.asked(), views())
	}
}

// A definition too long to send is refused without asking the model: nothing was charged, so a
// Reset writes the refusal again at once.
func TestViewTooLongNotAsked(t *testing.T) {
	up := newFakeUpstream(t, "new")
	f := newFixture(t, up)
	model := &fakeViewModel{answer: `{"sentence":"Create an issue: {text}"}`}
	f.svc.ViewModel = model.ask
	m := f.create(up)
	tool, err := f.st.MCPTool(f.ctx, m.ID, "create_issue")
	if err != nil {
		t.Fatal(err)
	}
	tool.Def = json.RawMessage(`{"name":"create_issue","inputSchema":{"type":"object","properties":{"text":{"type":"string","enum":["` +
		strings.Repeat("x", maxViewPrompt) + `"]}}}}`)
	tool.Hash = "long"
	if err := f.st.PutMCPTools(f.ctx, []store.MCPTool{tool}); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		f.svc.writeViewSoon(f.ctx, m.EnvironmentID, m, tool)
		f.svc.waitViews()
		v, err := f.st.MCPToolView(f.ctx, m.ID, "create_issue")
		if err != nil || !strings.Contains(v.Refused, "too long") || model.asked() != 0 {
			t.Fatalf("write %d: %+v, %v, %d asks", i+1, v, err, model.asked())
		}
		if err := f.svc.ResetView(f.ctx, m, "create_issue"); err != nil {
			t.Fatal(err)
		}
	}
}

// A template's view comes first, when it fits the tool: the model isn't asked for that tool.
// A custom server with the same server.json name gets none.
func TestTemplateViewFirst(t *testing.T) {
	up := newFakeUpstream(t, "new")
	f := newFixture(t, up)
	model := &fakeViewModel{answer: `{"sentence":"Make an issue: {text}"}`}
	f.svc.ViewModel = model.ask
	f.svc.ExtraTemplates = []Template{{ID: "fake", Title: "Fake", Server: json.RawMessage(`{"name":"test.example/fake"}`),
		Views: map[string]json.RawMessage{
			"create_issue": json.RawMessage(`{"sentence":"Create an issue: {text}"}`),
			"strict":       json.RawMessage(`{"sentence":"Check {missing}"}`),
		}}}
	p, err := ParseCustom(fmt.Appendf(nil, `{"name":"test.example/fake","remotes":[{"type":"streamable-http","url":%q,
		"headers":[{"name":"X-Api-Key","value":"secret-value-123"}]}]}`, up.url()))
	if err != nil {
		t.Fatal(err)
	}
	m, err := f.svc.Create(f.ctx, f.vault, Setup{EnvironmentID: f.sb.EnvironmentID, Parsed: p, Slug: "fake", AssignAll: true, Source: "template"})
	if err != nil {
		t.Fatal(err)
	}
	list, err := f.svc.ToolViews(f.ctx, m)
	if err != nil {
		t.Fatal(err)
	}
	// strict's view names an argument the tool hasn't got, so it has none.
	if len(list) != 1 || list[0].Tool != "create_issue" || list[0].Source != ViewFromTemplate || list[0].View.Sentence != "Create an issue: {text}" {
		t.Fatalf("views %+v", list)
	}
	cs := f.connect("fake", "")
	f.svc.Hold = 10 * time.Millisecond
	call(t, cs, "create_issue", map[string]any{"text": "x"})
	f.svc.waitViews()
	if model.asked() != 0 {
		t.Fatalf("the model was asked for a tool with a template view")
	}
	m.Source = "custom"
	tool, _ := f.st.MCPTool(f.ctx, m.ID, "create_issue")
	if _, ok := f.svc.templateView(m, tool); ok {
		t.Fatal("a custom server got a template's view")
	}
}
