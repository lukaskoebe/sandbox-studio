package agentmem

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/lukaskoebe/sandbox-studio/internal/integrations"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/memory"
	"github.com/lukaskoebe/sandbox-studio/internal/memrepo"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

type tool func(s *Service, ctx context.Context, c caller, params json.RawMessage) (any, error)

var tools = map[string]tool{
	agentproto.MethodMemorySearch: (*Service).toolSearch,
	agentproto.MethodMemoryGet:    (*Service).toolGet,
	agentproto.MethodRemember:     (*Service).toolRemember,
	agentproto.MethodShare:        (*Service).toolShare,
	agentproto.MethodCorrect:      (*Service).toolCorrect,
	agentproto.MethodForget:       (*Service).toolForget,
	agentproto.MethodMemoryPage:   (*Service).toolPage,
}

// decode reads tool arguments strictly: unknown fields, such as a teammate or scope the
// agent made up, are refused rather than ignored, with the fields the tool takes.
func decode(params json.RawMessage, v any) error {
	if err := integrations.DecodeArgs(params, v); err != nil {
		return userErrorf("invalid arguments: %v", err)
	}
	return nil
}

// readable reports whether the caller may read something of scope.
func (c caller) readable(scope string) bool { return scope == memory.SharedScope || scope == c.scope }

// hitView is a search hit as a tool returns it.
type hitView struct {
	Type     string  `json:"type"`
	ID       string  `json:"id"`
	Scope    string  `json:"scope"`
	Slug     string  `json:"slug,omitempty"`
	Text     string  `json:"text"`
	Kind     string  `json:"kind,omitempty"`
	Tier     string  `json:"tier"`
	Disputed bool    `json:"disputed,omitempty"`
	Score    float64 `json:"score"`
	Why      string  `json:"why"`
	Page     string  `json:"page,omitempty"` // a fact's: the page of its entity, when there is one
}

func (s *Service) toolSearch(ctx context.Context, c caller, params json.RawMessage) (any, error) {
	var in struct {
		Query string `json:"query"`
		Limit int    `json:"limit"`
	}
	if err := decode(params, &in); err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.Query) == "" {
		return nil, userErrorf("query is empty")
	}
	if in.Limit <= 0 || in.Limit > 20 {
		in.Limit = 8
	}
	hits, err := s.Memory.Search(ctx, c.env, memory.SearchRequest{Query: truncate(in.Query, 2000), Teammate: c.teammate.ID, Limit: in.Limit})
	if err != nil {
		return nil, err
	}
	out := []hitView{}
	for _, h := range hits {
		if !c.readable(h.Scope) { // Search is already scoped; this is a second lock
			continue
		}
		v := hitView{Type: h.Type, ID: h.ID, Scope: scopeLabel(h.Scope), Text: h.Snippet, Tier: h.Why.Tier, Disputed: h.Disputed, Score: h.Score, Why: h.Why.Summary}
		if h.Fact != nil {
			v.Text, v.Kind = h.Fact.Text, h.Fact.Kind
			if slug := memory.FactPageSlug(*h.Fact); slug != "" {
				for _, scope := range []string{h.Fact.Scope, memory.SharedScope} {
					if _, err := s.Memory.PageBySlug(ctx, c.env, scope, slug); err == nil {
						v.Page = slug
						break
					}
				}
			}
		}
		if h.Page != nil {
			v.Slug = h.Page.Slug
		}
		out = append(out, v)
	}
	se, _ := s.latestSession(ctx, c)
	s.log(ctx, c, se.id, entry{kind: LogTool, summary: fmt.Sprintf("memory_search %q: %d hits", truncate(in.Query, 80), len(out))})
	return map[string]any{"hits": out}, nil
}

func (s *Service) toolGet(ctx context.Context, c caller, params json.RawMessage) (any, error) {
	var in struct {
		ID   string `json:"id"`
		Slug string `json:"slug"`
	}
	if err := decode(params, &in); err != nil {
		return nil, err
	}
	notFound := userErrorf("not found in your memory or the shared memory")
	se, _ := s.latestSession(ctx, c)
	switch {
	case in.ID != "":
		if f, err := s.Memory.Fact(ctx, c.env, in.ID); err == nil {
			if !c.readable(f.Scope) {
				return nil, notFound
			}
			s.log(ctx, c, se.id, entry{kind: LogTool, itemType: "fact", itemID: f.ID, summary: "memory_get fact"})
			return f, nil
		} else if !errors.Is(err, memory.ErrNotFound) {
			return nil, err
		}
		p, err := s.Memory.Page(ctx, c.env, in.ID)
		if errors.Is(err, memory.ErrNotFound) || (err == nil && !c.readable(p.Scope)) {
			return nil, notFound
		}
		if err != nil {
			return nil, err
		}
		s.log(ctx, c, se.id, entry{kind: LogTool, itemType: "page", itemID: p.ID, summary: "memory_get page " + p.Slug})
		return c.pageView(p), nil
	case in.Slug != "":
		for _, scope := range []string{c.scope, memory.SharedScope} {
			p, err := s.Memory.PageBySlug(ctx, c.env, scope, in.Slug)
			if errors.Is(err, memory.ErrNotFound) {
				continue
			}
			if err != nil {
				return nil, err
			}
			full, err := s.Memory.Page(ctx, c.env, p.ID)
			if err != nil {
				return nil, err
			}
			s.log(ctx, c, se.id, entry{kind: LogTool, itemType: "page", itemID: p.ID, summary: "memory_get page " + p.Slug})
			return c.pageView(full), nil
		}
		return nil, notFound
	}
	return nil, userErrorf("give id or slug")
}

// pageView is a page as memory_get returns it: one hop out, the pages it links to and the
// pages and facts that link to it, each with a line of its text, so the teammate can follow a
// link with one more memory_get. A shared page's links from another teammate's memory are
// left out. Its timeline and compiled truth are capped (memory.Page.ForAgent): the answer
// stays in the agent's context, and the page's file in ~/memory has the whole.
func (c caller) pageView(p memory.Page) memory.AgentPage {
	p.LinkedFrom = slices.DeleteFunc(p.LinkedFrom, func(b memory.Backlink) bool { return !c.readable(b.Scope) })
	p.Links = slices.DeleteFunc(p.Links, func(l memory.PageLink) bool { return l.Exists && !c.readable(l.Scope) })
	if len(p.LinkedFrom) > 20 {
		p.LinkedFrom = p.LinkedFrom[:20]
	}
	if memrepo.InRepository(c.teammate) {
		return p.ForAgentInRepo()
	}
	return p.ForAgent()
}

// candidate is a fact to write, from a tool or from extraction.
type candidate struct {
	Text      string
	Kind      string
	Entities  []string
	Attribute string
	Tier      string
	Evidence  string
}

var entityUnsafe = regexp.MustCompile(`[^a-z0-9._/-]+`)

// entityID normalizes a free-form entity name: "Acme API" → "acme-api".
func entityID(name string) string {
	e := entityUnsafe.ReplaceAllString(strings.ToLower(strings.TrimSpace(name)), "-")
	return truncate(strings.Trim(e, "-./"), 64)
}

func (s *Service) toolRemember(ctx context.Context, c caller, params json.RawMessage) (any, error) {
	var in struct {
		Text     string `json:"text" also:"content"`
		Kind     string `json:"kind"`
		Entity   string `json:"entity"`
		Scope    string `json:"scope"`
		Source   string `json:"source"`
		Evidence string `json:"evidence"`
	}
	if err := decode(params, &in); err != nil {
		return nil, err
	}
	switch in.Source {
	case "", memory.TierInferred:
		in.Source = memory.TierInferred
	case memory.TierUser:
		// The agent's word that the user said it proves nothing, and the user tier outranks
		// the rest, so it is kept as inferred. Extraction raises it once the user's own words
		// say it, as a duplicate keeps the better tier.
		in.Source = memory.TierInferred
	case memory.TierVerified:
	default:
		return nil, userErrorf("source must be user, verified or inferred")
	}
	cand := candidate{Text: strings.TrimSpace(in.Text), Kind: in.Kind, Tier: in.Source, Evidence: truncate(in.Evidence, 500)}
	if e := entityID(in.Entity); e != "" {
		cand.Entities = []string{e}
	}
	if err := cand.check(); err != nil {
		return nil, err
	}
	se, err := s.latestSession(ctx, c)
	if err != nil {
		return nil, err
	}
	switch in.Scope {
	// persona is the scope's name before teammates were renamed, still sent by a
	// `studio-agent mcp` that an older Studio started.
	case "", "teammate", "persona":
	case "shared":
		return s.requestShare(ctx, c, se, shareRequest{Text: cand.Text, Kind: cand.Kind, EntityIDs: cand.Entities, Tier: cand.Tier, Evidence: cand.Evidence})
	default:
		return nil, userErrorf("scope must be teammate or shared")
	}
	f, how, err := s.write(ctx, c, se, cand, "remember")
	if err != nil {
		return nil, err
	}
	out := map[string]any{"fact": f, "result": how}
	s.addFile(ctx, c, f.ID, out)
	return out, nil
}

// addFile tells the agent, for a teammate whose memory lives in its repository, which file the
// fact is in now, and that it was committed: a git pull in ~/studio brings it.
func (s *Service) addFile(ctx context.Context, c caller, id string, out map[string]any) {
	if !memrepo.InRepository(c.teammate) {
		return
	}
	if f, err := s.Memory.Fact(ctx, c.env, id); err == nil && f.RepoPath != "" {
		out["file"] = "~/" + agentproto.StudioDir + "/" + f.RepoPath
		out["committed"] = "Studio committed it to main; git pull in ~/" + agentproto.StudioDir + " brings it"
	}
}

func (cand *candidate) check() error {
	if cand.Text == "" || len([]rune(cand.Text)) > 2000 {
		return userErrorf("text must have 1 to 2000 characters")
	}
	switch cand.Kind {
	case memory.KindPreference, memory.KindDecision, memory.KindFact, memory.KindProcedure, memory.KindEvent:
	default:
		return userErrorf("kind must be preference, decision, fact, procedure or event")
	}
	if secretLike.MatchString(cand.Text) || secretLike.MatchString(cand.Evidence) {
		return userErrorf("that looks like a credential; memory never stores secrets")
	}
	return nil
}

// secretLike matches API keys and Studio's placeholders, which memory never keeps.
var secretLike = memory.CredentialLike

// writeWhy is the log's reason for a write.
type writeWhy struct {
	Via      string `json:"via"` // remember or extraction
	Tier     string `json:"tier"`
	Evidence string `json:"evidence,omitempty"`
	Dedupe   string `json:"dedupe,omitempty"`
}

// write saves cand in the caller's scope, or reinforces a fact it duplicates.
func (s *Service) write(ctx context.Context, c caller, se session, cand candidate, via string) (memory.Fact, string, error) {
	o := memory.Origin{Tier: cand.Tier, AuthorTeammate: c.teammate.ID, SessionRef: se.ref, Evidence: cand.Evidence}
	dup, reason, err := s.duplicate(ctx, c.env, c.scope, cand)
	if err != nil {
		return memory.Fact{}, "", err
	}
	why := writeWhy{Via: via, Tier: cand.Tier, Evidence: truncate(cand.Evidence, 300), Dedupe: reason}
	if dup != nil {
		f, err := s.Memory.Reinforce(ctx, c.env, dup.ID, o)
		if err != nil {
			return f, "", err
		}
		s.log(ctx, c, se.id, entry{kind: LogWrite, itemType: "fact", itemID: f.ID, why: why, summary: via + " reinforced: " + f.Text})
		return f, "reinforced an existing fact (" + reason + ")", nil
	}
	f, err := s.Memory.CreateFact(ctx, c.env, memory.FactInput{Scope: c.scope, Kind: cand.Kind, EntityIDs: cand.Entities, Attribute: cand.Attribute, Text: cand.Text}, o)
	if err != nil {
		return f, "", err
	}
	s.log(ctx, c, se.id, entry{kind: LogWrite, itemType: "fact", itemID: f.ID, why: why, summary: via + " saved (" + f.Tier + "): " + f.Text})
	return f, "saved", nil
}

// ownFact returns a fact of the caller's own scope; others' facts look like missing ones.
func (s *Service) ownFact(ctx context.Context, c caller, id string) (memory.Fact, error) {
	f, err := s.Memory.Fact(ctx, c.env, id)
	if errors.Is(err, memory.ErrNotFound) || (err == nil && f.Scope != c.scope) {
		return f, userErrorf("fact %s is not in your memory; you can only change your own facts", id)
	}
	return f, err
}

func (s *Service) toolCorrect(ctx context.Context, c caller, params json.RawMessage) (any, error) {
	var in struct {
		FactID string `json:"fact_id"`
		Text   string `json:"text" also:"content"`
	}
	if err := decode(params, &in); err != nil {
		return nil, err
	}
	old, err := s.ownFact(ctx, c, in.FactID)
	if err != nil {
		return nil, err
	}
	if old.Status != memory.StatusActive && old.Status != memory.StatusDisputed {
		return nil, userErrorf("fact %s is %s", old.ID, old.Status)
	}
	cand := candidate{Text: strings.TrimSpace(in.Text), Kind: old.Kind}
	if err := cand.check(); err != nil {
		return nil, err
	}
	se, err := s.latestSession(ctx, c)
	if err != nil {
		return nil, err
	}
	f, err := s.Memory.CreateFact(ctx, c.env, memory.FactInput{Scope: c.scope, Kind: old.Kind, EntityIDs: old.EntityIDs, Attribute: old.Attribute,
		Text: cand.Text, Supersedes: old.ID}, memory.Origin{Tier: memory.TierInferred, AuthorTeammate: c.teammate.ID, SessionRef: se.ref, Evidence: "correction of " + old.ID})
	if err != nil {
		return nil, err
	}
	s.log(ctx, c, se.id, entry{kind: LogWrite, itemType: "fact", itemID: f.ID, summary: "corrected " + old.ID + ": " + f.Text})
	out := map[string]any{"fact": f, "superseded": old.ID}
	s.addFile(ctx, c, f.ID, out)
	return out, nil
}

func (s *Service) toolForget(ctx context.Context, c caller, params json.RawMessage) (any, error) {
	var in struct {
		FactID string `json:"fact_id"`
	}
	if err := decode(params, &in); err != nil {
		return nil, err
	}
	old, err := s.ownFact(ctx, c, in.FactID)
	if err != nil {
		return nil, err
	}
	f, err := s.Memory.SetFactStatus(ctx, c.env, old.ID, memory.StatusRetracted)
	if old.Status == memory.StatusActive || old.Status == memory.StatusDisputed {
		// Also when only writing its file failed: the next commit takes the line out.
		if cur, rerr := s.Memory.Fact(ctx, c.env, old.ID); rerr == nil && cur.Status == memory.StatusRetracted {
			if ferr := s.Memory.Forgot(ctx, c.env, c.teammate.ID, old); ferr != nil {
				s.Log.Warn("memory: keeping what a teammate forgot", "teammate", c.teammate.ID, "err", ferr)
			}
		}
	}
	if err != nil {
		return nil, err
	}
	se, _ := s.latestSession(ctx, c)
	s.log(ctx, c, se.id, entry{kind: LogWrite, itemType: "fact", itemID: f.ID, summary: "retracted: " + f.Text})
	return map[string]any{"retracted": f.ID}, nil
}

// --- sharing ----------------------------------------------------------------------------

// SharePayload is a memory.share approval's payload: the fact a teammate proposes for
// shared memory.
type SharePayload struct {
	TeammateID   string   `json:"teammateId"`
	TeammateName string   `json:"teammateName"`
	FactID       string   `json:"factId,omitempty" doc:"The teammate's own fact, when it shared one"`
	Text         string   `json:"text"`
	Kind         string   `json:"kind"`
	EntityIDs    []string `json:"entityIds"`
	Attribute    string   `json:"attribute,omitempty"`
	Tier         string   `json:"tier"`
	Evidence     string   `json:"evidence,omitempty"`
	SessionRef   string   `json:"sessionRef,omitempty"`
	// Page is set for a page instead of a fact; Text then summarizes it and Kind is "page".
	Page *PageProposal `json:"page,omitempty"`
}

type shareRequest struct {
	FactID    string
	Text      string
	Kind      string
	EntityIDs []string
	Attribute string
	Tier      string
	Evidence  string
}

func (s *Service) toolShare(ctx context.Context, c caller, params json.RawMessage) (any, error) {
	var in struct {
		FactID string `json:"fact_id"`
		Text   string `json:"text" also:"content"`
		Kind   string `json:"kind"`
		Entity string `json:"entity"`
	}
	if err := decode(params, &in); err != nil {
		return nil, err
	}
	se, err := s.latestSession(ctx, c)
	if err != nil {
		return nil, err
	}
	if in.FactID != "" {
		f, err := s.ownFact(ctx, c, in.FactID)
		if err != nil {
			return nil, err
		}
		if f.Status != memory.StatusActive {
			return nil, userErrorf("fact %s is %s", f.ID, f.Status)
		}
		return s.requestShare(ctx, c, se, shareRequest{FactID: f.ID, Text: f.Text, Kind: f.Kind, EntityIDs: f.EntityIDs, Attribute: f.Attribute, Tier: f.Tier})
	}
	cand := candidate{Text: strings.TrimSpace(in.Text), Kind: in.Kind, Tier: memory.TierInferred}
	if cand.Kind == "" {
		cand.Kind = memory.KindFact
	}
	if e := entityID(in.Entity); e != "" {
		cand.Entities = []string{e}
	}
	if err := cand.check(); err != nil {
		return nil, err
	}
	return s.requestShare(ctx, c, se, shareRequest{Text: cand.Text, Kind: cand.Kind, EntityIDs: cand.Entities, Tier: cand.Tier})
}

// requestShare creates a pending memory.share approval. Shared memory changes only when the
// user approves it (DecideShare).
func (s *Service) requestShare(ctx context.Context, c caller, se session, r shareRequest) (any, error) {
	a, err := s.proposeShare(ctx, c, se, r)
	if err != nil {
		return nil, err
	}
	return map[string]any{"approval": a.ID, "status": "awaiting approval",
		"note": "The user decides on Studio's Home; the fact joins shared memory when approved."}, nil
}

func (s *Service) proposeShare(ctx context.Context, c caller, se session, r shareRequest) (store.Approval, error) {
	if r.EntityIDs == nil {
		r.EntityIDs = []string{}
	}
	if r.Tier == memory.TierDocument || r.Tier == "" {
		r.Tier = memory.TierInferred
	}
	payload, _ := json.Marshal(SharePayload{TeammateID: c.teammate.ID, TeammateName: c.teammate.Name, FactID: r.FactID, Text: r.Text, Kind: r.Kind,
		EntityIDs: r.EntityIDs, Attribute: r.Attribute, Tier: r.Tier, Evidence: r.Evidence, SessionRef: se.ref})
	a, _, err := s.Store.RequestApproval(ctx, store.Approval{EnvironmentID: c.env, SandboxID: c.sandbox.ID, Kind: ApprovalKind,
		Subject: truncate(c.teammate.Name+": "+r.Text, 300), Payload: payload})
	if err != nil {
		return a, err
	}
	if s.Notify != nil {
		s.Notify(c.env)
	}
	s.log(ctx, c, se.id, entry{kind: LogWrite, itemType: "approval", itemID: a.ID, summary: "proposed for shared memory: " + r.Text})
	return a, nil
}

// Promote proposes a teammate's active fact for shared memory on the user's behalf, through
// the same memory.share approval a teammate's share request creates.
func (s *Service) Promote(ctx context.Context, env, factID string) (store.Approval, error) {
	f, err := s.Memory.Fact(ctx, env, factID)
	if err != nil {
		return store.Approval{}, err
	}
	id, ok := strings.CutPrefix(f.Scope, "teammate:")
	if !ok {
		return store.Approval{}, fmt.Errorf("%w: fact %s is shared already", memory.ErrInvalid, f.ID)
	}
	if f.Status != memory.StatusActive {
		return store.Approval{}, fmt.Errorf("%w: fact %s is %s", memory.ErrInvalid, f.ID, f.Status)
	}
	p, err := s.Store.Teammate(ctx, env, id)
	if err != nil {
		return store.Approval{}, fmt.Errorf("%w: the teammate of fact %s is gone", memory.ErrInvalid, f.ID)
	}
	c := caller{env: env, teammate: p, scope: f.Scope}
	return s.proposeShare(ctx, c, session{}, shareRequest{FactID: f.ID, Text: f.Text, Kind: f.Kind, EntityIDs: f.EntityIDs, Attribute: f.Attribute,
		Tier: f.Tier, Evidence: "promoted by the user"})
}

// DecideShare settles a pending memory.share approval with status. Approved writes the fact
// to shared memory with the proposing teammate as author and marks the approval approved in
// the same transaction: if the write fails, the approval stays pending with nothing written
// and can be decided again; if it was decided meanwhile (store.ErrNotFound), nothing is
// written. Denied or dismissed writes nothing.
func (s *Service) DecideShare(ctx context.Context, a store.Approval, status string) (*memory.Fact, error) {
	if a.Kind != ApprovalKind {
		return nil, fmt.Errorf("approval %s is not a memory share", a.ID)
	}
	var p SharePayload
	if err := json.Unmarshal(a.Payload, &p); err != nil {
		return nil, fmt.Errorf("share payload: %w", err)
	}
	c := caller{env: a.EnvironmentID, sandbox: store.Sandbox{ID: a.SandboxID}, teammate: store.Teammate{ID: p.TeammateID, Name: p.TeammateName}, scope: memory.SharedScope}
	if status != store.StatusApproved {
		if err := s.Store.DecideApproval(ctx, a.EnvironmentID, a.ID, status, ""); err != nil {
			return nil, err
		}
		s.log(ctx, c, "", entry{kind: LogWrite, itemType: "approval", itemID: a.ID, summary: "share declined: " + p.Text})
		return nil, nil
	}
	if p.Page != nil {
		return nil, s.decidePage(ctx, a, p, c)
	}
	author := p.TeammateID
	if _, err := s.Store.Teammate(ctx, a.EnvironmentID, author); err != nil {
		author = "" // the teammate is gone; the user's approval still stands
	}
	o := memory.Origin{Tier: p.Tier, AuthorTeammate: author, SessionRef: p.SessionRef,
		Evidence: truncate("shared by "+p.TeammateName+", approved by the user. "+p.Evidence, 500)}
	cand := candidate{Text: p.Text, Kind: p.Kind, Entities: p.EntityIDs, Attribute: p.Attribute}
	dup, _, err := s.duplicate(ctx, a.EnvironmentID, memory.SharedScope, cand)
	if err != nil {
		return nil, err
	}
	approve := func(tx *sql.Tx) error {
		return store.DecideApprovalTx(ctx, tx, a.EnvironmentID, a.ID, store.StatusApproved, "")
	}
	var f memory.Fact
	if dup != nil {
		f, err = s.Memory.ReinforceWith(ctx, a.EnvironmentID, dup.ID, o, approve)
	} else {
		f, err = s.Memory.CreateFactWith(ctx, a.EnvironmentID, memory.FactInput{Scope: memory.SharedScope, Kind: p.Kind, EntityIDs: p.EntityIDs,
			Attribute: p.Attribute, Text: p.Text}, o, approve)
	}
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			s.log(ctx, c, "", entry{kind: LogWrite, itemType: "approval", itemID: a.ID, summary: "sharing failed, still pending: " + truncate(err.Error(), 200)})
		}
		return nil, err
	}
	s.log(ctx, c, "", entry{kind: LogWrite, itemType: "fact", itemID: f.ID, summary: "shared after approval: " + f.Text})
	return &f, nil
}
