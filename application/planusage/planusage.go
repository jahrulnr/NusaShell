// Package planusage keeps cached subscription-usage readings of configured
// agents and API providers. Reads are coordinated here: when they run, how
// their failures are retained, and which changes are broadcast.
package planusage

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"time"

	appprovider "github.com/jahrulnr/nusashell/application/provider"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

const (
	readTimeout       = 30 * time.Second
	afterTurnThrottle = time.Minute
	iconSuccessCache  = 24 * time.Hour
	iconFailureCache  = time.Hour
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
		return a.refreshSubject(ctx, kind, id, agent.Name(), func(readCtx context.Context) (valueobject.PlanUsage, error) {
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
		return a.refreshSubject(ctx, kind, id, name, func(readCtx context.Context) (valueobject.PlanUsage, error) {
			key, err := a.credential(readCtx, provider)
			if err != nil {
				return valueobject.PlanUsage{}, err
			}
			return a.deps.Source.ReadProvider(readCtx, provider, key)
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

// AfterTurn starts a fire-and-forget read unless this subject's last attempt
// started less than a minute ago.
func (a *App) AfterTurn(kind Kind, id string) {
	if id == "" || (kind != KindAgent && kind != KindProvider) {
		return
	}
	key := cacheKey(kind, id)
	a.mu.Lock()
	ent := a.entries[key]
	if ent != nil && !ent.lastStart.IsZero() && a.now().Sub(ent.lastStart) < afterTurnThrottle {
		a.mu.Unlock()
		return
	}
	a.mu.Unlock()
	go func() {
		_, _ = a.Refresh(a.deps.Lifetime, kind, id)
	}()
}

// credential resolves the bearer material a provider usage read sends —
// the api key, or a refreshed account sign-in through the credential seam.
func (a *App) credential(ctx context.Context, prov *aggregate.Provider) (string, error) {
	bearer, err := a.deps.Credentials.CredentialFor(ctx, prov, "")
	if err != nil {
		return "", err
	}
	return bearer.Token, nil
}

func (a *App) refreshSubject(ctx context.Context, kind Kind, id, name string, read func(context.Context) (valueobject.PlanUsage, error)) (Reading, error) {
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
		return flight.reading, flight.err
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
	if stored {
		cur.reading = reading
		cur.attempted = true
		cur.inFlight = nil
	}
	flight.reading, flight.err = reading, err
	close(flight.done)
	a.mu.Unlock()
	if stored && changed && a.deps.Notify != nil {
		a.deps.Notify(reading)
	}
	return reading, err
}
