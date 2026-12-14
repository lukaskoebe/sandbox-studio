package mcp

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// Edits and drafts of a call (docs/mcp.md#editing-a-call). The user may change a call's
// arguments on its card before allowing it, and an agent may draft a call for the user to fill
// in (`studio mcp --draft`). The browser sends only what changed, as a JSON Patch, never the
// whole object: a value it didn't touch, such as a 64-bit ID it can't hold exactly, runs as the
// agent gave it. Studio applies the patch to the arguments on the card, checks the result
// against the tool's pinned schema, keeps both, and tells the agent what changed.

// PatchOp is one change of a call's arguments: a JSON Patch (RFC 6902) operation of three
// kinds, at a JSON Pointer (RFC 6901) into the arguments.
type PatchOp struct {
	Op    string          `json:"op" enum:"replace,add,remove"`
	Path  string          `json:"path" maxLength:"1024" doc:"A JSON Pointer into the arguments, as /title or /labels/0; /labels/- adds at a list's end"`
	Value json.RawMessage `json:"value,omitempty" doc:"The new value, for replace and add"`
}

// ArgChange is a change the user made, as the card and the agent read it.
type ArgChange = agentproto.ArgChange

// CallEdit is what the agent hears of a call the user edited before it ran.
type CallEdit struct {
	Approval  string          `json:"approval"`
	Changes   []ArgChange     `json:"changes"`
	Arguments json.RawMessage `json:"arguments" doc:"The arguments the call ran with"`
	Note      string          `json:"note,omitempty" doc:"The user's note with the edit"`
}

// Bounds of an edit.
const (
	maxPatchOps   = 200
	maxPatchValue = 256 << 10
	maxEditedArgs = 1 << 20
)

// editError is an edit Studio refuses, said for the user; the API answers it as an invalid
// decision.
type editError struct{ msg string }

func (e editError) Error() string        { return e.msg }
func (e editError) Is(target error) bool { return target == ErrAction }

func refuseEdit(format string, args ...any) error {
	return editError{fmt.Sprintf(format, args...)}
}

// editCall applies the user's patch to the call on card p: against the tool as the card shows
// it (its definition unchanged and not turned off), checked against its schema, with no
// secret's value typed in. p then holds the arguments the call runs with, the agent's in Asked,
// and the changes; a patch that changes nothing leaves p as it was.
func (s *Service) editCall(ctx context.Context, envID string, p *CallPayload, ops []PatchOp, note string) error {
	if len(ops) == 0 {
		return nil
	}
	if len(ops) > maxPatchOps {
		return refuseEdit("an edit makes at most %d changes", maxPatchOps)
	}
	t, err := s.Store.MCPTool(ctx, p.MCPID, p.Tool)
	if errors.Is(err, store.ErrNotFound) || err == nil && t.State == store.MCPToolRemoved {
		return refuseEdit("%s no longer lists %s", p.Slug, p.Tool)
	}
	if err != nil {
		return err
	}
	if t.Policy == store.MCPOff {
		return refuseEdit("%s is turned off in Studio", p.Tool)
	}
	if t.Hash != p.ToolHash {
		return refuseEdit("the definition of %s changed since the call was made, so an edit can't be checked against it: deny the call, "+
			"and the agent makes it again", p.Tool)
	}
	schema := inputSchemaOf(t.Def)
	next, changes, err := applyPatch(p.Arguments, ops, schema)
	if err != nil {
		return err
	}
	if bytes.Equal(next, p.Arguments) {
		return nil
	}
	if err := validateArgs(t.Def, next); err != nil {
		return err
	}
	if err := s.noSecretIn(ctx, envID, ops); err != nil {
		return err
	}
	p.Asked, p.Arguments, p.Edited, p.Changes = p.Arguments, next, true, changes
	p.Note = strings.TrimSpace(note)
	return nil
}

// applyPatch applies ops to a call's arguments, in order, and returns them as canonical JSON
// with the changes made. Numbers stay as written: a value the patch doesn't touch keeps every
// digit. A path that isn't in the arguments, or for an add one the schema doesn't declare, is
// refused, as is a change of a field that looks like a secret, and a value that holds one, by
// its name or its schema, at any depth.
func applyPatch(args json.RawMessage, ops []PatchOp, schema map[string]any) (json.RawMessage, []ArgChange, error) {
	var doc any
	if err := decodeExact(args, &doc); err != nil {
		return nil, nil, fmt.Errorf("the call's arguments: %w", err)
	}
	if _, ok := doc.(map[string]any); !ok {
		return nil, nil, refuseEdit("the call's arguments aren't an object")
	}
	var changes []ArgChange
	for _, op := range ops {
		switch op.Op {
		case "replace", "add", "remove":
		default:
			return nil, nil, refuseEdit("an edit replaces, adds or removes a value, not %q", op.Op)
		}
		tokens, err := pointerTokens(op.Path)
		if err != nil {
			return nil, nil, err
		}
		var value any
		if op.Op != "remove" {
			if len(op.Value) == 0 {
				return nil, nil, refuseEdit("%s at %s needs a value", op.Op, op.Path)
			}
			if len(op.Value) > maxPatchValue {
				return nil, nil, refuseEdit("the value at %s is longer than %d KiB", op.Path, maxPatchValue>>10)
			}
			if err := decodeExact(op.Value, &value); err != nil {
				return nil, nil, refuseEdit("the value at %s isn't JSON: %v", op.Path, err)
			}
			if k := secretKeyIn(value); k != "" {
				return nil, nil, refuseEdit("the value at %s has a field %q, which looks like a secret: Studio keeps secrets out of a call's arguments", op.Path, k)
			}
		}
		e := patchStep{op: op.Op, value: value}
		if doc, err = e.apply(doc, tokens, schemasOf(schema, schema), ""); err != nil {
			return nil, nil, err
		}
		c := ArgChange{Op: op.Op, Path: e.at}
		if e.had {
			if c.Before, err = canonicalValue(e.before); err != nil {
				return nil, nil, err
			}
		}
		if op.Op != "remove" {
			if c.After, err = canonicalValue(value); err != nil {
				return nil, nil, err
			}
		}
		if e.had && c.Op == "add" {
			c.Op = "replace" // an add of a member that is there replaces it (RFC 6902)
		}
		if c.Op != "replace" || !bytes.Equal(c.Before, c.After) {
			changes = append(changes, c)
		}
	}
	out, err := canonicalValue(doc)
	if err != nil {
		return nil, nil, err
	}
	if len(out) > maxEditedArgs {
		return nil, nil, refuseEdit("the edited arguments are longer than %d MiB", maxEditedArgs>>20)
	}
	return out, changes, nil
}

// patchStep is one operation on its way down the arguments: what it does, and once done, the
// value it replaced or removed and where it applied.
type patchStep struct {
	op     string
	value  any
	before any
	had    bool
	at     string // the path it applied at, with an add's - as the index it took
}

// apply applies the step at tokens below node, whose schemas are schema (none if unknown), and
// returns node as changed. at is node's own path. A value it sets may hold no field its schema
// marks a secret, at any depth.
func (e *patchStep) apply(node any, tokens []string, schema argSchemas, at string) (any, error) {
	tok := tokens[0]
	here := at + "/" + escapeToken(tok)
	switch n := node.(type) {
	case map[string]any:
		if secretLike(tok) {
			return nil, refuseEdit("%s looks like a secret, so it can't be edited on the card: Studio keeps secrets in Secrets", here)
		}
		child := schema.member(tok)
		if len(tokens) > 1 {
			v, ok := n[tok]
			if !ok {
				return nil, refuseEdit("the arguments have no %s", here)
			}
			next, err := e.apply(v, tokens[1:], child, here)
			if err != nil {
				return nil, err
			}
			n[tok] = next
			return n, nil
		}
		if child.secret() {
			return nil, refuseEdit("%s is a secret field, so it can't be edited on the card: Studio keeps secrets in Secrets", here)
		}
		v, ok := n[tok]
		switch {
		case !ok && e.op != "add":
			return nil, refuseEdit("the arguments have no %s", here)
		case !ok && !child.declared():
			return nil, refuseEdit("%s is no argument the tool's schema has", here)
		}
		if err := e.noSecretField(child, here); err != nil {
			return nil, err
		}
		e.before, e.had, e.at = v, ok, here
		if e.op == "remove" {
			delete(n, tok)
		} else {
			n[tok] = e.value
		}
		return n, nil
	case []any:
		child := schema.items()
		last := len(tokens) == 1
		i, err := arrayIndex(tok, len(n), last && e.op == "add")
		if err != nil {
			return nil, refuseEdit("%s: %v", here, err)
		}
		if !last {
			next, err := e.apply(n[i], tokens[1:], child, here)
			if err != nil {
				return nil, err
			}
			n[i] = next
			return n, nil
		}
		if child.secret() {
			return nil, refuseEdit("%s is a secret field, so it can't be edited on the card", here)
		}
		e.at = at + "/" + strconv.Itoa(i)
		if err := e.noSecretField(child, e.at); err != nil {
			return nil, err
		}
		switch e.op {
		case "replace":
			e.before, e.had = n[i], true
			n[i] = e.value
			return n, nil
		case "remove":
			e.before, e.had = n[i], true
			return append(n[:i:i], n[i+1:]...), nil
		}
		out := make([]any, 0, len(n)+1)
		out = append(out, n[:i]...)
		out = append(out, e.value)
		return append(out, n[i:]...), nil
	}
	return nil, refuseEdit("the arguments have no %s", here)
}

// arrayIndex reads a pointer's token into a list of n items: an index in it, or for an add,
// one past its end or - for the end.
func arrayIndex(tok string, n int, add bool) (int, error) {
	if add && tok == "-" {
		return n, nil
	}
	i, err := strconv.Atoi(tok)
	if err != nil || i < 0 || tok != strconv.Itoa(i) {
		return 0, fmt.Errorf("%q is no index of a list", tok)
	}
	if i > n || i == n && !add {
		return 0, fmt.Errorf("the list has %d items", n)
	}
	return i, nil
}

// pointerTokens splits a JSON Pointer into its unescaped tokens. The empty pointer, the
// arguments as a whole, is refused: an edit changes fields.
func pointerTokens(p string) ([]string, error) {
	if p == "" {
		return nil, refuseEdit("an edit changes the arguments' fields, not the whole of them")
	}
	if !strings.HasPrefix(p, "/") {
		return nil, refuseEdit("%q is no JSON Pointer: it starts with /", p)
	}
	parts := strings.Split(p[1:], "/")
	for i, t := range parts {
		if strings.Contains(strings.ReplaceAll(strings.ReplaceAll(t, "~0", ""), "~1", ""), "~") {
			return nil, refuseEdit("%q has a ~ that isn't ~0 or ~1", p)
		}
		parts[i] = strings.ReplaceAll(strings.ReplaceAll(t, "~1", "/"), "~0", "~")
	}
	return parts, nil
}

func escapeToken(t string) string {
	return strings.ReplaceAll(strings.ReplaceAll(t, "~", "~0"), "/", "~1")
}

// decodeExact decodes one JSON value with its numbers as written.
func decodeExact(raw []byte, v *any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("more than one value")
	}
	return nil
}

func canonicalValue(v any) (json.RawMessage, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return canonical(raw)
}

// inputSchemaOf is a pinned definition's input schema, decoded; nil if it has none.
func inputSchemaOf(def json.RawMessage) map[string]any {
	var d struct {
		InputSchema map[string]any `json:"inputSchema"`
	}
	_ = json.Unmarshal(def, &d)
	return d.InputSchema
}

// propertySchema is the schema of an object's member, where the object's schema declares it.
func propertySchema(schema map[string]any, name string) map[string]any {
	props, _ := schema["properties"].(map[string]any)
	p, _ := props[name].(map[string]any)
	return p
}

// itemSchema is the schema of a list's items, where it is one schema for them all.
func itemSchema(schema map[string]any) map[string]any {
	p, _ := schema["items"].(map[string]any)
	return p
}

// secretSchema tells whether a field's schema marks it a secret: format password, or
// writeOnly.
func secretSchema(schema map[string]any) bool {
	return schema["format"] == "password" || schema["writeOnly"] == true
}

// argSchemas are the schemas that may apply at a place in a call's arguments, to tell whether
// the place is a secret's: the one a property or the items declare, with what a local $ref in
// it names and its allOf, anyOf and oneOf branches, followed. A $ref Studio can't follow, such
// as one to another document, stays as it is: the place is declared, but only a field's name
// can mark it a secret (secretLike). The web's form shows a field under a $ref or a branch read
// only, so this never refuses what it lets the user change.
type argSchemas struct {
	root map[string]any // the input schema, which a local $ref points into
	list []map[string]any
}

// Bounds of following a schema: how deep $refs and branches go, and how many schemas a place
// may have.
const (
	maxSchemaDepth = 32
	maxSchemaList  = 256
)

// schemasOf is the schemas of a place whose own schema is s, in root.
func schemasOf(root, s map[string]any) argSchemas {
	out := argSchemas{root: root}
	if s == nil {
		return out
	}
	followed := map[string]bool{}
	var walk func(s map[string]any, depth int)
	walk = func(s map[string]any, depth int) {
		if depth > maxSchemaDepth || len(out.list) >= maxSchemaList {
			return
		}
		out.list = append(out.list, s)
		if ref, ok := s["$ref"].(string); ok && !followed[ref] {
			followed[ref] = true
			if target := refTarget(root, ref); target != nil {
				walk(target, depth+1)
			}
		}
		for _, k := range []string{"allOf", "anyOf", "oneOf"} {
			branches, _ := s[k].([]any)
			for _, b := range branches {
				if b, ok := b.(map[string]any); ok {
					walk(b, depth+1)
				}
			}
		}
	}
	walk(s, 0)
	return out
}

// refTarget is the schema a local $ref names in root, as #/$defs/Address; nil for one Studio
// can't follow.
func refTarget(root map[string]any, ref string) map[string]any {
	if ref == "#" {
		return root
	}
	if !strings.HasPrefix(ref, "#/") {
		return nil
	}
	var at any = root
	for _, tok := range strings.Split(ref[2:], "/") {
		tok, err := url.PathUnescape(tok) // a fragment is URI-escaped
		if err != nil {
			return nil
		}
		tok = strings.ReplaceAll(strings.ReplaceAll(tok, "~1", "/"), "~0", "~")
		switch n := at.(type) {
		case map[string]any:
			at = n[tok]
		case []any:
			i, err := strconv.Atoi(tok)
			if err != nil || i < 0 || i >= len(n) {
				return nil
			}
			at = n[i]
		default:
			return nil
		}
	}
	m, _ := at.(map[string]any)
	return m
}

// add adds the schemas of a place whose own schema is s, up to maxSchemaList.
func (a *argSchemas) add(s map[string]any) {
	if s == nil || len(a.list) >= maxSchemaList {
		return
	}
	more := schemasOf(a.root, s).list
	a.list = append(a.list, more[:min(len(more), maxSchemaList-len(a.list))]...)
}

// member is the schemas of an object's member name.
func (a argSchemas) member(name string) argSchemas {
	out := argSchemas{root: a.root}
	for _, s := range a.list {
		out.add(propertySchema(s, name))
	}
	return out
}

// items is the schemas of a list's items: the one for them all, and those of a tuple's places,
// any of which an item may be under.
func (a argSchemas) items() argSchemas {
	out := argSchemas{root: a.root}
	for _, s := range a.list {
		out.add(itemSchema(s))
		for _, k := range []string{"prefixItems", "items"} {
			tuple, _ := s[k].([]any)
			for _, p := range tuple {
				p, _ := p.(map[string]any)
				out.add(p)
			}
		}
	}
	return out
}

// declared tells whether the schema declares the place at all.
func (a argSchemas) declared() bool { return len(a.list) > 0 }

// secret tells whether any of the place's schemas marks it a secret.
func (a argSchemas) secret() bool { return slices.ContainsFunc(a.list, secretSchema) }

// secretIn is the path of the first field inside v, at any depth, whose schema marks it a
// secret, v being at path at; "" when none does.
func (a argSchemas) secretIn(v any, at string) string {
	if !a.declared() {
		return ""
	}
	switch v := v.(type) {
	case map[string]any:
		for _, k := range slices.Sorted(maps.Keys(v)) {
			child, here := a.member(k), at+"/"+escapeToken(k)
			if child.secret() {
				return here
			}
			if p := child.secretIn(v[k], here); p != "" {
				return p
			}
		}
	case []any:
		child := a.items()
		for i, c := range v {
			here := at + "/" + strconv.Itoa(i)
			if child.secret() {
				return here
			}
			if p := child.secretIn(c, here); p != "" {
				return p
			}
		}
	}
	return ""
}

// noSecretField refuses a value the step sets at here, whose schemas are those of the place,
// that holds a field the schema marks a secret, such as {"pass": …} for a connection whose pass
// is format password.
func (e *patchStep) noSecretField(place argSchemas, here string) error {
	if e.op == "remove" {
		return nil
	}
	if p := place.secretIn(e.value, here); p != "" {
		return refuseEdit("%s is a secret field, so it can't be set on the card: Studio keeps secrets in Secrets", p)
	}
	return nil
}

var (
	camelLower = regexp.MustCompile(`([a-z0-9])([A-Z])`)
	camelUpper = regexp.MustCompile(`([A-Z]+)([A-Z][a-z])`)
)

// secretLike tells whether a field's name looks like a secret's: a word of it is key, token,
// secret or password, as api_key, apiKey, accessToken or client_secret. The web's form has the
// same rule (web/src/lib/json-patch.ts), so a field it shows locked is refused here too.
func secretLike(name string) bool {
	for _, w := range nameWords(name) {
		switch {
		case w == "key", w == "apikey", w == "privatekey", w == "secretkey", w == "accesskey",
			strings.HasSuffix(w, "token"),
			strings.Contains(w, "secret"), strings.Contains(w, "password"), w == "passwd", w == "passphrase":
			return true
		}
	}
	return false
}

// nameWords are the words of a name, lower case: api_key, apiKey and X-Api-Key are api key.
func nameWords(name string) []string {
	spaced := camelUpper.ReplaceAllString(camelLower.ReplaceAllString(name, "${1} ${2}"), "${1} ${2}")
	words := strings.FieldsFunc(spaced, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9')
	})
	for i, w := range words {
		words[i] = strings.ToLower(w)
	}
	return words
}

// secretKeyIn is the first member name of a value, at any depth, that looks like a secret's.
func secretKeyIn(v any) string {
	switch v := v.(type) {
	case map[string]any:
		for k, c := range v {
			if secretLike(k) {
				return k
			}
			if s := secretKeyIn(c); s != "" {
				return s
			}
		}
	case []any:
		for _, c := range v {
			if s := secretKeyIn(c); s != "" {
				return s
			}
		}
	}
	return ""
}

// supportedSchemas are the $schema values the validator reads; another is checked as 2020-12.
var supportedSchemas = map[string]bool{"": true, "http://json-schema.org/draft-07/schema#": true, "https://json-schema.org/draft-07/schema#": true,
	"https://json-schema.org/draft/2020-12/schema": true}

// validateArgs checks arguments against a pinned definition's input schema.
func validateArgs(def json.RawMessage, args json.RawMessage) error {
	var d struct {
		InputSchema json.RawMessage `json:"inputSchema"`
	}
	if err := json.Unmarshal(def, &d); err != nil {
		return err
	}
	if len(d.InputSchema) == 0 || string(d.InputSchema) == "null" {
		return nil
	}
	var sch jsonschema.Schema
	if err := json.Unmarshal(d.InputSchema, &sch); err != nil {
		return refuseEdit("Studio can't read the tool's schema to check the edit: %v", err)
	}
	if !supportedSchemas[sch.Schema] {
		sch.Schema = ""
	}
	rs, err := sch.Resolve(nil)
	if err != nil {
		return refuseEdit("Studio can't check an edit against the tool's schema: %v", err)
	}
	// The validator reads numbers as Go's: a json.Number would be a string to it.
	var inst any
	if err := json.Unmarshal(args, &inst); err != nil {
		return err
	}
	if err := rs.Validate(inst); err != nil {
		return refuseEdit("the edited arguments don't fit the tool's schema: %v", err)
	}
	return nil
}

// noSecretIn refuses an edit that types an environment secret's value into the arguments,
// where the agent reads it. The value is compared in the host only: never logged or answered.
func (s *Service) noSecretIn(ctx context.Context, envID string, ops []PatchOp) error {
	var texts []string
	for _, op := range ops {
		var v any
		if op.Op != "remove" && json.Unmarshal(op.Value, &v) == nil {
			texts = appendStrings(texts, v)
		}
	}
	if len(texts) == 0 || s.Vault == nil {
		return nil
	}
	list, err := s.Store.Secrets(ctx, envID)
	if err != nil {
		return err
	}
	for _, sec := range list {
		value, err := s.Vault.Value(ctx, envID, sec.ID)
		if err != nil || value == "" {
			continue
		}
		for _, t := range texts {
			if subtle.ConstantTimeCompare([]byte(t), []byte(value)) == 1 || len(value) >= 8 && strings.Contains(t, value) {
				return refuseEdit("a value you typed is the secret %s: the agent reads a call's arguments, so Studio keeps secrets out of them. "+
					"The server gets its credentials from its settings", sec.Name)
			}
		}
	}
	return nil
}

// appendStrings adds the strings in v, at any depth, to list.
func appendStrings(list []string, v any) []string {
	switch v := v.(type) {
	case string:
		return append(list, v)
	case map[string]any:
		for _, c := range v {
			list = appendStrings(list, c)
		}
	case []any:
		for _, c := range v {
			list = appendStrings(list, c)
		}
	}
	return list
}

// edit is what the agent hears of an edited call on card a, or nil for one as the agent made it.
func (p CallPayload) edit(id string) *CallEdit {
	if !p.Edited {
		return nil
	}
	return &CallEdit{Approval: id, Changes: p.Changes, Arguments: p.Arguments, Note: p.Note}
}

// editText says an edit in words, for an agent that reads the call's answer only.
func editText(e *CallEdit) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Studio: the user edited this call before it ran (approval %s).", e.Approval)
	for _, c := range e.Changes {
		b.WriteString("\n- " + c.String())
	}
	if e.Note != "" {
		b.WriteString("\nTheir note: " + e.Note)
	}
	fmt.Fprintf(&b, "\nIt ran with: %s\nThe server's answer follows.", e.Arguments)
	return b.String()
}

// withEdit puts what the user changed before a result, for the agent: a copy of res whose
// first content says it.
func withEdit(res *sdk.CallToolResult, e *CallEdit) *sdk.CallToolResult {
	if res == nil || e == nil {
		return res
	}
	out := *res
	out.Content = append([]sdk.Content{&sdk.TextContent{Text: editText(e)}}, res.Content...)
	return &out
}
