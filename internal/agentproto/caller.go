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
