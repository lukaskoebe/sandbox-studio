package store

import (
	"context"
	"database/sql"
	"time"
)

// EnvironmentSummary is what waits and what works in an environment, as another Studio of the
// owner's shows it (internal/connected).
type EnvironmentSummary struct {
	ID, Name string
	// Waiting is the requests that wait for the user, as Home counts them: without the changes
	// agents only suggest, their next steps, and what was refused while a teammate worked alone.
	Waiting int
	Newest  time.Time // when the newest of them was made; zero without any
	Working int       // chats that run a turn
}

// waits is the condition of an approval a that Summary counts: Home lists it as needing the user.
const waits = "a.status = '" + StatusPending + "' AND a.alone = 0 AND a.kind <> 'chat.next' AND a.kind NOT LIKE 'suggest.%'"

// Summary counts what waits and what works in every environment.
func (s *Store) Summary(ctx context.Context) ([]EnvironmentSummary, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT e.id, e.name, COUNT(a.id), MAX(a.created_at),
			(SELECT COUNT(*) FROM chats c WHERE c.environment_id = e.id AND c.state = ?)
		FROM environments e LEFT JOIN approvals a ON a.environment_id = e.id AND `+waits+`
		GROUP BY e.id ORDER BY e.created_at, e.id`, ChatRunning)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []EnvironmentSummary{}
	for rows.Next() {
		var e EnvironmentSummary
		var newest sql.NullInt64
		if err := rows.Scan(&e.ID, &e.Name, &e.Waiting, &newest, &e.Working); err != nil {
			return nil, err
		}
		if newest.Valid {
			e.Newest = time.Unix(newest.Int64, 0)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// WaitingApprovals lists up to limit of the approvals Summary counts in an environment, the one
// made last first.
func (s *Store) WaitingApprovals(ctx context.Context, envID string, limit int) ([]Approval, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+approvalCols+" FROM approvals a WHERE environment_id = ? AND "+waits+" ORDER BY created_at DESC, rowid DESC LIMIT ?", envID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Approval{}
	for rows.Next() {
		a, err := scanApproval(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// TeammateCounts are the approvals of a teammate's computers that wait and its chats that work.
type TeammateCounts struct{ Waiting, Working int }

// TeammateCounts counts for each teammate of an environment what Summary counts for all of it.
func (s *Store) TeammateCounts(ctx context.Context, envID string) (map[string]TeammateCounts, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT t.id,
			(SELECT COUNT(*) FROM approvals a JOIN sandboxes b ON b.id = a.sandbox_id WHERE a.environment_id = t.environment_id AND b.teammate_id = t.id AND `+waits+`),
			(SELECT COUNT(*) FROM chats c WHERE c.environment_id = t.environment_id AND c.teammate_id = t.id AND c.state = ?)
		FROM teammates t WHERE t.environment_id = ?`, ChatRunning, envID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]TeammateCounts{}
	for rows.Next() {
		var id string
		var c TeammateCounts
		if err := rows.Scan(&id, &c.Waiting, &c.Working); err != nil {
			return nil, err
		}
		out[id] = c
	}
	return out, rows.Err()
}

// RecentThreads lists the limit chats of an environment that changed last, without check-ins and
// scheduled runs.
func (s *Store) RecentThreads(ctx context.Context, envID string, limit int) ([]Chat, error) {
	return s.chats(ctx, "SELECT "+chatCols+" FROM chats WHERE environment_id = ? AND heartbeat = 0 AND task_id = '' ORDER BY updated_at DESC, rev DESC LIMIT ?", envID, limit)
}
