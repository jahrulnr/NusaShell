package appchannel

import (
	"context"
	"testing"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// fakeChatIndex records the queries it gets and answers with fixed results.
type fakeChatIndex struct {
	page    drepo.ChatSearchPage
	chats   []drepo.ChatSummary
	stats   []drepo.ChatStats
	filter  drepo.ChatSearch // the last search
	chatsIn string           // the last chats query's channel
	limitIn int              // the last chats query's limit
	coverIn string           // the last coverage query's channel
}

func (f *fakeChatIndex) Save(context.Context, drepo.ChatMessage) error { return nil }

func (f *fakeChatIndex) Get(context.Context, string, string, string) (drepo.ChatMessage, error) {
	return drepo.ChatMessage{}, nil
}

func (f *fakeChatIndex) Revoke(context.Context, string, string, string) error { return nil }

func (f *fakeChatIndex) UpdateText(context.Context, string, string, string, string) error {
	return nil
}

func (f *fakeChatIndex) MarkReceipt(context.Context, string, string, []string, valueobject.Receipt) error {
	return nil
}

func (f *fakeChatIndex) Purge(context.Context, string, time.Time) (int64, error) { return 0, nil }

func (f *fakeChatIndex) DropChats(context.Context, string, []string) (int64, int64, error) {
	return 0, 0, nil
}

func (f *fakeChatIndex) Search(_ context.Context, filter drepo.ChatSearch) (drepo.ChatSearchPage, error) {
	f.filter = filter
	return f.page, nil
}

func (f *fakeChatIndex) Chats(_ context.Context, channel string, limit int) ([]drepo.ChatSummary, error) {
	f.chatsIn, f.limitIn = channel, limit
	return f.chats, nil
}

func (f *fakeChatIndex) Coverage(_ context.Context, channel string) ([]drepo.ChatStats, error) {
	f.coverIn = channel
	return f.stats, nil
}

// Search answers for every channel when none is named, and only for a known
// channel when one is.
func TestChatSearchIsScopedToKnownChannels(t *testing.T) {
	app, _, _, _, _ := setup(t)
	index := &fakeChatIndex{page: drepo.ChatSearchPage{NextCursor: "next"}}
	app.UseChatIndex(index)
	ctx := context.Background()

	page, err := app.Search(ctx, drepo.ChatSearch{Query: "rapat", Limit: 5})
	if err != nil || page.NextCursor != "next" || index.filter.Query != "rapat" || index.filter.Channel != "" || index.filter.Limit != 5 {
		t.Fatalf("all channels: page=%+v err=%v filter=%+v", page, err, index.filter)
	}
	if _, err := app.Search(ctx, drepo.ChatSearch{Channel: "telegram", Limit: 5}); err != nil || index.filter.Channel != "telegram" {
		t.Fatalf("telegram: err=%v filter=%+v", err, index.filter)
	}
	// An unknown channel never reaches the index.
	if _, err := app.Search(ctx, drepo.ChatSearch{Channel: "nope", Limit: 5}); apperror.As(err).StatusCode() != 404 || index.filter.Channel != "telegram" {
		t.Fatalf("unknown channel: err=%v filter=%+v", err, index.filter)
	}
}

func TestChatSummariesAndCoverageAreScopedToKnownChannels(t *testing.T) {
	app, _, _, _, _ := setup(t)
	index := &fakeChatIndex{
		chats: []drepo.ChatSummary{{Channel: "telegram", Chat: "42", Messages: 3}},
		stats: []drepo.ChatStats{{Channel: "telegram", Messages: 3}},
	}
	app.UseChatIndex(index)
	ctx := context.Background()

	chats, err := app.ChatSummaries(ctx, "", 5)
	if err != nil || index.chatsIn != "" || index.limitIn != 5 || len(chats) != 1 || chats[0].Chat != "42" {
		t.Fatalf("chats: %+v, %v (index got %q, %d)", chats, err, index.chatsIn, index.limitIn)
	}
	if _, err := app.ChatSummaries(ctx, "nope", 5); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("unknown channel chats: %v", err)
	}
	stats, err := app.ChatCoverage(ctx, "")
	if err != nil || len(stats) != 1 || stats[0].Messages != 3 {
		t.Fatalf("coverage: %+v, %v", stats, err)
	}
	if _, err := app.ChatCoverage(ctx, "nope"); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("unknown channel coverage: %v", err)
	}
}

// Without an index the app has nothing to search, list, or cover.
func TestChatSearchNeedsAnIndex(t *testing.T) {
	app, _, _, _, _ := setup(t)
	ctx := context.Background()
	if _, err := app.Search(ctx, drepo.ChatSearch{}); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("search without an index: %v", err)
	}
	if _, err := app.ChatSummaries(ctx, "", 5); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("chats without an index: %v", err)
	}
	if _, err := app.ChatCoverage(ctx, ""); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("coverage without an index: %v", err)
	}
}
