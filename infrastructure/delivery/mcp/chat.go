package deliverymcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	appchannel "github.com/jahrulnr/nusashell/application/channel"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/service/mcp"
)

// chatOffset is the zone's current offset as the +hh:mm an RFC3339 time
// carries, so a tool description never names a zone the answers do not use.
func chatOffset(loc *time.Location) string {
	_, secs := time.Now().In(loc).Zone()
	sign, mins := "+", secs/60
	if mins < 0 {
		sign, mins = "-", -mins
	}
	return fmt.Sprintf("%s%02d:%02d", sign, mins/60, mins%60)
}

// chatWindow turns the tools' since/until/days into the index's window.
// days is a shortcut for "the last N days", and an explicit since wins.
func chatWindow(since, until string, days int, now time.Time) (time.Time, time.Time, error) {
	var from, to time.Time
	var err error
	if s := strings.TrimSpace(since); s != "" {
		if from, err = time.Parse(time.RFC3339, s); err != nil {
			return time.Time{}, time.Time{}, fmt.Errorf("since must be an RFC3339 time with an offset: %v", err)
		}
	}
	if u := strings.TrimSpace(until); u != "" {
		if to, err = time.Parse(time.RFC3339, u); err != nil {
			return time.Time{}, time.Time{}, fmt.Errorf("until must be an RFC3339 time with an offset: %v", err)
		}
	}
	if from.IsZero() && days > 0 {
		from = now.AddDate(0, 0, -days)
	}
	return from, to, nil
}

// chatMedia is one media payload a kept message carries, its own or a
// quoted one; mediaId is what chat_media takes as id.
type chatMedia struct {
	MediaID   string `json:"mediaId"`
	Kind      string `json:"kind"`
	MediaType string `json:"mediaType,omitempty"`
	Quoted    bool   `json:"quoted,omitempty"`
}

type chatHit struct {
	At         string          `json:"at"` // RFC3339, in the server's zone
	Channel    string          `json:"channel"`
	Chat       string          `json:"chat"`
	ChatName   string          `json:"chatName,omitempty"`
	Sender     string          `json:"sender,omitempty"`
	SenderName string          `json:"senderName,omitempty"`
	Group      bool            `json:"group,omitempty"`
	FromMe     bool            `json:"fromMe,omitempty"`
	Text       string          `json:"text"`
	Raw        json.RawMessage `json:"raw,omitempty"`
	Media      []chatMedia     `json:"media,omitempty"`
}

type chatSearchResult struct {
	Messages   []chatHit `json:"messages"`
	NextCursor string    `json:"nextCursor,omitempty"`
}

type chatListRow struct {
	Channel    string `json:"channel"`
	Chat       string `json:"chat"`
	ChatName   string `json:"chatName,omitempty"`
	Group      bool   `json:"group,omitempty"`
	Messages   int    `json:"messages"`
	LastAt     string `json:"lastAt"`
	LastFromMe bool   `json:"lastFromMe"`
}

type chatCoverageRow struct {
	Channel  string `json:"channel"`
	Messages int    `json:"messages"`
	OldestAt string `json:"oldestAt"`
	NewestAt string `json:"newestAt"`
}

type chatListResult struct {
	Chats    []chatListRow     `json:"chats"`
	Coverage []chatCoverageRow `json:"coverage"`
}

// chatMediaFile is the JSON a chat_media answer carries: what was asked
// for, what the file is, and where it went — path only when it was saved.
type chatMediaFile struct {
	Channel   string `json:"channel"`
	Chat      string `json:"chat"`
	ID        string `json:"id"`
	MediaType string `json:"mediaType"`
	Size      int    `json:"size"`
	Path      string `json:"path,omitempty"`
}

// Chat is the "chat" server: the messages the owner's chat channels kept
// for search — their WhatsApp and Telegram chats, not this thread's
// history and not a room's messages. Every time it answers with, and every
// offset its descriptions name, is written in loc.
func Chat(app *appchannel.App, notifyOwner func(context.Context, string, string, bool) (int, error), loc *time.Location) Catalog {
	chatTime := func(t time.Time) string { return t.In(loc).Format(time.RFC3339) }
	zone := chatOffset(loc)
	channelArg := str(`The channel to read: "whatsapp" or "telegram"; empty reads every channel`)
	limitArg := map[string]any{"type": "integer", "description": "Most rows to return (default 20, at most 100)"}
	return Catalog{
		Name:    "chat",
		Purpose: "Search the chat channels' kept messages",
		Tools: []mcp.Tool{
			{Name: "search", ReadOnly: true, Description: oneLine(`Search the chat channels' archive — the WhatsApp and Telegram messages the
				owner kept for search, not this thread's history and not a room's messages. To brief the owner, list first
				to see which chats are active and how far the archive reaches, then read one chat's window with chat and
				since (or days), page with cursor, repeating the same arguments, and only then summarize. query is one phrase
				matched case-insensitively (empty matches every message); since is inclusive, until is exclusive, and days
				is a shortcut for the last N days that an explicit since overrides. kind keeps only messages that carry
				media of that kind (image, video, audio, or document), counting media they quote. Each message lists its
				media under media: mediaId, kind, mediaType, and quoted (true when the message quotes that media instead
				of carrying it). The text of a media message is only a placeholder such as [Image], [Video], or [Audio].
				To see or hear the media, call chat_media with the message's channel, the chat, and the mediaId. A message
				deleted for everyone loses its text and media and can no longer be found, but its row still counts in the
				message totals and in coverage. Retention may have dropped older messages, so when coverage does not reach
				the window, say so instead of reporting silence. Newest first; every time is RFC3339 with the ` + zone + ` offset.`),
				InputSchema: schema(map[string]any{
					"query":   str("One phrase to find; empty matches every message"),
					"channel": channelArg,
					"chat":    str("Only this chat's id, as list shows it"),
					"sender":  str("Only this sender's id"),
					"since":   str("RFC3339 lower bound, inclusive; e.g. 2026-12-02T00:00:00" + zone),
					"until":   str("RFC3339 upper bound, exclusive; e.g. 2026-12-03T00:00:00" + zone),
					"days":    map[string]any{"type": "integer", "description": "Shortcut for the last N days; since wins when both are given; counts back from now, not from midnight; use since for a calendar boundary"},
					"kind":    map[string]any{"type": "string", "enum": []string{"image", "video", "audio", "document"}, "description": "Only messages carrying media of this kind, own or quoted"},
					"limit":   limitArg,
					"cursor":  str("nextCursor of the previous page; repeat every other argument with it"),
					"raw":     flag("Include each message's channel payload (large; off by default)"),
				})},
			{Name: "notify_owner", Description: oneLine(`NusaBoss only: send a short message to the owner's linked chats and track its delivery. Use it only when the owner should hear away from the screen; most reports stay in the NusaBoss thread. text is required, at most 2000 characters; urgent marks it urgent.`),
				InputSchema: schema(map[string]any{
					"text":   str("The phone-length message for the owner, at most 2000 characters"),
					"urgent": flag("Mark the message urgent"),
				}, "text")},
			{Name: "list", ReadOnly: true, Description: oneLine(`List the chats the chat channels' accounts have messages from, newest activity first, with
				each chat's channel, id, name, group flag, message count, last message time, and whether the last message is
				the owner's (lastFromMe false on a recent chat means it is still unreplied), plus coverage: per channel how
				many messages the archive holds and its oldest and newest time. Start here for "what chats do I have today"
				or "what did I miss": then pick a chat id and read its window with search. The archive keeps text, and a media
				file is read with chat_media. It may start later than the conversation did, so check coverage before calling anything quiet. Every time is
				RFC3339 with the ` + zone + ` offset.`),
				InputSchema: schema(map[string]any{"channel": channelArg, "limit": limitArg})},
			{Name: "chat_media", ReadOnly: true, Description: oneLine(`Read one archived media file of a WhatsApp or Telegram message. A picture
				comes back inline when it is an image of at most 1 MiB. Anything else, including video, audio, a document,
				and a larger image, is saved and its absolute path is returned. Pass the channel, the chat, and the id
				exactly as chat_search returned them: id is the mediaId from a message's media list. Only messages kept in
				the archive can be read. A quoted media whose original message is not in the archive returns not found.
				Telegram has no media download. This is the only way to read a media file: do not open the archive database
				or the channel's session files for it.`),
				InputSchema: schema(map[string]any{
					"channel": str(`The channel of the message: "whatsapp" or "telegram"`),
					"chat":    str("The chat's id, as chat_search shows it"),
					"id":      str("The mediaId from a message's media list in chat_search"),
				}, "channel", "chat", "id")},
		},
		Call: func(ctx context.Context, convID string, tool string, args json.RawMessage) (mcp.Result, error) {
			switch tool {
			case "notify_owner":
				var in struct {
					Text   string `json:"text"`
					Urgent bool   `json:"urgent"`
				}
				if err := decode(args, &in); err != nil {
					return mcp.Result{}, err
				}
				if notifyOwner == nil {
					return mcp.Result{}, errors.New("notify_owner is not available")
				}
				count, err := notifyOwner(ctx, convID, in.Text, in.Urgent)
				if err != nil {
					return mcp.Result{}, err
				}
				if count == 0 {
					return mcp.TextResult("no chat is linked to NusaBoss, so nothing was sent — put it in your reply to this thread instead"), nil
				}
				return mcp.TextResult(fmt.Sprintf("sent to %d linked chat(s); delivery is tracked in NusaBoss", count)), nil
			case "search":
				var in struct {
					Query   string `json:"query"`
					Channel string `json:"channel"`
					Chat    string `json:"chat"`
					Sender  string `json:"sender"`
					Since   string `json:"since"`
					Until   string `json:"until"`
					Days    int    `json:"days"`
					Kind    string `json:"kind"`
					Limit   int    `json:"limit"`
					Cursor  string `json:"cursor"`
					Raw     bool   `json:"raw"`
				}
				if err := decode(args, &in); err != nil {
					return mcp.Result{}, err
				}
				from, to, err := chatWindow(in.Since, in.Until, in.Days, time.Now())
				if err != nil {
					return mcp.Result{}, err
				}
				kind, err := valueobject.ParseChatMediaKind(in.Kind)
				if err != nil {
					return mcp.Result{}, err
				}
				page, err := app.Search(ctx, drepo.ChatSearch{Channel: in.Channel, Query: in.Query, Chat: in.Chat,
					Sender: in.Sender, Cursor: in.Cursor, Limit: chatLimit(in.Limit), Since: from, Until: to, Kind: kind, Raw: in.Raw})
				if err != nil {
					return mcp.Result{}, err
				}
				out := chatSearchResult{Messages: make([]chatHit, 0, len(page.Messages)), NextCursor: page.NextCursor}
				for _, m := range page.Messages {
					hit := chatHit{At: chatTime(m.At), Channel: m.Channel, Chat: m.Chat, ChatName: m.ChatName,
						Sender: m.Sender, SenderName: m.SenderName, Group: m.Group, FromMe: m.FromMe, Text: m.Text, Raw: m.Raw}
					for _, mm := range m.Media {
						hit.Media = append(hit.Media, chatMedia{MediaID: mm.ID, Kind: string(mm.Kind), MediaType: mm.MediaType, Quoted: mm.Quoted})
					}
					out.Messages = append(out.Messages, hit)
				}
				return jsonResult(out, nil)
			case "list":
				var in struct {
					Channel string `json:"channel"`
					Limit   int    `json:"limit"`
				}
				if err := decode(args, &in); err != nil {
					return mcp.Result{}, err
				}
				summaries, err := app.ChatSummaries(ctx, in.Channel, chatLimit(in.Limit))
				if err != nil {
					return mcp.Result{}, err
				}
				coverage, err := app.ChatCoverage(ctx, in.Channel)
				if err != nil {
					return mcp.Result{}, err
				}
				out := chatListResult{Chats: make([]chatListRow, 0, len(summaries)), Coverage: make([]chatCoverageRow, 0, len(coverage))}
				for _, s := range summaries {
					out.Chats = append(out.Chats, chatListRow{Channel: s.Channel, Chat: s.Chat, ChatName: s.ChatName, Group: s.Group,
						Messages: s.Messages, LastAt: chatTime(s.LastAt), LastFromMe: s.LastFromMe})
				}
				for _, c := range coverage {
					out.Coverage = append(out.Coverage, chatCoverageRow{Channel: c.Channel, Messages: c.Messages,
						OldestAt: chatTime(c.OldestAt), NewestAt: chatTime(c.NewestAt)})
				}
				return jsonResult(out, nil)
			case "chat_media":
				var in struct {
					Channel string `json:"channel"`
					Chat    string `json:"chat"`
					ID      string `json:"id"`
				}
				if err := decode(args, &in); err != nil {
					return mcp.Result{}, err
				}
				if in.Channel == "" || in.Chat == "" || in.ID == "" {
					return mcp.Result{}, errors.New("channel, chat, and id are required")
				}
				file, err := app.MediaFile(ctx, in.Channel, in.Chat, in.ID)
				if err != nil {
					return mcp.Result{}, err
				}
				out := chatMediaFile{Channel: in.Channel, Chat: in.Chat, ID: in.ID, MediaType: file.MediaType, Size: len(file.Data)}
				var blocks []mcp.Content
				if strings.HasPrefix(file.MediaType, "image/") && len(file.Data) <= maxInlineImage {
					blocks = append(blocks, mcp.Content{Type: "image", Data: base64.StdEncoding.EncodeToString(file.Data), MimeType: file.MediaType})
				} else {
					path, err := app.SaveMedia(ctx, file)
					if err != nil {
						return mcp.Result{}, err
					}
					out.Path = path
				}
				raw, err := json.MarshalIndent(out, "", " ")
				if err != nil {
					return mcp.Result{}, err
				}
				return mcp.Result{Content: append([]mcp.Content{{Type: "text", Text: string(raw)}}, blocks...)}, nil
			}
			return mcp.Result{}, fmt.Errorf("unknown tool %q", tool)
		},
	}
}

// chatLimit bounds one page: 20 by default, never more than 100.
func chatLimit(n int) int {
	switch {
	case n < 1:
		return 20
	case n > 100:
		return 100
	}
	return n
}
