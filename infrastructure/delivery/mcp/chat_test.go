package deliverymcp

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	appchannel "github.com/jahrulnr/nusashell/application/channel"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// fakeChatIndex answers the chat tools from fixed results and records what
// it was asked. Like the repository, it keeps a message's raw payload only
// when the search asks for it.
type fakeChatIndex struct {
	page     drepo.ChatSearchPage
	chats    []drepo.ChatSummary
	coverage []drepo.ChatStats
	filter   drepo.ChatSearch // the last search
	chatsIn  string           // the last list's channel
	limitIn  int              // the last list's limit
	coverIn  string           // the last coverage's channel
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
	out := f.page
	out.Messages = slices.Clone(f.page.Messages)
	if !filter.Raw {
		for i := range out.Messages {
			out.Messages[i].Raw = nil
		}
	}
	return out, nil
}

func (f *fakeChatIndex) Chats(_ context.Context, channel string, limit int) ([]drepo.ChatSummary, error) {
	f.chatsIn, f.limitIn = channel, limit
	return f.chats, nil
}

func (f *fakeChatIndex) Coverage(_ context.Context, channel string) ([]drepo.ChatStats, error) {
	f.coverIn = channel
	return f.coverage, nil
}

// stubChannel is a WhatsApp channel that only has to be known to the app.
type stubChannel struct{}

func (stubChannel) Name() string                                         { return "whatsapp" }
func (stubChannel) Start(context.Context, dservice.InboundHandler) error { return nil }
func (stubChannel) Stop() error                                          { return nil }
func (stubChannel) Status() dservice.ChannelStatus                       { return dservice.ChannelStatus{Name: "whatsapp"} }
func (stubChannel) Send(context.Context, valueobject.ChatRef, string) ([]string, error) {
	return nil, nil
}
func (stubChannel) Typing(context.Context, valueobject.ChatRef) func()    { return func() {} }
func (stubChannel) Connect(context.Context) error                         { return nil }
func (stubChannel) Disconnect() error                                     { return nil }
func (stubChannel) Logout(context.Context) error                          { return nil }
func (stubChannel) QR(context.Context) ([]byte, error)                    { return nil, nil }
func (stubChannel) Settings(context.Context) (json.RawMessage, error)     { return nil, nil }
func (stubChannel) UpdateSettings(context.Context, json.RawMessage) error { return nil }

// chatCatalog is the chat server over index, with a WhatsApp channel
// registered as the app has it, writing its times in loc.
func chatCatalog(index drepo.ChatIndex, loc *time.Location) Catalog {
	app := appchannel.New(nil, nil, nil, nil, nil, nil, nil, nil)
	app.UseChatIndex(index)
	app.Register(stubChannel{})
	return Chat(app, nil, loc)
}

// chatCall calls the chat catalog over index, in loc, and returns each
// answer's text.
func chatCall(t *testing.T, index drepo.ChatIndex, loc *time.Location) func(tool string, args json.RawMessage) (string, error) {
	t.Helper()
	cat := chatCatalog(index, loc)
	return func(tool string, args json.RawMessage) (string, error) {
		res, err := cat.Call(context.Background(), "", tool, args)
		if err != nil {
			return "", err
		}
		return res.Content[0].Text, nil
	}
}

// The search tool hands its filter to the index, and the page size is 20 by
// default and never more than 100.
func TestChatSearchPassesTheFilterAndClampsTheLimit(t *testing.T) {
	index := &fakeChatIndex{}
	call := chatCall(t, index, time.FixedZone("WIB", 7*60*60))
	if _, err := call("search", json.RawMessage(`{"query":"rapat","channel":"whatsapp","chat":"1@s.whatsapp.net","sender":"6281","cursor":"5:9"}`)); err != nil {
		t.Fatal(err)
	}
	if f := index.filter; f.Query != "rapat" || f.Channel != "whatsapp" || f.Chat != "1@s.whatsapp.net" || f.Sender != "6281" || f.Cursor != "5:9" || f.Limit != 20 || f.Raw {
		t.Fatalf("filter = %+v", f)
	}
	for _, c := range []struct {
		args string
		want int
	}{{`{"limit":0}`, 20}, {`{"limit":500}`, 100}, {`{"limit":5}`, 5}} {
		if _, err := call("search", json.RawMessage(c.args)); err != nil {
			t.Fatal(err)
		}
		if index.filter.Limit != c.want {
			t.Fatalf("%s: limit = %d, want %d", c.args, index.filter.Limit, c.want)
		}
	}
	if _, err := call("search", json.RawMessage(`{"raw":true}`)); err != nil || !index.filter.Raw {
		t.Fatalf("raw:true: filter = %+v, %v", index.filter, err)
	}
}

// A message reaches the model with its time in the zone the catalog is built
// with. This test builds it in WIB, so the answer carries +07:00, and its raw
// payload only when the search asks for it.
func TestChatSearchResultCarriesOwnerTimesAndRawOnlyWhenAsked(t *testing.T) {
	index := &fakeChatIndex{page: drepo.ChatSearchPage{NextCursor: "5:9", Messages: []drepo.ChatMessage{{
		Channel: "whatsapp", Chat: "1@s.whatsapp.net", ID: "a", Text: "halo",
		At: time.Date(2026, 12, 2, 9, 30, 0, 0, time.UTC), Raw: json.RawMessage(`{"conversation":"halo"}`),
	}}}}
	call := chatCall(t, index, time.FixedZone("WIB", 7*60*60))
	out, err := call("search", json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	var got chatSearchResult
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Messages) != 1 || got.Messages[0].At != "2026-12-02T16:30:00+07:00" || got.Messages[0].Text != "halo" || got.NextCursor != "5:9" {
		t.Fatalf("result = %s", out)
	}
	if strings.Contains(out, `"raw"`) {
		t.Fatalf("raw payload without raw:true: %s", out)
	}
	out, err = call("search", json.RawMessage(`{"raw":true}`))
	if err != nil || !index.filter.Raw || !strings.Contains(out, `"conversation": "halo"`) {
		t.Fatalf("raw:true result = %s, %v", out, err)
	}
}

// The window reaches the index as instants: since and until are RFC3339, and
// days is the last N days unless an explicit since is given.
func TestChatSearchWindowArguments(t *testing.T) {
	loc := time.FixedZone("WIB", 7*60*60)
	index := &fakeChatIndex{}
	call := chatCall(t, index, loc)
	if _, err := call("search", json.RawMessage(`{"since":"2026-12-02T00:00:00+07:00","until":"2026-12-03T00:00:00+07:00"}`)); err != nil {
		t.Fatal(err)
	}
	if !index.filter.Since.Equal(time.Date(2026, 12, 2, 0, 0, 0, 0, loc)) || !index.filter.Until.Equal(time.Date(2026, 12, 3, 0, 0, 0, 0, loc)) {
		t.Fatalf("window = %v until %v", index.filter.Since, index.filter.Until)
	}
	if _, err := call("search", json.RawMessage(`{"days":3}`)); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(index.filter.Since) - 72*time.Hour; index.filter.Since.IsZero() || d < -time.Minute || d > time.Minute || !index.filter.Until.IsZero() {
		t.Fatalf("days window = %v until %v", index.filter.Since, index.filter.Until)
	}
	if _, err := call("search", json.RawMessage(`{"since":"2026-12-02T00:00:00+07:00","days":3}`)); err != nil {
		t.Fatal(err)
	}
	if !index.filter.Since.Equal(time.Date(2026, 12, 2, 0, 0, 0, 0, loc)) {
		t.Fatalf("since did not override days: %v", index.filter.Since)
	}
	if _, err := call("search", json.RawMessage(`{"since":"yesterday"}`)); err == nil {
		t.Fatal("a since that is not RFC3339 must be refused")
	}
}

// No time the chat tools write, and no offset their descriptions name, comes
// from a zone the catalog was not built with: in a zone at -05:00 they say
// -05:00 everywhere, and nothing names the +07:00 or WIB of another machine.
func TestChatToolsSpeakTheZoneTheyAreBuiltWith(t *testing.T) {
	loc := time.FixedZone("XYZ", -5*60*60)
	index := &fakeChatIndex{page: drepo.ChatSearchPage{Messages: []drepo.ChatMessage{{
		Channel: "whatsapp", Chat: "1@s.whatsapp.net", ID: "a", Text: "halo",
		At: time.Date(2026, 12, 2, 9, 30, 0, 0, time.UTC),
	}}}}
	cat := chatCatalog(index, loc)
	var search string
	for _, tool := range cat.Tools {
		if tool.Name == "search" {
			search = tool.Description
		}
	}
	if !strings.Contains(search, "-05:00") || strings.Contains(search, "+07:00") || strings.Contains(search, "WIB") {
		t.Fatalf("the search description names the wrong zone: %s", search)
	}
	manifest, err := json.Marshal(cat.Tools)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(manifest), "-05:00") || strings.Contains(string(manifest), "+07:00") || strings.Contains(string(manifest), "WIB") {
		t.Fatalf("the tool manifest names the wrong zone somewhere in its schemas: %s", manifest)
	}
	out, err := chatCall(t, index, loc)("search", json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	var got chatSearchResult
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Messages) != 1 || got.Messages[0].At != "2026-12-02T04:30:00-05:00" {
		t.Fatalf("a message at 09:30 UTC came back as %s", out)
	}
}

// The list tool answers with each chat's group flag, the side of its last
// message, and the archive's coverage, for the channel asked.
func TestChatListCarriesGroupLastSideAndCoverage(t *testing.T) {
	at := time.Date(2026, 12, 2, 9, 30, 0, 0, time.UTC)
	index := &fakeChatIndex{
		chats:    []drepo.ChatSummary{{Channel: "whatsapp", Chat: "120363@g.us", ChatName: "Keluarga", Group: true, LastFromMe: true, LastAt: at, Messages: 4}},
		coverage: []drepo.ChatStats{{Channel: "whatsapp", Messages: 4, OldestAt: at.Add(-time.Hour), NewestAt: at}},
	}
	call := chatCall(t, index, time.FixedZone("WIB", 7*60*60))
	out, err := call("list", json.RawMessage(`{"channel":"whatsapp","limit":7}`))
	if err != nil {
		t.Fatal(err)
	}
	if index.chatsIn != "whatsapp" || index.limitIn != 7 || index.coverIn != "whatsapp" {
		t.Fatalf("index got chats %q/%d, coverage %q", index.chatsIn, index.limitIn, index.coverIn)
	}
	var got chatListResult
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Chats) != 1 || got.Chats[0].Chat != "120363@g.us" || !got.Chats[0].Group || !got.Chats[0].LastFromMe ||
		got.Chats[0].LastAt != "2026-12-02T16:30:00+07:00" || got.Chats[0].Messages != 4 {
		t.Fatalf("chats = %s", out)
	}
	if len(got.Coverage) != 1 || got.Coverage[0].OldestAt != "2026-12-02T15:30:00+07:00" || got.Coverage[0].NewestAt != "2026-12-02T16:30:00+07:00" {
		t.Fatalf("coverage = %s", out)
	}
}

// Arguments may be absent or empty: the list takes the default page, and the
// coverage comes back even when no channel is named.
func TestChatListDefaultsAndAllChannels(t *testing.T) {
	index := &fakeChatIndex{coverage: []drepo.ChatStats{{Channel: "telegram", Messages: 1}}}
	call := chatCall(t, index, time.FixedZone("WIB", 7*60*60))
	for _, args := range []json.RawMessage{nil, json.RawMessage(`{}`)} {
		out, err := call("list", args)
		if err != nil {
			t.Fatal(err)
		}
		if index.chatsIn != "" || index.limitIn != 20 || index.coverIn != "" || !strings.Contains(out, `"telegram"`) {
			t.Fatalf("args %s: chats %q/%d coverage %q out %s", args, index.chatsIn, index.limitIn, index.coverIn, out)
		}
	}
}

func TestChatCatalogRefusesAnUnknownTool(t *testing.T) {
	call := chatCall(t, &fakeChatIndex{}, time.UTC)
	if _, err := call("delete", nil); err == nil {
		t.Fatal("an unknown tool must error")
	}
}

func TestNotifyOwnerNoLinkedChatSaysNothingWasSent(t *testing.T) {
	app := appchannel.New(nil, nil, nil, nil, nil, nil, nil, nil)
	cat := Chat(app, func(context.Context, string, string, bool) (int, error) { return 0, nil }, time.UTC)
	res, err := cat.Call(context.Background(), "resident-room", "notify_owner", json.RawMessage(`{"text":"disk is full"}`))
	if err != nil {
		t.Fatal(err)
	}
	want := "no chat is linked to NusaBoss, so nothing was sent — put it in your reply to this thread instead"
	if res.Text() != want {
		t.Fatalf("result = %q, want %q", res.Text(), want)
	}
}

func TestNotifyOwnerToolCallsTheResidentNotifier(t *testing.T) {
	app := appchannel.New(nil, nil, nil, nil, nil, nil, nil, nil)
	var gotConv, gotText string
	var gotUrgent bool
	cat := Chat(app, func(_ context.Context, convID, text string, urgent bool) (int, error) {
		gotConv, gotText, gotUrgent = convID, text, urgent
		return 2, nil
	}, time.UTC)
	if !cat.Has("notify_owner") {
		t.Fatal("chat catalog lacks notify_owner")
	}
	res, err := cat.Call(context.Background(), "resident-room", "notify_owner", json.RawMessage(`{"text":"disk is full","urgent":true}`))
	if err != nil {
		t.Fatal(err)
	}
	if gotConv != "resident-room" || gotText != "disk is full" || !gotUrgent {
		t.Fatalf("notify call = %q %q %v", gotConv, gotText, gotUrgent)
	}
	if res.Text() != "sent to 2 linked chat(s); delivery is tracked in NusaBoss" {
		t.Fatalf("result = %q", res.Text())
	}
}
