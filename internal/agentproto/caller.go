package agentproto

import "context"

type callerChatKey struct{}

// WithCallerChat returns ctx for a call that chat's agent made (Call.Chat), once Studio
// checked that the chat is the calling sandbox's. "" says no chat's.
func WithCallerChat(ctx context.Context, chat string) context.Context {
	return context.WithValue(ctx, callerChatKey{}, chat)
}

// CallerChat is the chat whose agent made the call ctx serves, "" when no chat's agent did or
// it can't be told.
func CallerChat(ctx context.Context) string {
	chat, _ := ctx.Value(callerChatKey{}).(string)
	return chat
}

type callerMCPKey struct{}

// WithCallerMCP returns ctx for a call that an MCP server's process made in a broker VM
// (Call.MCP): "server/computer".
func WithCallerMCP(ctx context.Context, process string) context.Context {
	return context.WithValue(ctx, callerMCPKey{}, process)
}

// CallerMCP is the MCP server process that made the call ctx serves, "" when none did.
func CallerMCP(ctx context.Context) string {
	p, _ := ctx.Value(callerMCPKey{}).(string)
	return p
}
