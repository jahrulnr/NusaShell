package job

import (
	"context"
	"errors"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// WarmCache is what a finished harness turn says about the prompt cache its
// last model call left at the provider.
type WarmCache struct {
	// ExpiresAt is that call's start plus the lifetime of its cache.
	ExpiresAt time.Time
	// Foldable reports that idle compaction is on and the room has history
	// to fold.
	Foldable bool
	// Ping sends the last request again to keep the cache warm and answers
	// the new expiry. An error means the cache is not worth another ping.
	// Nil when keep-alive is off or the request cannot be repeated cheaply.
	Ping func(ctx context.Context) (time.Time, error)
	// MaxPings is how many pings cost no more than caching the prompt again.
	MaxPings int
}

const (
	// cachePingOutputTokens is the smallest output cap every wire accepts:
	// the Responses API refuses less.
	cachePingOutputTokens = 16
	cachePingTimeout      = time.Minute
	// cachePingMaxOutputBytes cuts a provider that ignores the cap: far more
	// text than cachePingOutputTokens can be, far less than a full reply.
	cachePingMaxOutputBytes = 2048
)

// cachePing builds the keep-alive ping a finished turn leaves behind: the
// room's last request, sent again with a small output cap so it reads the
// same cached prefix. turnCtx carries the room and project the local-models
// gate reads; the ping's own ctx — the room's warm entry — cuts it in
// flight. The provider and credential are re-resolved on every ping: the
// provider or model may be gone, the endpoint may have moved, or the
// project may now allow local models only. The room's aggregate is never
// touched — each ping sends a fresh RequestCopy, so appends and usage stay
// on the copy, and no event is published.
func (d Deps) cachePing(turnCtx context.Context, convID string, request *aggregate.Conversation, driver EnvironmentDriver, prov *aggregate.Provider, model entity.Model, style enum.Style, svc dservice.TextModelService) func(context.Context) (time.Time, error) {
	capped := model
	out := cachePingOutputTokens
	capped.SetMaxOutputTokens(&out)
	return func(ctx context.Context) (time.Time, error) {
		callCtx, cancel := context.WithTimeout(context.WithoutCancel(turnCtx), cachePingTimeout)
		defer cancel()
		stop := context.AfterFunc(ctx, cancel)
		defer stop()

		newProv, _, _, err := d.resolveProvider(callCtx, convID, request, driver, prov.ID(), model.ID())
		if err != nil {
			return time.Time{}, err
		}
		if newProv.Endpoint() != prov.Endpoint() {
			return time.Time{}, errors.New("provider endpoint changed")
		}
		bearer, err := d.credential(callCtx, newProv)
		if err != nil {
			return time.Time{}, err
		}
		fresh := request.RequestCopy(len(request.Messages()), request.Tools())
		start := time.Now()
		before := fresh.Usage()
		sent := 0
		sendErr := svc.Send(valueobject.WithCallPurpose(callCtx, enum.CallPurposeKeepAlive),
			fresh, newProv, bearer.Token, bearer.AccountID, capped, func(ev event.TurnEvent) {
				sent += len(ev.Delta())
				if sent > cachePingMaxOutputBytes {
					cancel()
				}
			})
		after := fresh.Usage()
		read := after.CacheReadTokens() - before.CacheReadTokens()
		prompt := after.InputTokens() - before.InputTokens() + read + after.CacheWriteTokens() - before.CacheWriteTokens()
		// The verdict is the usage, not the Send error: a reply cut at
		// cachePingMaxOutputBytes ends as an error although the cache was read.
		if read > 0 && read*2 >= prompt {
			return start.Add(model.PromptCacheLifetime(style, newProv.Endpoint(), fresh.PromptCacheRejected())), nil
		}
		if sendErr != nil {
			return time.Time{}, sendErr
		}
		return time.Time{}, errors.New("the ping did not read the cached prompt")
	}
}
