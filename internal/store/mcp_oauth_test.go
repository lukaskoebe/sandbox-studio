package store

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func TestMCPLogin(t *testing.T) {
	ctx := context.Background()
	s, work, _ := openTeammateStore(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	m, err := s.CreateMCPServer(ctx, MCPServer{EnvironmentID: work.ID, Slug: "notes", Title: "Notes", Source: "custom",
		ServerJSON: json.RawMessage(`{"name":"x"}`), Target: "remote:0", Auth: "oauth", AssignAll: true, Status: "needs-login"}, nil)
	must(err)
	if _, err := s.MCPLogin(ctx, m.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no sign-in yet: %v", err)
	}
	tok, err := s.CreateSecret(ctx, Secret{ID: NewID(), EnvironmentID: work.ID, Name: "MCP_NOTES_LOGIN", Sealed: []byte("x"), Placeholder: "p1", StudioOnly: true})
	must(err)
	exp := time.Unix(time.Now().Add(time.Hour).Unix(), 0)
	l := MCPLogin{MCPID: m.ID, Resource: "https://notes.test/mcp", Issuer: "https://auth.test", Metadata: json.RawMessage(`{"token_endpoint":"https://auth.test/token"}`),
		ClientID: "c1", ClientSource: "registered", Granted: "read", TokenSecretID: tok.ID, ExpiresAt: exp, SignedInAt: time.Unix(1, 0)}
	must(s.PutMCPLogin(ctx, l))
	got, err := s.MCPLogin(ctx, m.ID)
	must(err)
	if got.Issuer != l.Issuer || got.TokenSecretID != tok.ID || !got.ExpiresAt.Equal(exp) || got.ClientSecretID != "" || string(got.Metadata) != string(l.Metadata) {
		t.Fatalf("got %+v", got)
	}
	l.Granted, l.ExpiresAt = "read write", time.Time{}
	must(s.PutMCPLogin(ctx, l))
	if got, _ = s.MCPLogin(ctx, m.ID); got.Granted != "read write" || !got.ExpiresAt.IsZero() {
		t.Fatalf("after an update: %+v", got)
	}
	// Removing the tokens' secret leaves the sign-in without tokens.
	must(s.DeleteSecret(ctx, work.ID, tok.ID))
	if got, _ = s.MCPLogin(ctx, m.ID); got.TokenSecretID != "" {
		t.Fatalf("the secret went: %+v", got)
	}
	// The sign-in goes with the server.
	must(s.DeleteMCPServer(ctx, work.ID, m.ID))
	if _, err := s.MCPLogin(ctx, m.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after the server went: %v", err)
	}
}
