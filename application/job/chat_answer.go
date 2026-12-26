package job

import "context"

type chatAnswerKey struct{}

// withChatAnswer marks a turn whose reply goes to a linked chat. The turn
// origin cannot say this, because a chat turn resumed from the web has
// origin web.
func withChatAnswer(ctx context.Context) context.Context {
	return context.WithValue(ctx, chatAnswerKey{}, true)
}

func answersChat(ctx context.Context) bool {
	v, _ := ctx.Value(chatAnswerKey{}).(bool)
	return v
}
