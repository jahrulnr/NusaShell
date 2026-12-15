package planusage

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	appprovider "github.com/jahrulnr/nusashell/application/provider"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// testCredentials resolves bearer material the way the production seam
// does for these fixtures — the stored api key or oauth access token,
// never a refresh.
type testCredentials struct{}

func (testCredentials) CredentialFor(_ context.Context, p *aggregate.Provider, _ string) (appprovider.Bearer, error) {
	c := p.Credential()
	if c.Kind() == enum.CredentialAPIKey {
		return appprovider.Bearer{Token: c.APIKey()}, nil
	}
	if t, ok := c.OAuth(); ok {
		return appprovider.Bearer{Token: t.AccessToken, AccountID: t.Account.ID}, nil
	}
	return appprovider.Bearer{}, nil
}

type fakeAgents struct {
	mu    sync.Mutex
	rows  map[string]aggregate.Agent
	order []string
}

func newFakeAgents(ids ...string) *fakeAgents {
	f := &fakeAgents{rows: map[string]aggregate.Agent{}, order: append([]string(nil), ids...)}
	for _, id := range ids {
		a, _ := aggregate.NewAgent(id, "Name "+id, "claude-agent-acp", nil, enum.ApprovalPolicyAsk)
		f.rows[id] = a
	}
	return f
}

func (f *fakeAgents) Save(context.Context, *aggregate.Agent) error { return nil }
func (f *fakeAgents) Inspect(_ context.Context, id string) (*aggregate.Agent, error) {
	return f.Load(context.Background(), id)
}
func (f *fakeAgents) Load(_ context.Context, id string) (*aggregate.Agent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a, ok := f.rows[id]
	if !ok {
		return nil, apperror.NewNotFoundError("agent "+id, errors.New("missing"))
	}
	return &a, nil
}
func (f *fakeAgents) List(context.Context) ([]aggregate.Agent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]aggregate.Agent, 0, len(f.order))
	for _, id := range f.order {
		if a, ok := f.rows[id]; ok {
			out = append(out, a)
		}
	}
	return out, nil
}
func (f *fakeAgents) Delete(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.rows, id)
	return nil
}

type fakeProviders struct {
	mu     sync.Mutex
	rows   map[string]aggregate.Provider
	order  []string
	broken map[string]bool
}

func newFakeProviders(ids ...string) *fakeProviders {
	f := &fakeProviders{rows: map[string]aggregate.Provider{}, order: append([]string(nil), ids...), broken: map[string]bool{}}
	for _, id := range ids {
		p, _ := aggregate.NewProvider(id, "Name "+id, "https://example.com/v1", enum.StyleCompletion)
		f.rows[id] = p
	}
	return f
}

func (f *fakeProviders) Save(context.Context, *aggregate.Provider) error { return nil }
func (f *fakeProviders) SaveCredential(context.Context, string, valueobject.Credential) error {
	return nil
}
func (f *fakeProviders) Inspect(_ context.Context, id string) (drepo.ProviderSnapshot, error) {
	p, err := f.Load(context.Background(), id)
	if err != nil {
		return drepo.ProviderSnapshot{}, err
	}
	return drepo.ProviderSnapshot{ID: id, Provider: p, KeyResolved: true}, nil
}
func (f *fakeProviders) Load(_ context.Context, id string) (*aggregate.Provider, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p, ok := f.rows[id]
	if !ok {
		return nil, apperror.NewNotFoundError("provider "+id, errors.New("missing"))
	}
	if f.broken[id] {
		return nil, errors.New("provider decode failed")
	}
	return &p, nil
}
func (f *fakeProviders) InspectList(context.Context) ([]drepo.ProviderSnapshot, error) {
	return nil, nil
}
func (f *fakeProviders) List(context.Context) ([]aggregate.Provider, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]aggregate.Provider, 0, len(f.order))
	for _, id := range f.order {
		if p, ok := f.rows[id]; ok {
			out = append(out, p)
		}
	}
	return out, nil
}
func (f *fakeProviders) Delete(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.rows, id)
	return nil
}

type fakeSource struct {
	mu      sync.Mutex
	calls   int
	agents  int
	provs   int
	usage   valueobject.PlanUsage
	err     error
	started chan struct{}
	gate    chan struct{}
}

func (f *fakeSource) ReadAgent(context.Context, *aggregate.Agent) (valueobject.PlanUsage, error) {
	f.mu.Lock()
	f.agents++
	f.mu.Unlock()
	return f.read()
}

func (f *fakeSource) ReadProvider(_ context.Context, _ *aggregate.Provider, _ string) (valueobject.PlanUsage, error) {
	f.mu.Lock()
	f.provs++
	f.mu.Unlock()
	return f.read()
}

func (f *fakeSource) read() (valueobject.PlanUsage, error) {
	f.mu.Lock()
	f.calls++
	started, gate := f.started, f.gate
	f.mu.Unlock()
	if started != nil {
		select {
		case started <- struct{}{}:
		default:
		}
	}
	if gate != nil {
		<-gate
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.usage, f.err
}
func (f *fakeSource) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}
func (f *fakeSource) set(usage valueobject.PlanUsage, err error) {
	f.mu.Lock()
	f.usage, f.err = usage, err
	f.mu.Unlock()
}

func (f *fakeSource) kindCounts() (int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.agents, f.provs
}

func waitCount(t *testing.T, src *fakeSource, want int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if src.count() == want {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("source calls = %d, want %d", src.count(), want)
}

func goodUsage() valueobject.PlanUsage {
	return valueobject.PlanUsage{Provider: "claude", Plan: "pro", Primary: &valueobject.UsageWindow{UsedPercent: 16, Window: 5 * time.Hour}}
}

func TestConcurrentRefreshCoalesces(t *testing.T) {
	agents := newFakeAgents("claude")
	src := &fakeSource{usage: goodUsage(), started: make(chan struct{}, 1), gate: make(chan struct{})}
	app := New(Deps{Credentials: testCredentials{}, Agents: agents, Providers: newFakeProviders(), Source: src})
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := app.Refresh(context.Background(), KindAgent, "claude")
			results <- err
		}()
	}
	<-src.started
	// Give the second caller time to reach the in-flight wait before the first
	// read completes; releasing immediately can finish the first refresh first.
	time.Sleep(20 * time.Millisecond)
	close(src.gate)
	wg.Wait()
	close(results)
	for err := range results {
		if err != nil {
			t.Fatal(err)
		}
	}
	if src.count() != 1 {
		t.Fatalf("source calls = %d, want one coalesced read", src.count())
	}
}

func TestAfterTurnThrottlesByAttemptStart(t *testing.T) {
	agents := newFakeAgents("claude")
	src := &fakeSource{usage: goodUsage()}
	now := time.Date(2026, 12, 7, 1, 0, 0, 0, time.UTC)
	app := New(Deps{Credentials: testCredentials{}, Agents: agents, Source: src, Now: func() time.Time { return now }})
	app.AfterTurn(KindAgent, "claude")
	waitCount(t, src, 1)
	app.AfterTurn(KindAgent, "claude")
	time.Sleep(10 * time.Millisecond)
	if src.count() != 1 {
		t.Fatalf("throttled read ran: calls %d", src.count())
	}
	now = now.Add(61 * time.Second)
	app.AfterTurn(KindAgent, "claude")
	waitCount(t, src, 2)
}

func TestFailureKeepsPreviousUsageAndSetsError(t *testing.T) {
	agents := newFakeAgents("claude")
	initial := goodUsage()
	initial.Provider = ""
	src := &fakeSource{usage: initial}
	app := New(Deps{Credentials: testCredentials{}, Agents: agents, Providers: newFakeProviders(), Source: src})
	first, err := app.Refresh(context.Background(), KindAgent, "claude")
	if err != nil {
		t.Fatal(err)
	}
	src.set(valueobject.PlanUsage{Provider: "claude"}, errors.New("network down"))
	second, err := app.Refresh(context.Background(), KindAgent, "claude")
	if err == nil || err.Error() != "network down" {
		t.Fatalf("refresh error = %v", err)
	}
	if second.Error != "network down" || !second.ReadAt.Equal(first.ReadAt) || second.Usage.Provider != "claude" || second.Usage.Primary == nil {
		t.Fatalf("failed reading lost previous state: %+v", second)
	}
}

func TestUnsupportedAgentIsListedUnderItsBrand(t *testing.T) {
	agents := newFakeAgents("other")
	src := &fakeSource{usage: valueobject.PlanUsage{Provider: "claude"}, err: dservice.ErrPlanUsageUnsupported}
	app := New(Deps{Credentials: testCredentials{}, Agents: agents, Providers: newFakeProviders(), Source: src})
	reading, err := app.Refresh(context.Background(), KindAgent, "other")
	if !errors.Is(err, dservice.ErrPlanUsageUnsupported) {
		t.Fatalf("refresh err = %v", err)
	}
	if reading.Usage.Provider != "claude" {
		t.Fatalf("unsupported reading lost provider identity: %+v", reading)
	}
	readings, err := app.Readings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// No meter is not a failure: the subject is listed with its brand, no
	// windows, and no error to show.
	if len(readings) != 1 || readings[0].Usage.Provider != "claude" || readings[0].Error != "" || !readings[0].ReadAt.IsZero() {
		t.Fatalf("unsupported agent not listed as an empty branded reading: %+v", readings)
	}
}

func TestDeletedAgentIsDroppedFromReadings(t *testing.T) {
	agents := newFakeAgents("claude")
	src := &fakeSource{usage: goodUsage()}
	app := New(Deps{Credentials: testCredentials{}, Agents: agents, Providers: newFakeProviders(), Source: src})
	if _, err := app.Refresh(context.Background(), KindAgent, "claude"); err != nil {
		t.Fatal(err)
	}
	if err := agents.Delete(context.Background(), "claude"); err != nil {
		t.Fatal(err)
	}
	readings, err := app.Readings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(readings) != 0 {
		t.Fatalf("deleted agent listed: %+v", readings)
	}
}

func TestNotifyFiresOnlyWhenReadingChanges(t *testing.T) {
	agents := newFakeAgents("claude")
	src := &fakeSource{usage: goodUsage()}
	var mu sync.Mutex
	var got []Reading
	app := New(Deps{Credentials: testCredentials{}, Agents: agents, Source: src, Notify: func(r Reading) {
		mu.Lock()
		got = append(got, r)
		mu.Unlock()
	}})
	if _, err := app.Refresh(context.Background(), KindAgent, "claude"); err != nil {
		t.Fatal(err)
	}
	src.set(valueobject.PlanUsage{}, errors.New("network down"))
	_, _ = app.Refresh(context.Background(), KindAgent, "claude")
	_, _ = app.Refresh(context.Background(), KindAgent, "claude")
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 2 {
		t.Fatalf("notifications = %d, want success + first failure only", len(got))
	}
	if got[0].Error != "" || got[1].Error != "network down" {
		t.Fatalf("notifications = %+v", got)
	}
}

func TestReadingsOrderAgentsThenProviders(t *testing.T) {
	agents := newFakeAgents("claude")
	providers := newFakeProviders("opencodego")
	src := &fakeSource{usage: goodUsage()}
	app := New(Deps{Credentials: testCredentials{}, Agents: agents, Providers: providers, Source: src})
	if _, err := app.Refresh(context.Background(), KindProvider, "opencodego"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Refresh(context.Background(), KindAgent, "claude"); err != nil {
		t.Fatal(err)
	}
	readings, err := app.Readings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(readings) != 2 || readings[0].Kind != KindAgent || readings[0].ID != "claude" || readings[1].Kind != KindProvider || readings[1].ID != "opencodego" {
		t.Fatalf("readings = %+v", readings)
	}
	if gotAgents, gotProviders := src.kindCounts(); gotAgents != 1 || gotProviders != 1 {
		t.Fatalf("source kind calls = %d agents, %d providers", gotAgents, gotProviders)
	}
}

func TestAgentAndProviderWithSameIDStaySeparate(t *testing.T) {
	agents := newFakeAgents("opencode")
	providers := newFakeProviders("opencode")
	src := &fakeSource{usage: goodUsage()}
	app := New(Deps{Credentials: testCredentials{}, Agents: agents, Providers: providers, Source: src})
	agentReading, err := app.Refresh(context.Background(), KindAgent, "opencode")
	if err != nil {
		t.Fatal(err)
	}
	src.set(valueobject.PlanUsage{Provider: "opencode"}, errors.New("provider down"))
	providerReading, err := app.Refresh(context.Background(), KindProvider, "opencode")
	if err == nil {
		t.Fatal("provider refresh unexpectedly succeeded")
	}
	if agentReading.Kind != KindAgent || providerReading.Kind != KindProvider {
		t.Fatalf("kinds = %q, %q", agentReading.Kind, providerReading.Kind)
	}
	readings, err := app.Readings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(readings) != 2 || readings[0].Error != "" || readings[1].Error != "provider down" {
		t.Fatalf("same-id readings collided: %+v", readings)
	}
}

func TestProviderNameFallsBackToIDAndUnknownKindIsBadInput(t *testing.T) {
	providers := newFakeProviders("opencodego")
	p, err := aggregate.NewProvider("opencodego", "", "https://example.com/v1", enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	providers.mu.Lock()
	providers.rows["opencodego"] = p
	providers.mu.Unlock()
	src := &fakeSource{usage: goodUsage()}
	app := New(Deps{Credentials: testCredentials{}, Agents: newFakeAgents(), Providers: providers, Source: src})
	reading, err := app.Refresh(context.Background(), KindProvider, "opencodego")
	if err != nil {
		t.Fatal(err)
	}
	if reading.Name != "opencodego" {
		t.Fatalf("provider fallback name = %q", reading.Name)
	}
	_, err = app.Refresh(context.Background(), Kind("other"), "opencodego")
	if err == nil || apperror.As(err).StatusCode() != 400 {
		t.Fatalf("unknown kind error = %v, want 400", err)
	}
}

func TestDeletedProviderIsDroppedFromReadings(t *testing.T) {
	providers := newFakeProviders("opencodego")
	src := &fakeSource{usage: goodUsage()}
	app := New(Deps{Credentials: testCredentials{}, Agents: newFakeAgents(), Providers: providers, Source: src})
	if _, err := app.Refresh(context.Background(), KindProvider, "opencodego"); err != nil {
		t.Fatal(err)
	}
	if err := providers.Delete(context.Background(), "opencodego"); err != nil {
		t.Fatal(err)
	}
	readings, err := app.Readings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(readings) != 0 {
		t.Fatalf("deleted provider listed: %+v", readings)
	}
}

func TestUnsupportedProviderIsListed(t *testing.T) {
	providers := newFakeProviders("otherapi")
	src := &fakeSource{err: dservice.ErrPlanUsageUnsupported}
	app := New(Deps{Credentials: testCredentials{}, Agents: newFakeAgents(), Providers: providers, Source: src})
	if _, err := app.Refresh(context.Background(), KindProvider, "otherapi"); !errors.Is(err, dservice.ErrPlanUsageUnsupported) {
		t.Fatalf("refresh err = %v", err)
	}
	readings, err := app.Readings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(readings) != 1 || readings[0].ID != "otherapi" || readings[0].Error != "" {
		t.Fatalf("unsupported provider not listed as an empty reading: %+v", readings)
	}
}

func TestRefreshAllSkipsProvidersWhoseLoadFails(t *testing.T) {
	providers := newFakeProviders("broken", "opencodego")
	providers.broken["broken"] = true
	src := &fakeSource{usage: goodUsage()}
	app := New(Deps{Credentials: testCredentials{}, Agents: newFakeAgents(), Providers: providers, Source: src})
	app.RefreshAll(context.Background())
	if gotAgents, gotProviders := src.kindCounts(); gotAgents != 0 || gotProviders != 1 {
		t.Fatalf("source kind calls = %d agents, %d providers; want one valid provider", gotAgents, gotProviders)
	}
}

type fakeFavicons struct {
	mu      sync.Mutex
	calls   int
	icon    valueobject.Icon
	err     error
	started chan struct{}
	gate    chan struct{}
}

func (f *fakeFavicons) Fetch(context.Context, string) (valueobject.Icon, error) {
	f.mu.Lock()
	f.calls++
	started, gate := f.started, f.gate
	f.mu.Unlock()
	if started != nil {
		select {
		case started <- struct{}{}:
		default:
		}
	}
	if gate != nil {
		<-gate
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.icon, f.err
}

func (f *fakeFavicons) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func TestProviderIconSuccessCachesForADay(t *testing.T) {
	providers := newFakeProviders("openai")
	favicons := &fakeFavicons{icon: valueobject.Icon{Bytes: []byte{1, 2}, MIME: "image/png"}}
	now := time.Date(2026, 12, 7, 1, 0, 0, 0, time.UTC)
	app := New(Deps{Credentials: testCredentials{}, Providers: providers, Favicons: favicons, Now: func() time.Time { return now }})
	first, err := app.ProviderIcon(context.Background(), "openai")
	if err != nil {
		t.Fatal(err)
	}
	if first.MIME != "image/png" || favicons.count() != 1 {
		t.Fatalf("icon=%+v calls=%d", first, favicons.count())
	}
	now = now.Add(23 * time.Hour)
	if _, err := app.ProviderIcon(context.Background(), "openai"); err != nil {
		t.Fatal(err)
	}
	if favicons.count() != 1 {
		t.Fatalf("success cache refetched within 24h: %d calls", favicons.count())
	}
	now = now.Add(2 * time.Hour)
	if _, err := app.ProviderIcon(context.Background(), "openai"); err != nil {
		t.Fatal(err)
	}
	if favicons.count() != 2 {
		t.Fatalf("expired success cache did not refetch: %d calls", favicons.count())
	}
}

func TestProviderIconFailureNegativeCachesForAnHour(t *testing.T) {
	providers := newFakeProviders("unknownapi")
	favicons := &fakeFavicons{err: errors.New("no icon")}
	now := time.Date(2026, 12, 7, 1, 0, 0, 0, time.UTC)
	app := New(Deps{Credentials: testCredentials{}, Providers: providers, Favicons: favicons, Now: func() time.Time { return now }})
	for range 2 {
		_, err := app.ProviderIcon(context.Background(), "unknownapi")
		if apperror.As(err).StatusCode() != 404 {
			t.Fatalf("err = %v, want 404", err)
		}
	}
	if favicons.count() != 1 {
		t.Fatalf("negative cache refetched immediately: %d calls", favicons.count())
	}
	now = now.Add(59 * time.Minute)
	_, _ = app.ProviderIcon(context.Background(), "unknownapi")
	if favicons.count() != 1 {
		t.Fatalf("negative cache refetched inside one hour: %d calls", favicons.count())
	}
	now = now.Add(2 * time.Minute)
	_, _ = app.ProviderIcon(context.Background(), "unknownapi")
	if favicons.count() != 2 {
		t.Fatalf("expired negative cache did not refetch: %d calls", favicons.count())
	}
}

func TestProviderIconCoalescesConcurrentFetches(t *testing.T) {
	providers := newFakeProviders("one", "two")
	favicons := &fakeFavicons{
		icon:    valueobject.Icon{Bytes: []byte{1}, MIME: "image/png"},
		started: make(chan struct{}, 1), gate: make(chan struct{}),
	}
	app := New(Deps{Credentials: testCredentials{}, Providers: providers, Favicons: favicons})
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, id := range []string{"one", "two"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := app.ProviderIcon(context.Background(), id)
			errs <- err
		}()
	}
	<-favicons.started
	time.Sleep(20 * time.Millisecond)
	close(favicons.gate)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if favicons.count() != 1 {
		t.Fatalf("same-host concurrent fetches = %d, want one", favicons.count())
	}
}

func TestProviderIconMissingProviderIs404(t *testing.T) {
	favicons := &fakeFavicons{icon: valueobject.Icon{Bytes: []byte{1}, MIME: "image/png"}}
	app := New(Deps{Credentials: testCredentials{}, Providers: newFakeProviders(), Favicons: favicons})
	_, err := app.ProviderIcon(context.Background(), "missing")
	if apperror.As(err).StatusCode() != 404 {
		t.Fatalf("err = %v, want 404", err)
	}
	if favicons.count() != 0 {
		t.Fatalf("missing provider fetched an icon")
	}
}
