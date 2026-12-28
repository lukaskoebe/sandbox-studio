package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
)

// TeammateHarness is something a teammate also runs on, besides its default: a chat picks it with
// one of its models (docs/teammates.md#also-runs-on).
type TeammateHarness struct {
	ID         string   `json:"id"`
	Harness    string   `json:"harness" enum:"opencode,claude,codex"`
	ProviderID string   `json:"providerId"`
	Model      string   `json:"model" doc:"The model a chat on it starts with; empty lets the harness pick"`
	Models     []string `json:"models" doc:"The models also offered in chats on it"`
}

// Offers says whether h offers model in chats: its default or one of its models.
func (h TeammateHarness) Offers(model string) bool {
	return model == h.Model || slices.Contains(h.Models, model)
}

// On is p as a chat on its harness id sees it: that one's harness, provider and models in place of
// the default's. "" is the default; false when p no longer has it.
func (p Teammate) On(id string) (Teammate, bool) {
	if id == "" {
		return p, true
	}
	i := slices.IndexFunc(p.Harnesses, func(h TeammateHarness) bool { return h.ID == id })
	if i < 0 {
		return p, false
	}
	h := p.Harnesses[i]
	p.Harness, p.ProviderID, p.Model, p.Models = h.Harness, h.ProviderID, h.Model, h.Models
	return p, true
}

// ForChat is p as chat c runs it. A chat whose choice is gone goes on with the default when that
// has the chat's harness; otherwise ok is false, and the user picks another.
func (p Teammate) ForChat(c Chat) (on Teammate, ok bool) {
	on, ok = p.On(c.HarnessID)
	if !ok {
		on = p
	}
	return on, on.Harness == c.Harness
}

// ChatTeammate is the teammate of chat c as the chat runs it (Teammate.ForChat), or by its default
// when it no longer runs the chat's harness.
func (s *Store) ChatTeammate(ctx context.Context, c Chat) (Teammate, error) {
	p, err := s.Teammate(ctx, c.EnvironmentID, c.TeammateID)
	if err != nil {
		return p, err
	}
	p, _ = p.ForChat(c)
	return p, nil
}

// Runs says whether p runs harness, by default or besides.
func (p Teammate) Runs(harness string) bool {
	return p.Harness == harness || slices.ContainsFunc(p.Harnesses, func(h TeammateHarness) bool { return h.Harness == harness })
}

// Providers are the providers p runs on: its default's first, each once.
func (p Teammate) Providers() []string {
	var out []string
	add := func(id string) {
		if id != "" && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	add(p.ProviderID)
	for _, h := range p.Harnesses {
		add(h.ProviderID)
	}
	return out
}

// harnessesJSON selects what the teammate of a teammates row also runs on, in order, as JSON.
const harnessesJSON = `(SELECT json_group_array(json_object('id', h.id, 'harness', h.harness, 'providerId', h.provider_id, 'model', h.model, 'models', json(h.models)))
	FROM (SELECT * FROM teammate_harnesses WHERE teammate_id = teammates.id ORDER BY position) h)`

type execQueryRower interface {
	execer
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// setHarnesses makes list what a teammate also runs on. One with the ID of a row of this teammate's
// changes that row, so its chats stay on it, and one without is the row of its harness and provider,
// which a teammate has once. Any other gets an ID of its own.
func setHarnesses(ctx context.Context, q execQueryRower, teammateID string, list []TeammateHarness) error {
	// Out of the way, so that what is left at the end is what list no longer has.
	if _, err := q.ExecContext(ctx, "UPDATE teammate_harnesses SET position = -1 WHERE teammate_id = ?", teammateID); err != nil {
		return err
	}
	named := []string{}
	for _, h := range list {
		named = append(named, h.ID)
	}
	ids, err := json.Marshal(named)
	if err != nil {
		return err
	}
	for i, h := range list {
		var own string
		err := q.QueryRowContext(ctx, `SELECT id FROM teammate_harnesses WHERE teammate_id = ? AND position = -1
			AND (id = ? OR ? = '' AND harness = ? AND provider_id = ? AND id NOT IN (SELECT value FROM json_each(?)))`,
			teammateID, h.ID, h.ID, h.Harness, h.ProviderID, string(ids)).Scan(&own)
		if errors.Is(err, sql.ErrNoRows) {
			_, err = q.ExecContext(ctx, "INSERT INTO teammate_harnesses (id, teammate_id, harness, provider_id, model, models, position) VALUES (?, ?, ?, ?, ?, ?, ?)",
				NewID(), teammateID, h.Harness, h.ProviderID, h.Model, modelsJSON(h.Models), i)
		} else if err == nil {
			_, err = q.ExecContext(ctx, "UPDATE teammate_harnesses SET harness = ?, provider_id = ?, model = ?, models = ?, position = ? WHERE id = ?",
				h.Harness, h.ProviderID, h.Model, modelsJSON(h.Models), i, own)
		}
		if err != nil {
			return err
		}
	}
	_, err = q.ExecContext(ctx, "DELETE FROM teammate_harnesses WHERE teammate_id = ? AND position = -1", teammateID)
	return err
}

// SetChatHarness puts an idle chat on another of what its teammate runs on, with the same harness,
// and on model there.
func (s *Store) SetChatHarness(ctx context.Context, chatID, harnessID, model string) error {
	return s.inChatTx(ctx, chatID, func(tx *sql.Tx, _ int64) error {
		_, err := tx.ExecContext(ctx, "UPDATE chats SET harness_id = ?, model = ? WHERE id = ?", harnessID, model, chatID)
		return err
	})
}
