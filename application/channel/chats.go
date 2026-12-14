package appchannel

import (
	"context"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
)

// ChatsQuery selects linked chats for one page, or the single chat a
// saved selection names by Key.
type ChatsQuery struct {
	Q      string
	Key    string
	Offset int
	Limit  int
}

// ChatPage is one page of linked chats and how many matched the query.
type ChatPage struct {
	Items []LinkView
	Total int
}

// ChatsPage lists every chat linked to any room — the chats NusaShell can
// write to. q keeps the links whose display, chat id, and channel carry
// every one of its words; offset/limit cut the repository-ordered matches
// to one page. A Key answers the one chat it names instead, with q,
// offset, and limit not applied.
func (a *App) ChatsPage(ctx context.Context, q ChatsQuery) (ChatPage, error) {
	links, err := a.links.List(ctx)
	if err != nil {
		return ChatPage{}, err
	}
	if q.Key != "" {
		for i := range links {
			if links[i].Chat().Key() == q.Key {
				return ChatPage{Items: linkViews(links[i : i+1]), Total: 1}, nil
			}
		}
		return ChatPage{Items: []LinkView{}, Total: 0}, nil
	}
	words := strings.Fields(strings.ToLower(q.Q))
	matched := make([]aggregate.ChannelLink, 0, len(links))
	for _, l := range links {
		haystack := strings.ToLower(l.Display() + " " + l.Chat().ChatID() + " " + l.Chat().Channel())
		ok := true
		for _, w := range words {
			if !strings.Contains(haystack, w) {
				ok = false
				break
			}
		}
		if ok {
			matched = append(matched, l)
		}
	}
	total := len(matched)
	start := q.Offset
	if start < 0 {
		start = 0
	}
	if start > total {
		start = total
	}
	end := total
	if q.Limit < end-start {
		end = start + q.Limit
	}
	if end < start {
		end = start
	}
	return ChatPage{Items: linkViews(matched[start:end]), Total: total}, nil
}
