package store

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func TestMCPBrokerLogin(t *testing.T) {
	ctx := context.Background()
	s, work, _ := openTeammateStore(t)
	m, err := s.CreateMCPServer(ctx, MCPServer{EnvironmentID: work.ID, Slug: "jira", Title: "Jira", Source: "custom",
		ServerJSON: json.RawMessage(`{"name":"x"}`), Target: "package:0", Auth: "none", AssignAll: true, Status: "ready"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.MCPBrokerLogin(ctx, m.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no sign-in yet: %v", err)
	}
	at := time.Unix(1700000000, 0)
	if err := s.PutMCPBrokerLogin(ctx, MCPBrokerLogin{MCPID: m.ID, Host: "auth.atlassian.com", Via: "paste", SignedInAt: at}); err != nil {
		t.Fatal(err)
	}
	if err := s.PutMCPBrokerLogin(ctx, MCPBrokerLogin{MCPID: m.ID, Host: "id.atlassian.com", Via: "browser", SignedInAt: at}); err != nil {
		t.Fatal(err)
	}
	got, err := s.MCPBrokerLogin(ctx, m.ID)
	if err != nil || got.Host != "id.atlassian.com" || got.Via != "browser" || !got.SignedInAt.Equal(at) {
		t.Fatalf("got %+v, %v", got, err)
	}
	if err := s.DeleteMCPBrokerLogin(ctx, m.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.MCPBrokerLogin(ctx, m.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after a delete: %v", err)
	}
}
