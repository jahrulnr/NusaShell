// Package planusage keeps cached subscription-usage readings of configured
// agents and API providers. Reads are coordinated here: when they run, how
// their failures are retained, and which changes are broadcast.
package planusage

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"time"

	appprovider "github.com/jahrulnr/nusashell/application/provider"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

const (
	readTimeout      = 30 * time.Second
	iconSuccessCache = 24 * time.Hour
	iconFailureCache = time.Hour
	// afterTurnThrottle spaces automatic reads of one subject. A click on
	// the ring still reads at once.
	afterTurnThrottle = 5 * time.Minute
	// A subject that answers 429 is left alone for the wait the provider
	// named, and never less than limitedWaitMin; each 429 in a row doubles
	// that floor up to limitedWaitMax. A provider's wait is cut at
	// retryAfterMax so one bad header cannot silence a subject for good.
	limitedWaitMin = 5 * time.Minute
	limitedWaitMax = time.Hour
	retryAfterMax  = 24 * time.Hour
	// resetCheckEvery is how often the reset watcher looks for windows
	// whose reset time passed; resetGrace keeps it from firing on a reset
	// that just ticked over.
	resetCheckEvery = time.Minute
	resetGrace      = time.Minute
)

// Kind identifies which configured subject a usage reading belongs to.
type Kind string

const (
	KindAgent    Kind = "agent"
	KindProvider Kind = "provider"
)

// Reading is the cached usage picture of one subject. Usage and ReadAt stay
// at the last successful read when a later attempt fails; Error is the last
// attempt's failure text.
type Reading struct {
	Kind   Kind
	ID     string
	Name   string
	Usage  valueobject.PlanUsage
	ReadAt time.Time
	Error  string
}

// Deps are the use case's outside capabilities.
type Deps struct {
	Agents    drepo.Agent
	Providers drepo.Provider
	Source    dservice.PlanUsageSource
	Favicons  dservice.FaviconSource
	// Credentials resolves the bearer material a provider usage read
	// sends.
	Credentials appprovider.CredentialResolver
	// Notify is called after an attempt whose resulting Reading differs from
	// the cached one. It runs synchronously after the cache update.
	Notify func(Reading)
	// Lifetime bounds fire-and-forget reads started after a turn.
	Lifetime context.Context
	// Now is the cache clock; nil uses time.Now. Tests inject it for the
	// after-turn throttle.
	Now func() time.Time
}

type attempt struct {
	done    chan struct{}
	reading Reading
	err     error
}

type entry struct {
	reading   Reading
	attempted bool
	inFlight  *attempt
	lastStart time.Time
	// limits counts 429 answers in a row, limitedUntil ends the quiet the
	// last one started, and limitedErr is what a read refused inside it
	// answers.
	limits       int
	limitedUntil time.Time
	limitedErr   error
}

type iconAttempt struct {
	done chan struct{}
	icon valueobject.Icon
	err  error
}

type iconEntry struct {
	icon      valueobject.Icon
	err       error
	expiresAt time.Time
	inFlight  *iconAttempt
}

// App is the plan-usage cache.
type App struct {
	deps Deps
	now  func() time.Time

	mu      sync.Mutex
	entries map[string]*entry
	icons   map[string]*iconEntry
}

func New(deps Deps) *App {
	if deps.Lifetime == nil {
		deps.Lifetime = context.Background()
	}
	now := deps.Now
	if now == nil {
		now = time.Now
	}
	return &App{deps: deps, now: now, entries: make(map[string]*entry), icons: make(map[string]*iconEntry)}
}

func cacheKey(kind Kind, id string) string { return string(kind) + "/" + id }

// Readings returns the cached readings, agents in their List order followed
// by providers in theirs. A subject with no usage meter is listed too, with
// its brand and no windows; subjects never attempted and subjects no longer
// in the store are omitted.
func (a *App) Readings(ctx context.Context) ([]Reading, error) {
	agents, err := a.deps.Agents.List(ctx)
	if err != nil {
		return nil, err
	}
	providers, err := a.deps.Providers.List(ctx)
	if err != nil {
		return nil, err
	}
	// Thresholds are read live on every return — a threshold edit shows on
	// the next Readings call with no refresh and no cache invalidation.
	thresholds := make(map[string]valueobject.BalanceThresholds, len(providers))
	for _, provider := range providers {
		thresholds[provider.ID()] = provider.BalanceThresholds()
	}
	alive := make(map[string]bool, len(agents)+len(providers))
	for _, agent := range agents {
		alive[cacheKey(KindAgent, agent.ID())] = true
	}
	for _, provider := range providers {
		alive[cacheKey(KindProvider, provider.ID())] = true
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for key := range a.entries {
		if !alive[key] {
			delete(a.entries, key)
		}
	}
	out := make([]Reading, 0, len(agents)+len(providers))
	for _, agent := range agents {
		if ent := a.entries[cacheKey(KindAgent, agent.ID())]; ent != nil && ent.attempted {
			out = append(out, ent.reading)
		}
	}
	for _, provider := range providers {
		if ent := a.entries[cacheKey(KindProvider, provider.ID())]; ent != nil && ent.attempted {
			out = append(out, ent.reading)
		}
	}
	for i := range out {
		out[i] = withBalanceTone(out[i], thresholds[out[i].ID])
	}
	return out, nil
}

// ProviderIcon returns the configured provider endpoint's site icon. Reads
// are cached by endpoint host: a hit for one day, a miss for one hour, and
// concurrent misses share one network lookup.
func (a *App) ProviderIcon(ctx context.Context, id string) (valueobject.Icon, error) {
	provider, err := a.deps.Providers.Load(ctx, id)
	if err != nil {
		return valueobject.Icon{}, err
	}
	if a.deps.Favicons == nil {
		return valueobject.Icon{}, apperror.NewNotFoundError("provider icon", nil)
	}
	endpoint, err := url.Parse(provider.Endpoint())
	if err != nil || endpoint.Host == "" {
		return valueobject.Icon{}, apperror.NewNotFoundError("provider icon", err)
	}
	key := strings.ToLower(endpoint.Host)
	now := a.now()
	a.mu.Lock()
	ent := a.icons[key]
	if ent != nil {
		if ent.inFlight != nil {
			flight := ent.inFlight
			a.mu.Unlock()
			select {
			case <-flight.done:
				return flight.icon, flight.err
			case <-ctx.Done():
				return valueobject.Icon{}, ctx.Err()
			}
		}
		if now.Before(ent.expiresAt) {
			icon, err := ent.icon, ent.err
			a.mu.Unlock()
			return icon, err
		}
	} else {
		ent = &iconEntry{}
		a.icons[key] = ent
	}
	flight := &iconAttempt{done: make(chan struct{})}
	ent.inFlight = flight
	a.mu.Unlock()

	icon, fetchErr := a.deps.Favicons.Fetch(context.WithoutCancel(ctx), provider.Endpoint())
	resultErr := error(nil)
	if fetchErr != nil {
		resultErr = apperror.NewNotFoundError("provider icon", fetchErr)
	} else if len(icon.Bytes) == 0 || icon.MIME == "" {
		resultErr = apperror.NewNotFoundError("provider icon", fmt.Errorf("empty icon"))
	}

	a.mu.Lock()
	if cur := a.icons[key]; cur != nil && cur.inFlight == flight {
		cur.icon, cur.err = icon, resultErr
		if resultErr == nil {
			cur.expiresAt = a.now().Add(iconSuccessCache)
		} else {
			cur.expiresAt = a.now().Add(iconFailureCache)
		}
		cur.inFlight = nil
	}
	flight.icon, flight.err = icon, resultErr
	close(flight.done)
	a.mu.Unlock()
	return icon, resultErr
}

// Refresh forces one read of the subject. Concurrent reads of the same
// subject coalesce: later callers wait for the in-flight attempt's result.
func (a *App) Refresh(ctx context.Context, kind Kind, id string) (Reading, error) {
	switch kind {
	case KindAgent:
		agent, err := a.deps.Agents.Load(ctx, id)
		if err != nil {
			return Reading{}, err
		}
		return a.refreshSubject(ctx, kind, id, agent.Name(), valueobject.BalanceThresholds{}, func(readCtx context.Context) (valueobject.PlanUsage, error) {
			return a.deps.Source.ReadAgent(readCtx, agent)
		})
	case KindProvider:
		provider, err := a.deps.Providers.Load(ctx, id)
		if err != nil {
			return Reading{}, err
		}
		name := provider.Name()
		if name == "" {
			name = provider.ID()
		}
		return a.refreshSubject(ctx, kind, id, name, provider.BalanceThresholds(), func(readCtx context.Context) (valueobject.PlanUsage, error) {
			bearer, err := a.deps.Credentials.CredentialFor(readCtx, provider, "")
			if err != nil {
				if apperror.As(err).Code() == appprovider.ErrCodeProviderNeedsSignIn {
					return valueobject.PlanUsage{}, dservice.ErrPlanUsageSignedOut
				}
				return valueobject.PlanUsage{}, err
			}
			if enum.ChatGPT.MatchesEndpoint(provider.Endpoint()) {
				return a.deps.Source.ReadChatGPT(readCtx, bearer.Token, bearer.AccountID)
			}
			if enum.IsBalanceHost(provider.Endpoint()) {
				return a.deps.Source.ReadBalance(readCtx, provider.Endpoint(), bearer.Token)
			}
			return a.deps.Source.ReadProvider(readCtx, provider, bearer.Token)
		})
	default:
		return Reading{}, apperror.New(400, `usage kind must be "agent" or "provider"`, nil)
	}
}

// RefreshAll reads every configured subject sequentially, agents first and
// providers second. Failures stay in the cache; unsupported subjects and
// subjects whose records fail to load are silent by design.
func (a *App) RefreshAll(ctx context.Context) {
	agents, err := a.deps.Agents.List(ctx)
	if err == nil {
		for _, listed := range agents {
			agent, err := a.deps.Agents.Load(ctx, listed.ID())
			if err != nil {
				continue
			}
			_, _ = a.Refresh(ctx, KindAgent, agent.ID())
		}
	}
	providers, err := a.deps.Providers.List(ctx)
	if err != nil {
		return
	}
	for _, listed := range providers {
		provider, err := a.deps.Providers.Load(ctx, listed.ID())
		if err != nil {
			continue
		}
		_, _ = a.Refresh(ctx, KindProvider, provider.ID())
	}
}

// WatchResets reads a subject again once one of its usage windows has
// reset, so a ring shows the new window without a turn. It returns when
// ctx ends.
func (a *App) WatchResets(ctx context.Context) {
	ticker := time.NewTicker(resetCheckEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			a.refreshReset(ctx)
		}
	}
}

// refreshReset finds the subjects whose cached reading holds a window
// whose reset time passed at least resetGrace ago, and reads each once.
// A subject inside a 429 quiet, mid-read, or inside its retry gap is left
// for a later tick.
func (a *App) refreshReset(ctx context.Context) {
	now := a.now()
	type subject struct {
		kind Kind
		id   string
	}
	var due []subject
	a.mu.Lock()
	for _, ent := range a.entries {
		reading := ent.reading
		if reading.ReadAt.IsZero() || ent.inFlight != nil || now.Before(ent.limitedUntil) {
			continue
		}
		// The gap before a reset-triggered read is the after-turn one —
		// an hour while the last attempt failed, so a dead provider is
		// not asked every tick.
		gap := afterTurnThrottle
		if reading.Error != "" {
			gap = limitedWaitMax
		}
		if !ent.lastStart.IsZero() && now.Sub(ent.lastStart) < gap {
			continue
		}
		if resetDue(reading, now) {
			due = append(due, subject{kind: reading.Kind, id: reading.ID})
		}
	}
	a.mu.Unlock()
	for _, s := range due {
		_, _ = a.Refresh(ctx, s.kind, s.id)
	}
}

// resetDue reports whether the reading predates a window's reset: the
// read happened before ResetsAt and ResetsAt is at least resetGrace past.
func resetDue(reading Reading, now time.Time) bool {
	if reading.ReadAt.IsZero() {
		return false
	}
	due := func(w *valueobject.UsageWindow) bool {
		return w != nil && !w.ResetsAt.IsZero() &&
			reading.ReadAt.Before(w.ResetsAt) && !now.Before(w.ResetsAt.Add(resetGrace))
	}
	if due(reading.Usage.Primary) || due(reading.Usage.Secondary) {
		return true
	}
	for i := range reading.Usage.Others {
		if due(&reading.Usage.Others[i]) {
			return true
		}
	}
	return false
}

// AfterTurn starts a fire-and-forget read unless this subject's last attempt
// started less than five minutes ago, or the subject is inside a 429 quiet.
func (a *App) AfterTurn(kind Kind, id string) {
	if id == "" || (kind != KindAgent && kind != KindProvider) {
		return
	}
	key := cacheKey(kind, id)
	a.mu.Lock()
	ent := a.entries[key]
	if ent != nil {
		now := a.now()
		if !ent.lastStart.IsZero() && now.Sub(ent.lastStart) < afterTurnThrottle {
			a.mu.Unlock()
			return
		}
		if now.Before(ent.limitedUntil) {
			a.mu.Unlock()
			return
		}
	}
	a.mu.Unlock()
	go func() {
		_, _ = a.Refresh(a.deps.Lifetime, kind, id)
	}()
}

// withBalanceTone attaches the owner's threshold tone to a reading's
// balance at return time. The cached reading keeps Tone unset — the copy
// rule keeps the cached *Balance untouched — so a threshold edit takes
// effect on the next return with no refresh and no invalidation.
func withBalanceTone(reading Reading, t valueobject.BalanceThresholds) Reading {
	b := reading.Usage.Balance
	if b == nil {
		return reading
	}
	balance := *b
	balance.Tone = balance.ToneFor(t)
	usage := reading.Usage
	usage.Balance = &balance
	reading.Usage = usage
	return reading
}

func (a *App) refreshSubject(ctx context.Context, kind Kind, id, name string, thresholds valueobject.BalanceThresholds, read func(context.Context) (valueobject.PlanUsage, error)) (Reading, error) {
	key := cacheKey(kind, id)
	a.mu.Lock()
	ent := a.entries[key]
	if ent == nil {
		ent = &entry{}
		a.entries[key] = ent
	}
	if ent.inFlight != nil {
		flight := ent.inFlight
		a.mu.Unlock()
		<-flight.done
		return withBalanceTone(flight.reading, thresholds), flight.err
	}
	// A subject inside a 429 quiet is not asked again until the wait the
	// provider named — or the backed-off floor — is over. The refusal
	// answers the cached reading and the quiet's own error; lastStart
	// stays, so AfterTurn's throttle is not spent on a read that never ran.
	if a.now().Before(ent.limitedUntil) {
		out := withBalanceTone(ent.reading, thresholds)
		err := ent.limitedErr
		a.mu.Unlock()
		return out, err
	}
	flight := &attempt{done: make(chan struct{})}
	ent.inFlight = flight
	ent.lastStart = a.now()
	a.mu.Unlock()

	readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), readTimeout)
	usage, err := read(readCtx)
	cancel()

	a.mu.Lock()
	cur, cached := a.entries[key]
	stored := cached && cur.inFlight == flight
	prev := Reading{}
	if stored {
		prev = cur.reading
	}
	reading := Reading{Kind: kind, ID: id, Name: name, Usage: prev.Usage, ReadAt: prev.ReadAt}
	if err != nil {
		// A subject with no meter is not a failed read: it is listed under its
		// brand with empty rings and no error to show.
		if !errors.Is(err, dservice.ErrPlanUsageUnsupported) {
			reading.Error = err.Error()
		}
		if usage.Provider != "" {
			reading.Usage.Provider = usage.Provider
		}
	} else {
		reading.Usage, reading.ReadAt = usage, a.now()
	}
	changed := !reflect.DeepEqual(prev, reading)
	limited := false
	var limitedWait time.Duration
	var limitedCount int
	if stored {
		cur.reading = reading
		cur.attempted = true
		cur.inFlight = nil
		var appErr apperror.IAppError
		if errors.As(err, &appErr) && appErr.StatusCode() == http.StatusTooManyRequests {
			cur.limits++
			var retryAfter time.Duration
			var delayed interface{ RetryAfter() time.Duration }
			if errors.As(err, &delayed) {
				retryAfter = delayed.RetryAfter()
			}
			// The floor doubles per consecutive 429, capped before the
			// multiply can overflow; the provider's own wait is cut at
			// retryAfterMax, and the quiet is whichever asks longer.
			floor := limitedWaitMin
			for i := 1; i < cur.limits && floor < limitedWaitMax; i++ {
				floor *= 2
			}
			wait := max(min(retryAfter, retryAfterMax), min(floor, limitedWaitMax))
			cur.limitedUntil = a.now().Add(wait)
			cur.limitedErr = err
			limited, limitedWait, limitedCount = true, wait, cur.limits
		} else {
			cur.limits = 0
			cur.limitedUntil = time.Time{}
			cur.limitedErr = nil
		}
	}
	// The cache keeps the tone-less reading; every hand-off — the waiter
	// copy, the notify frame, this return — carries the tone computed
	// against the caller's current thresholds.
	out := withBalanceTone(reading, thresholds)
	flight.reading, flight.err = out, err
	close(flight.done)
	a.mu.Unlock()
	if limited {
		slog.Warn("plan usage check limited", "kind", kind, "id", id, "wait", limitedWait, "limits", limitedCount)
	}
	if stored && changed && a.deps.Notify != nil {
		a.deps.Notify(out)
	}
	return out, err
}
