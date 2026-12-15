package repochatindex_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repochatindex "github.com/jahrulnr/nusashell/infrastructure/repository/chatindex"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

func TestChatIndex(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ix := repochatindex.New(db)
	base := time.UnixMilli(1_700_000_000_000)
	msg := func(id, text string, at int, live bool) drepo.ChatMessage {
		return drepo.ChatMessage{Channel: "whatsapp", Chat: "1@s.whatsapp.net", ID: id, Sender: "1@s.whatsapp.net",
			At: base.Add(time.Duration(at) * time.Second), Text: text, Live: live, Raw: []byte(`{"conversation":"` + text + `"}`)}
	}
	for _, m := range []drepo.ChatMessage{
		msg("a", "Selamat pagi, rapat jam sembilan", 1, true),
		msg("b", "rapat dipindah", 2, true),
		msg("c", "makan siang?", 3, true),
		{Channel: "telegram", Chat: "9", ID: "a", At: base, Text: "rapat telegram", Live: true},
	} {
		if err := ix.Save(ctx, m); err != nil {
			t.Fatal(err)
		}
	}

	// A history copy never replaces the live one.
	if err := ix.Save(ctx, msg("b", "stale history", 9, false)); err != nil {
		t.Fatal(err)
	}
	page, err := ix.Search(ctx, drepo.ChatSearch{Channel: "whatsapp", Query: "RAPAT", Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Messages) != 1 || page.Messages[0].ID != "b" || page.NextCursor == "" || page.Messages[0].Raw != nil {
		t.Fatalf("first page = %+v", page)
	}
	page, err = ix.Search(ctx, drepo.ChatSearch{Channel: "whatsapp", Query: "rapat", Cursor: page.NextCursor, Limit: 5, Raw: true})
	if err != nil || len(page.Messages) != 1 || page.Messages[0].ID != "a" || page.NextCursor != "" || page.Messages[0].Raw == nil {
		t.Fatalf("second page = %+v, %v", page, err)
	}
	// Quotes fall back to a substring scan.
	if page, _ = ix.Search(ctx, drepo.ChatSearch{Channel: "whatsapp", Query: `siang?"`, Limit: 5}); len(page.Messages) != 0 {
		t.Fatalf("quoted miss = %+v", page)
	}
	if page, _ = ix.Search(ctx, drepo.ChatSearch{Channel: "whatsapp", Query: `"makan siang"`, Limit: 5}); len(page.Messages) != 1 {
		t.Fatalf("phrase = %+v", page)
	}
	if _, err := ix.Search(ctx, drepo.ChatSearch{Channel: "whatsapp", Limit: 0}); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("limit 0 err = %v", err)
	}

	// Without a channel the search covers every channel, newest first; a
	// channel keeps to its own rows.
	page, err = ix.Search(ctx, drepo.ChatSearch{Query: "rapat", Limit: 5})
	if err != nil || !slices.Equal(hitKeys(page), []string{"whatsapp/b", "whatsapp/a", "telegram/a"}) {
		t.Fatalf("all channels = %v, %v", hitKeys(page), err)
	}
	page, err = ix.Search(ctx, drepo.ChatSearch{Channel: "whatsapp", Query: "rapat", Limit: 5})
	if err != nil || !slices.Equal(hitKeys(page), []string{"whatsapp/b", "whatsapp/a"}) {
		t.Fatalf("whatsapp only = %v, %v", hitKeys(page), err)
	}
	// Walking one-row pages without a channel visits every hit once.
	var walked []string
	cursor := ""
	for range 5 {
		page, err = ix.Search(ctx, drepo.ChatSearch{Query: "rapat", Cursor: cursor, Limit: 1})
		if err != nil {
			t.Fatal(err)
		}
		walked = append(walked, hitKeys(page)...)
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	if !slices.Equal(walked, []string{"whatsapp/b", "whatsapp/a", "telegram/a"}) {
		t.Fatalf("walked pages = %v", walked)
	}
	// Since is inclusive and Until exclusive: the message at b's time belongs
	// to the window that starts there, not to the one that ends there.
	bAt, aAt := base.Add(2*time.Second), base.Add(time.Second)
	for _, w := range []struct {
		filter drepo.ChatSearch
		want   []string
	}{
		{drepo.ChatSearch{Until: bAt}, []string{"whatsapp/a", "telegram/a"}},
		{drepo.ChatSearch{Since: bAt}, []string{"whatsapp/b"}},
		{drepo.ChatSearch{Since: aAt, Until: bAt}, []string{"whatsapp/a"}},
	} {
		w.filter.Query, w.filter.Limit = "rapat", 5
		page, err = ix.Search(ctx, w.filter)
		if err != nil || !slices.Equal(hitKeys(page), w.want) {
			t.Fatalf("window %+v = %v, %v; want %v", w.filter, hitKeys(page), err, w.want)
		}
	}

	// Edit, receipts that only move forward, revoke.
	if err := ix.UpdateText(ctx, "whatsapp", "1@s.whatsapp.net", "c", "makan malam?"); err != nil {
		t.Fatal(err)
	}
	if page, _ = ix.Search(ctx, drepo.ChatSearch{Channel: "whatsapp", Query: "malam", Limit: 5}); len(page.Messages) != 1 {
		t.Fatalf("edited text not searchable: %+v", page)
	}
	out := msg("d", "sent by me", 4, true)
	out.FromMe, out.Explicit, out.SentHere = true, true, true
	if err := ix.Save(ctx, out); err != nil {
		t.Fatal(err)
	}
	for _, r := range []valueobject.Receipt{valueobject.ReceiptRead, valueobject.ReceiptDelivered} {
		if err := ix.MarkReceipt(ctx, "whatsapp", "1@s.whatsapp.net", []string{"d", "a", "missing"}, r); err != nil {
			t.Fatal(err)
		}
	}
	got, err := ix.Get(ctx, "whatsapp", "1@s.whatsapp.net", "d")
	if err != nil || got.Receipt != valueobject.ReceiptRead || !got.Explicit || !got.SentHere {
		t.Fatalf("d = %+v, %v", got, err)
	}
	// A later save keeps the receipt, the explicit mark, and the sent-here mark.
	out.Explicit = false
	out.SentHere = false
	out.At = out.At.Add(time.Second)
	if err := ix.Save(ctx, out); err != nil {
		t.Fatal(err)
	}
	if got, _ = ix.Get(ctx, "whatsapp", "1@s.whatsapp.net", "d"); got.Receipt != valueobject.ReceiptRead || !got.Explicit || !got.SentHere {
		t.Fatalf("after resave d = %+v", got)
	}
	if got, _ = ix.Get(ctx, "whatsapp", "1@s.whatsapp.net", "a"); got.Receipt != valueobject.ReceiptNone {
		t.Fatal("a receipt landed on an incoming message")
	}
	if err := ix.Revoke(ctx, "whatsapp", "1@s.whatsapp.net", "a"); err != nil {
		t.Fatal(err)
	}
	if page, _ = ix.Search(ctx, drepo.ChatSearch{Channel: "whatsapp", Query: "pagi", Limit: 5}); len(page.Messages) != 0 {
		t.Fatalf("revoked message still found: %+v", page)
	}
	if _, err := ix.Get(ctx, "whatsapp", "x", "y"); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("missing err = %v", err)
	}

	// Purge is per channel.
	n, err := ix.Purge(ctx, "whatsapp", base.Add(3*time.Second))
	if err != nil || n != 2 {
		t.Fatalf("purged %d, %v", n, err)
	}
	if page, _ = ix.Search(ctx, drepo.ChatSearch{Channel: "telegram", Limit: 5}); len(page.Messages) != 1 {
		t.Fatalf("telegram purged too: %+v", page)
	}
}

// Media of an archived message is a generated projection of its raw
// payload: the message's own media first, then the media it quotes, and a
// kind filter matching either.
func TestChatMedia(t *testing.T) {
	ctx := context.Background()
	ix := openChatIndex(t)
	base := time.UnixMilli(1_700_000_000_000)
	at := func(sec int) time.Time { return base.Add(time.Duration(sec) * time.Second) }
	save := func(id, text, raw string, sec int) {
		t.Helper()
		m := drepo.ChatMessage{Channel: "whatsapp", Chat: "1@s.whatsapp.net", ID: id,
			At: at(sec), Text: text, Live: true}
		if raw != "" {
			m.Raw = json.RawMessage(raw)
		}
		if err := ix.Save(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	searchKind := func(kind valueobject.ChatMediaKind) []string {
		t.Helper()
		page, err := ix.Search(ctx, drepo.ChatSearch{Channel: "whatsapp", Kind: kind, Limit: 50})
		if err != nil {
			t.Fatal(err)
		}
		return hitKeys(page)
	}

	save("img", "[Image]", `{"imageMessage":{"mimetype":"image/jpeg"}}`, 1)
	save("qimg", "lihat ini", `{"extendedTextMessage":{"text":"lihat ini","contextInfo":{"stanzaID":"QID","quotedMessage":{"imageMessage":{"mimetype":"image/png"}}}}}`, 2)
	save("ownq", "[Video]", `{"videoMessage":{"mimetype":"video/mp4","contextInfo":{"stanzaID":"AUD","quotedMessage":{"audioMessage":{"mimetype":"audio/ogg"}}}}}`, 3)
	save("txt", "hi", `{"extendedTextMessage":{"text":"hi"}}`, 4)
	save("rev", "[Image]", `{"imageMessage":{"mimetype":"image/png"}}`, 5)
	save("noraw", "plain", "", 6)

	// Own media: id is the message's own, quoted is false.
	if got := searchKind(valueobject.ChatMediaImage); !slices.Equal(got, []string{"whatsapp/rev", "whatsapp/qimg", "whatsapp/img"}) {
		t.Fatalf("kind image = %v", got)
	}
	img, err := ix.Get(ctx, "whatsapp", "1@s.whatsapp.net", "img")
	if err != nil {
		t.Fatal(err)
	}
	want := []drepo.ChatMedia{{ID: "img", Kind: valueobject.ChatMediaImage, MediaType: "image/jpeg"}}
	if !slices.Equal(img.Media, want) {
		t.Fatalf("img media = %+v, want %+v", img.Media, want)
	}

	// Quoted media keeps the quoted message's id and answers the kind
	// filter even though the message itself carries none.
	qimg, err := ix.Get(ctx, "whatsapp", "1@s.whatsapp.net", "qimg")
	if err != nil {
		t.Fatal(err)
	}
	want = []drepo.ChatMedia{{ID: "QID", Kind: valueobject.ChatMediaImage, MediaType: "image/png", Quoted: true}}
	if !slices.Equal(qimg.Media, want) {
		t.Fatalf("qimg media = %+v, want %+v", qimg.Media, want)
	}

	// Own and quoted together: own video first, then the quoted audio;
	// each kind filter finds the message through its own side.
	if got := searchKind(valueobject.ChatMediaVideo); !slices.Equal(got, []string{"whatsapp/ownq"}) {
		t.Fatalf("kind video = %v", got)
	}
	if got := searchKind(valueobject.ChatMediaAudio); !slices.Equal(got, []string{"whatsapp/ownq"}) {
		t.Fatalf("kind audio = %v", got)
	}
	ownq, err := ix.Get(ctx, "whatsapp", "1@s.whatsapp.net", "ownq")
	if err != nil {
		t.Fatal(err)
	}
	want = []drepo.ChatMedia{
		{ID: "ownq", Kind: valueobject.ChatMediaVideo, MediaType: "video/mp4"},
		{ID: "AUD", Kind: valueobject.ChatMediaAudio, MediaType: "audio/ogg", Quoted: true},
	}
	if !slices.Equal(ownq.Media, want) {
		t.Fatalf("ownq media = %+v, want %+v", ownq.Media, want)
	}
	if got := searchKind(valueobject.ChatMediaDocument); len(got) != 0 {
		t.Fatalf("kind document = %v", got)
	}

	// Text only: no media, and no kind filter returns it.
	txt, err := ix.Get(ctx, "whatsapp", "1@s.whatsapp.net", "txt")
	if err != nil {
		t.Fatal(err)
	}
	if len(txt.Media) != 0 {
		t.Fatalf("txt media = %+v", txt.Media)
	}
	for _, kind := range []valueobject.ChatMediaKind{valueobject.ChatMediaImage, valueobject.ChatMediaVideo, valueobject.ChatMediaAudio, valueobject.ChatMediaDocument} {
		if got := searchKind(kind); slices.Contains(got, "whatsapp/txt") {
			t.Fatalf("kind %s returned the text-only message: %v", kind, got)
		}
	}

	// Revoke clears raw, so the generated media columns clear with it.
	if err := ix.Revoke(ctx, "whatsapp", "1@s.whatsapp.net", "rev"); err != nil {
		t.Fatal(err)
	}
	rev, err := ix.Get(ctx, "whatsapp", "1@s.whatsapp.net", "rev")
	if err != nil {
		t.Fatal(err)
	}
	if len(rev.Media) != 0 {
		t.Fatalf("revoked media = %+v", rev.Media)
	}
	if got := searchKind(valueobject.ChatMediaImage); !slices.Equal(got, []string{"whatsapp/qimg", "whatsapp/img"}) {
		t.Fatalf("kind image after revoke = %v", got)
	}

	// A message with no raw at all searches cleanly with and without a
	// kind filter.
	if page, err := ix.Search(ctx, drepo.ChatSearch{Channel: "whatsapp", Limit: 50}); err != nil || len(page.Messages) != 6 {
		t.Fatalf("all = %d messages, %v", len(page.Messages), err)
	}
	noraw, err := ix.Get(ctx, "whatsapp", "1@s.whatsapp.net", "noraw")
	if err != nil {
		t.Fatal(err)
	}
	if len(noraw.Media) != 0 {
		t.Fatalf("noraw media = %+v", noraw.Media)
	}
}

// hitKeys names each message of a page as channel/id, in order.
func hitKeys(page drepo.ChatSearchPage) []string {
	out := []string{}
	for _, m := range page.Messages {
		out = append(out, m.Channel+"/"+m.ID)
	}
	return out
}

// chatKeys names each chat as channel/chat, in order.
func chatKeys(chats []drepo.ChatSummary) []string {
	out := []string{}
	for _, c := range chats {
		out = append(out, c.Channel+"/"+c.Chat)
	}
	return out
}

// openChatIndex opens an empty application database with its chat index.
func openChatIndex(t *testing.T) *repochatindex.Repository {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return repochatindex.New(db)
}

// A chat lists by its newest message: the name, group flag, and sender side
// come from that message, and the count covers every row kept for the chat.
func TestChatsGroupByChannelAndChat(t *testing.T) {
	ctx := context.Background()
	ix := openChatIndex(t)
	base := time.UnixMilli(1_700_000_000_000)
	at := func(sec int) time.Time { return base.Add(time.Duration(sec) * time.Second) }
	for _, m := range []drepo.ChatMessage{
		// A direct chat whose newest message is incoming. It was saved first
		// but lists last: the list follows activity, not the order of saves.
		{Channel: "whatsapp", Chat: "1@s.whatsapp.net", ID: "a", Sender: "1@s.whatsapp.net", ChatName: "Lama", At: at(100), Text: "halo", Live: true},
		{Channel: "whatsapp", Chat: "1@s.whatsapp.net", ID: "b", Sender: "1@s.whatsapp.net", ChatName: "Ibu", At: at(150), Text: "sudah makan?", Live: true},
		// A group whose newest message is incoming.
		{Channel: "whatsapp", Chat: "120363@g.us", ID: "g1", Sender: "62812@s.whatsapp.net", ChatName: "Keluarga", Group: true, At: at(120), Text: "rapat", Live: true},
		{Channel: "whatsapp", Chat: "120363@g.us", ID: "g2", Sender: "62812@s.whatsapp.net", ChatName: "Keluarga", Group: true, At: at(200), Text: "oke", Live: true},
		// A direct chat whose newest message is the owner's.
		{Channel: "whatsapp", Chat: "2@s.whatsapp.net", ID: "c", Sender: "2@s.whatsapp.net", ChatName: "Budi", At: at(180), Text: "nanti ya", Live: true},
		{Channel: "whatsapp", Chat: "2@s.whatsapp.net", ID: "d", Sender: "628111@s.whatsapp.net", FromMe: true, ChatName: "Budi", At: at(190), Text: "siap", Live: true},
		// A direct chat whose newest message is the owner's, sent without a name:
		// the chat's name is the newest one it carries.
		{Channel: "whatsapp", Chat: "3@s.whatsapp.net", ID: "e", Sender: "3@s.whatsapp.net", ChatName: "Sari", At: at(170), Text: "besok ya", Live: true},
		{Channel: "whatsapp", Chat: "3@s.whatsapp.net", ID: "f", Sender: "628111@s.whatsapp.net", FromMe: true, At: at(185), Text: "oke", Live: true},
		{Channel: "telegram", Chat: "9", ID: "a", Sender: "9", ChatName: "Tele", At: at(250), Text: "ping", Live: true},
	} {
		if err := ix.Save(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	whatsapp, err := ix.Chats(ctx, "whatsapp", 10)
	if err != nil || !slices.Equal(chatKeys(whatsapp), []string{"whatsapp/120363@g.us", "whatsapp/2@s.whatsapp.net", "whatsapp/3@s.whatsapp.net", "whatsapp/1@s.whatsapp.net"}) {
		t.Fatalf("whatsapp chats = %v, %v", chatKeys(whatsapp), err)
	}
	group, owned, unnamed, incoming := whatsapp[0], whatsapp[1], whatsapp[2], whatsapp[3]
	if !group.Group || group.Messages != 2 || !group.LastAt.Equal(at(200)) || group.LastFromMe || group.ChatName != "Keluarga" {
		t.Fatalf("group = %+v", group)
	}
	if owned.Group || owned.Messages != 2 || !owned.LastAt.Equal(at(190)) || !owned.LastFromMe || owned.ChatName != "Budi" {
		t.Fatalf("chat ending in the owner's message = %+v", owned)
	}
	// The owner's newest message carries no name, so the chat keeps the name
	// of its newest message that has one.
	if unnamed.Group || unnamed.Messages != 2 || !unnamed.LastAt.Equal(at(185)) || !unnamed.LastFromMe || unnamed.ChatName != "Sari" {
		t.Fatalf("chat whose newest message carries no name = %+v", unnamed)
	}
	if incoming.Group || incoming.Messages != 2 || !incoming.LastAt.Equal(at(150)) || incoming.LastFromMe || incoming.ChatName != "Ibu" {
		t.Fatalf("chat ending in an incoming message = %+v", incoming)
	}
	all, err := ix.Chats(ctx, "", 10)
	if err != nil || !slices.Equal(chatKeys(all), []string{"telegram/9", "whatsapp/120363@g.us", "whatsapp/2@s.whatsapp.net", "whatsapp/3@s.whatsapp.net", "whatsapp/1@s.whatsapp.net"}) {
		t.Fatalf("all channels = %v, %v", chatKeys(all), err)
	}
	if tg := all[0]; tg.Messages != 1 || !tg.LastAt.Equal(at(250)) || tg.ChatName != "Tele" {
		t.Fatalf("telegram chat = %+v", tg)
	}
	if one, err := ix.Chats(ctx, "whatsapp", 1); err != nil || !slices.Equal(chatKeys(one), []string{"whatsapp/120363@g.us"}) {
		t.Fatalf("limit 1 = %v, %v", chatKeys(one), err)
	}
	for _, limit := range []int{0, 501} {
		if _, err := ix.Chats(ctx, "", limit); apperror.As(err).StatusCode() != 400 {
			t.Fatalf("limit %d err = %v", limit, err)
		}
	}
}

// DropChats removes one channel's chats except the keep set, counts both,
// leaves other channels alone, and takes the dropped messages out of
// search — the full-text index follows the delete.
func TestDropChatsKeepsOnlyNamedChats(t *testing.T) {
	ctx := context.Background()
	ix := openChatIndex(t)
	base := time.UnixMilli(1_700_000_000_000)
	at := func(sec int) time.Time { return base.Add(time.Duration(sec) * time.Second) }
	for _, m := range []drepo.ChatMessage{
		{Channel: "whatsapp", Chat: "keep@s.whatsapp.net", ID: "a", At: at(1), Text: "keptword first", Live: true},
		{Channel: "whatsapp", Chat: "keep@s.whatsapp.net", ID: "b", At: at(2), Text: "keptword second", Live: true},
		{Channel: "whatsapp", Chat: "drop@s.whatsapp.net", ID: "a", At: at(3), Text: "dropword hello", Live: true},
		{Channel: "whatsapp", Chat: "120363@g.us", ID: "g1", Group: true, At: at(4), Text: "groupdropword", Live: true},
		{Channel: "telegram", Chat: "9", ID: "a", At: at(5), Text: "dropword telegram", Live: true},
	} {
		if err := ix.Save(ctx, m); err != nil {
			t.Fatal(err)
		}
	}

	chats, messages, err := ix.DropChats(ctx, "whatsapp", []string{"keep@s.whatsapp.net"})
	if err != nil || chats != 2 || messages != 2 {
		t.Fatalf("dropped %d chats, %d messages, %v; want 2 and 2", chats, messages, err)
	}
	// The dropped messages are gone from search; the kept chat and the other
	// channel still answer.
	if page, _ := ix.Search(ctx, drepo.ChatSearch{Channel: "whatsapp", Query: "dropword", Limit: 5}); len(page.Messages) != 0 {
		t.Fatalf("a dropped message is still searchable: %+v", page.Messages)
	}
	if page, _ := ix.Search(ctx, drepo.ChatSearch{Channel: "whatsapp", Query: "groupdropword", Limit: 5}); len(page.Messages) != 0 {
		t.Fatalf("a dropped group message is still searchable: %+v", page.Messages)
	}
	if page, _ := ix.Search(ctx, drepo.ChatSearch{Channel: "whatsapp", Query: "keptword", Limit: 5}); len(page.Messages) != 2 {
		t.Fatalf("the kept chat lost messages: %+v", page.Messages)
	}
	if page, _ := ix.Search(ctx, drepo.ChatSearch{Channel: "telegram", Query: "dropword", Limit: 5}); len(page.Messages) != 1 {
		t.Fatalf("another channel was touched: %+v", page.Messages)
	}
	if left, _ := ix.Chats(ctx, "whatsapp", 10); len(left) != 1 || left[0].Chat != "keep@s.whatsapp.net" || left[0].Messages != 2 {
		t.Fatalf("whatsapp chats after the drop = %+v", left)
	}

	// An empty keep drops every chat of the channel; repeating it drops none.
	chats, messages, err = ix.DropChats(ctx, "whatsapp", nil)
	if err != nil || chats != 1 || messages != 2 {
		t.Fatalf("empty-keep drop = %d chats, %d messages, %v; want 1 and 2", chats, messages, err)
	}
	chats, messages, err = ix.DropChats(ctx, "whatsapp", []string{})
	if err != nil || chats != 0 || messages != 0 {
		t.Fatalf("repeat drop = %d chats, %d messages, %v; want 0 and 0", chats, messages, err)
	}
	if page, _ := ix.Search(ctx, drepo.ChatSearch{Channel: "telegram", Limit: 5}); len(page.Messages) != 1 {
		t.Fatalf("telegram after the empty-keep drop = %+v", page.Messages)
	}
}

// Coverage gives each channel's count and its oldest and newest message; a
// channel with nothing reports nothing.
func TestCoverageReportsEachChannel(t *testing.T) {
	ctx := context.Background()
	ix := openChatIndex(t)
	base := time.UnixMilli(1_700_000_000_000)
	at := func(sec int) time.Time { return base.Add(time.Duration(sec) * time.Second) }
	for _, m := range []drepo.ChatMessage{
		{Channel: "whatsapp", Chat: "1@s.whatsapp.net", ID: "a", At: at(100), Text: "halo", Live: true},
		{Channel: "whatsapp", Chat: "1@s.whatsapp.net", ID: "b", At: at(150), Text: "sudah makan?", Live: true},
		{Channel: "whatsapp", Chat: "2@s.whatsapp.net", ID: "c", At: at(200), Text: "oke", Live: true},
		{Channel: "telegram", Chat: "9", ID: "a", At: at(250), Text: "ping", Live: true},
	} {
		if err := ix.Save(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	all, err := ix.Coverage(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	// Channels in name order: telegram holds one message at 250s, whatsapp
	// three from 100s to 200s.
	want := []drepo.ChatStats{
		{Channel: "telegram", Messages: 1, OldestAt: at(250), NewestAt: at(250)},
		{Channel: "whatsapp", Messages: 3, OldestAt: at(100), NewestAt: at(200)},
	}
	if len(all) != len(want) {
		t.Fatalf("coverage = %+v, want %d channels", all, len(want))
	}
	for i, w := range want {
		if g := all[i]; g.Channel != w.Channel || g.Messages != w.Messages || !g.OldestAt.Equal(w.OldestAt) || !g.NewestAt.Equal(w.NewestAt) {
			t.Fatalf("coverage[%d] = %+v, want %+v", i, g, w)
		}
	}
	if one, err := ix.Coverage(ctx, "whatsapp"); err != nil || len(one) != 1 || one[0].Messages != 3 {
		t.Fatalf("whatsapp coverage = %+v, %v", one, err)
	}
	if none, err := ix.Coverage(ctx, "signal"); err != nil || len(none) != 0 {
		t.Fatalf("channel with nothing = %+v, %v", none, err)
	}
}
