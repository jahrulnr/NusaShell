package appchannel

import (
	"context"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// progressRoom is one room's pending progress: the stretches waiting to go
// out, the turn fact they belong to, and the worker that sends them in
// order. last is the last stretch that reached the chat — the final reply
// compares against it so a closing answer already said is not repeated.
type progressRoom struct {
	pending []string
	fact    valueobject.ChannelTurnFact
	last    string
	wake    chan struct{}
	done    chan struct{}
	finish  bool
}

// Progress queues one stretch of text a running chat turn said before it went on
// working (ADR-0015 §9). It returns at once; a worker sends it right away, as a
// message of its own. Only the channel's own pace can hold it back.
func (a *App) Progress(convID string, fact valueobject.ChannelTurnFact, text string) {
	text = strings.TrimSpace(valueobject.SpokenReply(text))
	if text == "" {
		return
	}
	src := fact.Source
	if !fact.Routing.ReplyToOrigin || src.Actor == nil {
		return
	}
	if _, err := valueobject.NewChatRef(src.Channel, src.Actor.ChatID, src.Actor.Thread); err != nil {
		return
	}
	a.mu.Lock()
	st := a.progress[convID]
	if st == nil {
		st = &progressRoom{wake: make(chan struct{}, 1), done: make(chan struct{})}
		a.progress[convID] = st
		// The worker starts once, with the state: one that left on the
		// app's context never comes back, and text queued after that is
		// simply never sent.
		a.wg.Go(func() { a.progressWorker(convID, st) })
	}
	st.pending = append(st.pending, text)
	st.fact = fact
	a.mu.Unlock()
	select {
	case st.wake <- struct{}{}:
	default:
	}
}

// finishProgress sends what still waits for the room's turn and returns the last stretch that reached the chat, "" when none did. The
// final reply is sent only after it returns, so it always arrives last.
func (a *App) finishProgress(convID string) string {
	a.mu.Lock()
	st := a.progress[convID]
	if st == nil {
		a.mu.Unlock()
		return ""
	}
	delete(a.progress, convID)
	st.finish = true
	a.mu.Unlock()
	select {
	case st.wake <- struct{}{}:
	default:
	}
	<-st.done
	a.mu.Lock()
	last := st.last
	a.mu.Unlock()
	return last
}

// progressWorker is a room's only progress sender: it sends the pending
// stretches one by one, in order, and exits once the turn has finished and
// nothing is left.
func (a *App) progressWorker(convID string, st *progressRoom) {
	defer close(st.done)
	for {
		a.mu.Lock()
		if len(st.pending) > 0 {
			text, fact := st.pending[0], st.fact
			st.pending = st.pending[1:]
			a.mu.Unlock()
			a.sendProgress(convID, st, fact, text)
			continue
		}
		finish := st.finish
		a.mu.Unlock()
		if finish {
			return
		}
		select {
		case <-st.wake:
		case <-a.ctx.Done():
			return
		}
	}
}

// sendProgress runs one stretch through the per-send gates and delivers it;
// a stretch any gate refuses is dropped. The channel's replies rule, the
// chat's link, and the sender's admission are all read fresh for every
// send: a restriction that landed mid-turn applies to the next update.
func (a *App) sendProgress(convID string, st *progressRoom, fact valueobject.ChannelTurnFact, text string) {
	src := fact.Source
	if a.replies(context.Background(), src.Channel) != enum.ChannelRepliesProgress {
		return
	}
	chat, err := valueobject.NewChatRef(src.Channel, src.Actor.ChatID, src.Actor.Thread)
	if err != nil {
		return
	}
	ctx := context.Background()
	link, err := a.links.Find(ctx, chat)
	if err != nil || link.ConversationID() != convID {
		return
	}
	adm := a.admission(ctx, dservice.AdmitQuery{Channel: src.Channel, Sender: src.Actor.Identities,
		ChatID: src.Actor.ChatID, Group: src.Actor.Group, SenderName: src.Sender})
	if !adm.Admit {
		return
	}
	ch, ok := a.Channel(src.Channel)
	if !ok {
		a.log.Warn("could not send a progress update: the channel is not registered", "channel", src.Channel)
		return
	}
	sctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	_, err = sendText(sctx, ch, chat, text)
	cancel()
	if err != nil {
		a.log.Warn("could not send a progress update", "channel", src.Channel, "error", err)
		return
	}
	a.mu.Lock()
	st.last = text
	a.mu.Unlock()
}

// replies answers a channel's replies rule (ADR-0015 §9): final when the
// contacts are not wired or the read fails — progress is opt-in, never a
// silent default.
func (a *App) replies(ctx context.Context, channel string) enum.ChannelReplies {
	a.mu.Lock()
	contacts := a.contacts
	a.mu.Unlock()
	if contacts == nil {
		return enum.ChannelRepliesFinal
	}
	r, err := contacts.Replies(ctx, channel)
	if err != nil {
		a.log.Warn("could not read the channel's replies rule; sending the final reply only", "channel", channel, "error", err)
		return enum.ChannelRepliesFinal
	}
	return r
}
