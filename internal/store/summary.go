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

// Summary counts what waits and what works in every environment.
func (s *Store) Summary(ctx context.Context) ([]EnvironmentSummary, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT e.id, e.name, COUNT(a.id), MAX(a.created_at),
			(SELECT COUNT(*) FROM chats c WHERE c.environment_id = e.id AND c.state = ?)
		FROM environments e LEFT JOIN approvals a ON a.environment_id = e.id AND a.status = ?
			AND a.alone = 0 AND a.kind <> 'chat.next' AND a.kind NOT LIKE 'suggest.%'
		GROUP BY e.id ORDER BY e.created_at, e.id`, ChatRunning, StatusPending)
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
