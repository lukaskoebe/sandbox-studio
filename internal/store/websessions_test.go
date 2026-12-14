package store

import (
	"context"
	"testing"
	"time"
)

func TestWebSessions(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	now := time.Now().Truncate(time.Second)
	for i, id := range []string{"a", "b", "c", "old"} {
		w := WebSession{ID: id, SecretHash: []byte{byte(i)}, Host: "127.0.0.1:7878", UserAgent: "Firefox", CreatedAt: now.Add(time.Duration(i) * time.Second),
			ExpiresAt: now.Add(30 * 24 * time.Hour)}
		if id == "old" {
			w.ExpiresAt = now
		}
		if err := s.AddWebSession(ctx, w); err != nil {
			t.Fatal(err)
		}
	}
	list, err := s.WebSessions(ctx, now)
	if err != nil || len(list) != 3 || list[0].ID != "a" || list[0].Host != "127.0.0.1:7878" || list[0].UserAgent != "Firefox" || !list[0].ExpiresAt.Equal(now.Add(30*24*time.Hour)) {
		t.Fatalf("sessions = %+v, %v", list, err)
	}
	if !list[0].LastUsedAt.IsZero() {
		t.Fatalf("a session never used has a last use: %v", list[0].LastUsedAt)
	}
	if err := s.TouchWebSession(ctx, "a", now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if list, _ := s.WebSessions(ctx, now); !list[0].LastUsedAt.Equal(now.Add(time.Hour)) {
		t.Fatalf("last use = %v", list[0].LastUsedAt)
	}
	if err := s.DeleteWebSessions(ctx, "b"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteExpiredWebSessions(ctx, now); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM web_sessions").Scan(&n); err != nil || n != 2 {
		t.Fatalf("rows after deleting b and the expired one = %d, %v", n, err)
	}
	if err := s.DeleteWebSessions(ctx); err != nil {
		t.Fatal(err)
	}
	if list, err := s.WebSessions(ctx, now); err != nil || len(list) != 0 {
		t.Fatalf("sessions after deleting all = %v, %v", list, err)
	}
}
