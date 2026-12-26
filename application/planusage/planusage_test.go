package planusage

import (
	"context"
	"errors"
	"net/http"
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

// failCredentials stands in for a credential resolution that failed — a
// revoked refresh answers the needs-sign-in refusal CredentialFor reports.
type failCredentials struct{ err error }

func (f failCredentials) CredentialFor(context.Context, *aggregate.Provider, string) (appprovider.Bearer, error) {
	return appprovider.Bearer{}, f.err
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
	mu        sync.Mutex
	calls     int
	agents    int
	provs     int
	chatgpt   int
	chatToken string
	chatAcct  string
	balances  int
	balEpoch  string
	balKey    string
	usage     valueobject.PlanUsage
	err       error
	started   chan struct{}
	gate      chan struct{}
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

func (f *fakeSource) ReadChatGPT(_ context.Context, token string, accountID string) (valueobject.PlanUsage, error) {
	f.mu.Lock()
	f.chatgpt++
	f.chatToken, f.chatAcct = token, accountID
	f.mu.Unlock()
	return f.read()
}

func (f *fakeSource) ReadBalance(_ context.Context, endpoint, key string) (valueobject.PlanUsage, error) {
	f.mu.Lock()
	f.balances++
	f.balEpoch, f.balKey = endpoint, key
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

func (f *fakeSource) chatGPTCall() (calls int, token, accountID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.chatgpt, f.chatToken, f.chatAcct
}

func (f *fakeSource) balanceCall() (calls int, endpoint, key string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.balances, f.balEpoch, f.balKey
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
		wg.Go(func() {
			_, err := app.Refresh(context.Background(), KindAgent, "claude")
			results <- err
		})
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
	now = now.Add(4*time.Minute + 59*time.Second)
	app.AfterTurn(KindAgent, "claude")
	time.Sleep(10 * time.Millisecond)
	if src.count() != 1 {
		t.Fatalf("read inside five minutes ran: calls %d", src.count())
	}
	now = now.Add(time.Second)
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

func TestUnsupportedRefreshDropsPreviousWindows(t *testing.T) {
	agents := newFakeAgents("cursor")
	src := &fakeSource{usage: goodUsage()}
	app := New(Deps{Credentials: testCredentials{}, Agents: agents, Providers: newFakeProviders(), Source: src})
	first, err := app.Refresh(context.Background(), KindAgent, "cursor")
	if err != nil {
		t.Fatal(err)
	}
	if first.Usage.Primary == nil || first.ReadAt.IsZero() {
		t.Fatalf("first = %+v, want cached windows", first)
	}
	src.set(valueobject.PlanUsage{Provider: "claude"}, dservice.ErrPlanUsageUnsupported)
	second, err := app.Refresh(context.Background(), KindAgent, "cursor")
	if !errors.Is(err, dservice.ErrPlanUsageUnsupported) {
		t.Fatalf("refresh err = %v", err)
	}
	if second.Error != "" || !second.ReadAt.IsZero() || second.Usage.Primary != nil || second.Usage.Provider != "claude" {
		t.Fatalf("unsupported refresh kept prior windows: %+v", second)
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

func chatGPTProvider(t *testing.T, providers *fakeProviders) {
	t.Helper()
	p, err := aggregate.NewProvider("chatgpt", "ChatGPT", "https://chatgpt.com/backend-api/codex", enum.StyleResponses)
	if err != nil {
		t.Fatal(err)
	}
	p.SetCredential(valueobject.NewOAuthCredential(valueobject.OAuthToken{
		AccessToken: "at-1",
		Account:     valueobject.OAuthAccount{ID: "acct-1"},
	}))
	providers.mu.Lock()
	providers.rows["chatgpt"] = p
	providers.mu.Unlock()
}

func apiKeyProvider(t *testing.T, providers *fakeProviders, id, endpoint string) {
	t.Helper()
	p, err := aggregate.NewProvider(id, "Name "+id, endpoint, enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	p.SetCredential(valueobject.NewAPIKeyCredential("sk-" + id))
	providers.mu.Lock()
	providers.rows[id] = p
	providers.mu.Unlock()
}

func TestBalanceHostProviderReadsBalance(t *testing.T) {
	providers := newFakeProviders("openrouter")
	apiKeyProvider(t, providers, "openrouter", "https://openrouter.ai/api/v1")
	src := &fakeSource{usage: valueobject.PlanUsage{Provider: "openrouter"}}
	app := New(Deps{Credentials: testCredentials{}, Agents: newFakeAgents(), Providers: providers, Source: src})
	if _, err := app.Refresh(context.Background(), KindProvider, "openrouter"); err != nil {
		t.Fatal(err)
	}
	calls, endpoint, key := src.balanceCall()
	if calls != 1 || endpoint != "https://openrouter.ai/api/v1" || key != "sk-openrouter" {
		t.Fatalf("ReadBalance calls=%d endpoint=%q key=%q", calls, endpoint, key)
	}
	if _, provs := src.kindCounts(); provs != 0 {
		t.Fatalf("ReadProvider ran %d times beside ReadBalance", provs)
	}
	if calls, _, _ := src.chatGPTCall(); calls != 0 {
		t.Fatalf("ReadChatGPT ran %d times", calls)
	}
}

func TestMoonshotCNProviderReadsBalance(t *testing.T) {
	providers := newFakeProviders("kimi-cn")
	apiKeyProvider(t, providers, "kimi-cn", "https://api.moonshot.cn/v1")
	src := &fakeSource{usage: valueobject.PlanUsage{Provider: "kimi"}}
	app := New(Deps{Credentials: testCredentials{}, Agents: newFakeAgents(), Providers: providers, Source: src})
	if _, err := app.Refresh(context.Background(), KindProvider, "kimi-cn"); err != nil {
		t.Fatal(err)
	}
	if calls, _, _ := src.balanceCall(); calls != 1 {
		t.Fatalf("ReadBalance calls=%d, want 1", calls)
	}
	if _, provs := src.kindCounts(); provs != 0 {
		t.Fatalf("ReadProvider ran %d times beside ReadBalance", provs)
	}
}

func TestOpenCodeProviderStillReadsProvider(t *testing.T) {
	providers := newFakeProviders("opencodego")
	apiKeyProvider(t, providers, "opencodego", "https://opencode.ai/zen/go/v1")
	src := &fakeSource{usage: goodUsage()}
	app := New(Deps{Credentials: testCredentials{}, Agents: newFakeAgents(), Providers: providers, Source: src})
	if _, err := app.Refresh(context.Background(), KindProvider, "opencodego"); err != nil {
		t.Fatal(err)
	}
	if _, provs := src.kindCounts(); provs != 1 {
		t.Fatalf("ReadProvider calls = %d, want 1", provs)
	}
	if calls, _, _ := src.balanceCall(); calls != 0 {
		t.Fatalf("ReadBalance ran %d times", calls)
	}
}

func TestChatGPTProviderReadsWithTheSignInBearer(t *testing.T) {
	providers := newFakeProviders("chatgpt")
	chatGPTProvider(t, providers)
	src := &fakeSource{usage: valueobject.PlanUsage{Provider: "codex", Plan: "plus"}}
	app := New(Deps{Credentials: testCredentials{}, Agents: newFakeAgents(), Providers: providers, Source: src})
	reading, err := app.Refresh(context.Background(), KindProvider, "chatgpt")
	if err != nil {
		t.Fatal(err)
	}
	if reading.Usage.Provider != "codex" || reading.Usage.Plan != "plus" {
		t.Fatalf("usage = %+v", reading.Usage)
	}
	calls, token, accountID := src.chatGPTCall()
	if calls != 1 || token != "at-1" || accountID != "acct-1" {
		t.Fatalf("ReadChatGPT calls=%d token=%q account=%q", calls, token, accountID)
	}
	if _, provs := src.kindCounts(); provs != 0 {
		t.Fatalf("ReadProvider ran %d times beside ReadChatGPT", provs)
	}
}

func TestChatGPTProviderNeedsSignInIsSignedOut(t *testing.T) {
	providers := newFakeProviders("chatgpt")
	chatGPTProvider(t, providers)
	src := &fakeSource{usage: goodUsage()}
	app := New(Deps{
		Credentials: failCredentials{err: apperror.NewCoded(401, appprovider.ErrCodeProviderNeedsSignIn, "sign in again to use this provider", nil)},
		Agents:      newFakeAgents(), Providers: providers, Source: src,
	})
	_, err := app.Refresh(context.Background(), KindProvider, "chatgpt")
	if !errors.Is(err, dservice.ErrPlanUsageSignedOut) {
		t.Fatalf("err = %v, want ErrPlanUsageSignedOut", err)
	}
	if calls, _, _ := src.chatGPTCall(); calls != 0 {
		t.Fatalf("ReadChatGPT ran %d times without a bearer", calls)
	}
}

func TestProviderCredentialFailurePassesThroughUnmapped(t *testing.T) {
	providers := newFakeProviders("chatgpt")
	chatGPTProvider(t, providers)
	src := &fakeSource{usage: goodUsage()}
	app := New(Deps{
		Credentials: failCredentials{err: errors.New("vault unavailable")},
		Agents:      newFakeAgents(), Providers: providers, Source: src,
	})
	_, err := app.Refresh(context.Background(), KindProvider, "chatgpt")
	if err == nil || errors.Is(err, dservice.ErrPlanUsageSignedOut) || err.Error() != "vault unavailable" {
		t.Fatalf("err = %v, want the credential error itself", err)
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
		icon, err := app.ProviderIcon(context.Background(), "unknownapi")
		if err != nil || len(icon.Bytes) != 0 {
			t.Fatalf("icon = %+v err = %v, want the zero icon and no error", icon, err)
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
		wg.Go(func() {
			_, err := app.ProviderIcon(context.Background(), id)
			errs <- err
		})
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

// setProviderThresholds writes a warn/bad pair onto the fake provider row —
// the same mutation an upsert performs, minus the storage.
func setProviderThresholds(t *testing.T, providers *fakeProviders, id, warn, bad string) {
	t.Helper()
	bt, err := valueobject.NewBalanceThresholds(warn, bad)
	if err != nil {
		t.Fatal(err)
	}
	providers.mu.Lock()
	providers.rows[id] = providers.rows[id].WithBalanceThresholds(bt)
	providers.mu.Unlock()
}

// The tone is computed at return time against the provider's current
// thresholds: a threshold edit shows on the next Readings or Refresh with
// no source read in between, and the cached reading stays tone-less.
func TestReadingCarriesToneFromCurrentThresholds(t *testing.T) {
	providers := newFakeProviders("openrouter")
	apiKeyProvider(t, providers, "openrouter", "https://openrouter.ai/api/v1")
	balance, err := valueobject.NewBalance("0.50", "USD", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	src := &fakeSource{usage: valueobject.PlanUsage{Provider: "openrouter", Balance: balance}}
	app := New(Deps{Credentials: testCredentials{}, Agents: newFakeAgents(), Providers: providers, Source: src})

	reading, err := app.Refresh(context.Background(), KindProvider, "openrouter")
	if err != nil {
		t.Fatal(err)
	}
	if reading.Usage.Balance == nil || reading.Usage.Balance.Tone != valueobject.BalanceToneNeutral {
		t.Fatalf("unset thresholds tone = %+v", reading.Usage.Balance)
	}

	// The owner sets warn/bad — no refresh runs; the next Readings call
	// already carries the new verdict.
	setProviderThresholds(t, providers, "openrouter", "5", "1")
	readings, err := app.Readings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if src.count() != 1 {
		t.Fatalf("threshold change triggered a refresh: calls = %d", src.count())
	}
	if len(readings) != 1 || readings[0].Usage.Balance == nil ||
		readings[0].Usage.Balance.Tone != valueobject.BalanceToneBad {
		t.Fatalf("tone did not follow current thresholds: %+v", readings)
	}

	// A refresh return carries the same verdict — and because the cache
	// stays tone-less, raising the thresholds flips the listing back with
	// no refresh either.
	reading, err = app.Refresh(context.Background(), KindProvider, "openrouter")
	if err != nil {
		t.Fatal(err)
	}
	if reading.Usage.Balance.Tone != valueobject.BalanceToneBad {
		t.Fatalf("refresh tone = %q, want bad", reading.Usage.Balance.Tone)
	}
	setProviderThresholds(t, providers, "openrouter", "0.40", "0.10")
	readings, err = app.Readings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if readings[0].Usage.Balance.Tone != valueobject.BalanceToneNeutral {
		t.Fatalf("raised thresholds tone = %q, want neutral", readings[0].Usage.Balance.Tone)
	}
}

// A window reading has no balance, so there is no tone to attach — the
// thresholds on the provider change nothing about it.
func TestReadingWithoutBalanceHasNoTone(t *testing.T) {
	providers := newFakeProviders("opencodego")
	apiKeyProvider(t, providers, "opencodego", "https://opencode.ai/zen/go/v1")
	setProviderThresholds(t, providers, "opencodego", "5", "1")
	src := &fakeSource{usage: goodUsage()}
	app := New(Deps{Credentials: testCredentials{}, Agents: newFakeAgents(), Providers: providers, Source: src})
	reading, err := app.Refresh(context.Background(), KindProvider, "opencodego")
	if err != nil {
		t.Fatal(err)
	}
	if reading.Usage.Balance != nil || reading.Usage.Primary == nil {
		t.Fatalf("window reading changed: %+v", reading.Usage)
	}
	readings, err := app.Readings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(readings) != 1 || readings[0].Usage.Balance != nil {
		t.Fatalf("listed reading gained a balance: %+v", readings)
	}
}

// limitedErr is the shape the service adapter answers a 429 in: an upstream
// AppError carrying the wait the provider named, zero when it named none.
func limitedErr(retryAfter time.Duration) error {
	return &apperror.AppError{
		Status:     http.StatusTooManyRequests,
		Upstream:   true,
		RetryDelay: retryAfter,
		Message:    "claude is limiting usage checks; NusaShell will try again later",
		Cause:      errors.New("plan usage: Claude answered 429 Too Many Requests"),
	}
}

func is429(err error) bool {
	return err != nil && apperror.As(err).StatusCode() == http.StatusTooManyRequests
}

func TestLimitedSubjectWithoutRetryAfterWaitsFiveMinutes(t *testing.T) {
	agents := newFakeAgents("claude")
	src := &fakeSource{usage: goodUsage()}
	now := time.Date(2026, 12, 23, 1, 0, 0, 0, time.UTC)
	app := New(Deps{Credentials: testCredentials{}, Agents: agents, Source: src, Now: func() time.Time { return now }})

	first, err := app.Refresh(context.Background(), KindAgent, "claude")
	if err != nil {
		t.Fatal(err)
	}
	src.set(valueobject.PlanUsage{}, limitedErr(0))
	reading, err := app.Refresh(context.Background(), KindAgent, "claude")
	if !is429(err) {
		t.Fatalf("err = %v, want a 429", err)
	}
	if reading.Error == "" || !reading.ReadAt.Equal(first.ReadAt) || reading.Usage.Primary == nil {
		t.Fatalf("429 reading lost the previous windows: %+v", reading)
	}

	// Inside the quiet the source is not asked; the refusal answers the
	// cached reading and the quiet's error.
	now = now.Add(4*time.Minute + 59*time.Second)
	refused, err := app.Refresh(context.Background(), KindAgent, "claude")
	if !is429(err) {
		t.Fatalf("err = %v, want a 429", err)
	}
	if src.count() != 2 {
		t.Fatalf("refused read called the source: calls %d", src.count())
	}
	if refused.Error == "" || !refused.ReadAt.Equal(first.ReadAt) || refused.Usage.Primary == nil {
		t.Fatalf("refused reading = %+v", refused)
	}

	now = now.Add(time.Second)
	if _, err := app.Refresh(context.Background(), KindAgent, "claude"); !is429(err) {
		t.Fatalf("err = %v", err)
	}
	if src.count() != 3 {
		t.Fatalf("read after the quiet did not reach the source: calls %d", src.count())
	}
}

func TestLimitedSubjectHonorsRetryAfter(t *testing.T) {
	agents := newFakeAgents("claude")
	src := &fakeSource{}
	now := time.Date(2026, 12, 23, 1, 0, 0, 0, time.UTC)
	app := New(Deps{Credentials: testCredentials{}, Agents: agents, Source: src, Now: func() time.Time { return now }})
	src.set(valueobject.PlanUsage{}, limitedErr(471*time.Second))

	if _, err := app.Refresh(context.Background(), KindAgent, "claude"); !is429(err) {
		t.Fatalf("err = %v", err)
	}
	now = now.Add(470 * time.Second)
	if _, err := app.Refresh(context.Background(), KindAgent, "claude"); !is429(err) || src.count() != 1 {
		t.Fatalf("inside Retry-After: err=%v calls=%d", err, src.count())
	}
	now = now.Add(time.Second)
	if _, err := app.Refresh(context.Background(), KindAgent, "claude"); !is429(err) || src.count() != 2 {
		t.Fatalf("at Retry-After: err=%v calls=%d", err, src.count())
	}
}

func TestLimitedSubjectBackoffDoublesToAnHour(t *testing.T) {
	agents := newFakeAgents("claude")
	src := &fakeSource{}
	now := time.Date(2026, 12, 23, 1, 0, 0, 0, time.UTC)
	app := New(Deps{Credentials: testCredentials{}, Agents: agents, Source: src, Now: func() time.Time { return now }})
	src.set(valueobject.PlanUsage{}, limitedErr(0))

	// Consecutive 429s with no Retry-After wait 5m, 10m, 20m, 40m, then the
	// hour cap for good.
	for i, w := range []time.Duration{5, 10, 20, 40, 60, 60} {
		want := time.Duration(w) * time.Minute
		if _, err := app.Refresh(context.Background(), KindAgent, "claude"); !is429(err) {
			t.Fatalf("429 #%d: err = %v", i+1, err)
		}
		calls := src.count()
		now = now.Add(want - time.Second)
		if _, err := app.Refresh(context.Background(), KindAgent, "claude"); !is429(err) || src.count() != calls {
			t.Fatalf("429 #%d one second early: err=%v calls=%d want %d", i+1, err, src.count(), calls)
		}
		now = now.Add(time.Second)
	}
	if src.count() != 6 {
		t.Fatalf("source calls = %d, want six reads", src.count())
	}
}

func TestLimitedSubjectSuccessClearsTheCount(t *testing.T) {
	agents := newFakeAgents("claude")
	src := &fakeSource{usage: goodUsage()}
	now := time.Date(2026, 12, 23, 1, 0, 0, 0, time.UTC)
	app := New(Deps{Credentials: testCredentials{}, Agents: agents, Source: src, Now: func() time.Time { return now }})

	src.set(valueobject.PlanUsage{}, limitedErr(0))
	if _, err := app.Refresh(context.Background(), KindAgent, "claude"); !is429(err) {
		t.Fatalf("err = %v", err)
	}
	now = now.Add(5 * time.Minute)
	src.set(goodUsage(), nil)
	if _, err := app.Refresh(context.Background(), KindAgent, "claude"); err != nil {
		t.Fatal(err)
	}
	// A manual refresh right after the success reaches the source: the
	// quiet is gone.
	if _, err := app.Refresh(context.Background(), KindAgent, "claude"); err != nil {
		t.Fatal(err)
	}
	if src.count() != 3 {
		t.Fatalf("calls = %d, want three", src.count())
	}
	// The next 429 starts the backoff over at five minutes, not ten.
	src.set(valueobject.PlanUsage{}, limitedErr(0))
	if _, err := app.Refresh(context.Background(), KindAgent, "claude"); !is429(err) {
		t.Fatalf("err = %v", err)
	}
	calls := src.count()
	now = now.Add(4*time.Minute + 59*time.Second)
	if _, err := app.Refresh(context.Background(), KindAgent, "claude"); !is429(err) || src.count() != calls {
		t.Fatalf("second streak did not restart at five minutes: err=%v calls=%d want %d", err, src.count(), calls)
	}
	now = now.Add(time.Second)
	if _, err := app.Refresh(context.Background(), KindAgent, "claude"); !is429(err) || src.count() != calls+1 {
		t.Fatalf("at five minutes: err=%v calls=%d want %d", err, src.count(), calls+1)
	}
}

func TestLimitedSubjectNonLimitedFailureClearsTheQuiet(t *testing.T) {
	agents := newFakeAgents("claude")
	src := &fakeSource{usage: goodUsage()}
	now := time.Date(2026, 12, 23, 1, 0, 0, 0, time.UTC)
	app := New(Deps{Credentials: testCredentials{}, Agents: agents, Source: src, Now: func() time.Time { return now }})

	src.set(valueobject.PlanUsage{}, limitedErr(0))
	if _, err := app.Refresh(context.Background(), KindAgent, "claude"); !is429(err) {
		t.Fatalf("err = %v", err)
	}
	now = now.Add(5 * time.Minute)
	src.set(valueobject.PlanUsage{}, errors.New("network down"))
	if _, err := app.Refresh(context.Background(), KindAgent, "claude"); err == nil || is429(err) {
		t.Fatalf("err = %v, want the plain failure", err)
	}
	calls := src.count()
	// The failure was not a 429: no quiet stands, so the next refresh asks
	// the source at once.
	if _, err := app.Refresh(context.Background(), KindAgent, "claude"); err == nil {
		t.Fatal("second failure unexpectedly succeeded")
	}
	if src.count() != calls+1 {
		t.Fatalf("a non-429 failure left a quiet: calls %d want %d", src.count(), calls+1)
	}
}

func TestLimitedSubjectRetryAfterIsCutAtADay(t *testing.T) {
	agents := newFakeAgents("claude")
	src := &fakeSource{}
	now := time.Date(2026, 12, 23, 1, 0, 0, 0, time.UTC)
	app := New(Deps{Credentials: testCredentials{}, Agents: agents, Source: src, Now: func() time.Time { return now }})
	src.set(valueobject.PlanUsage{}, limitedErr(72*time.Hour))

	if _, err := app.Refresh(context.Background(), KindAgent, "claude"); !is429(err) {
		t.Fatalf("err = %v", err)
	}
	calls := src.count()
	now = now.Add(24*time.Hour - time.Second)
	if _, err := app.Refresh(context.Background(), KindAgent, "claude"); !is429(err) || src.count() != calls {
		t.Fatalf("inside the cut wait: err=%v calls=%d want %d", err, src.count(), calls)
	}
	now = now.Add(time.Second)
	if _, err := app.Refresh(context.Background(), KindAgent, "claude"); !is429(err) || src.count() != calls+1 {
		t.Fatalf("at the cut wait: err=%v calls=%d want %d", err, src.count(), calls+1)
	}
}

func TestAfterTurnInsideQuietSkipsOnlyThatSubject(t *testing.T) {
	agents := newFakeAgents("claude", "other")
	src := &fakeSource{}
	now := time.Date(2026, 12, 23, 1, 0, 0, 0, time.UTC)
	app := New(Deps{Credentials: testCredentials{}, Agents: agents, Source: src, Lifetime: context.Background(), Now: func() time.Time { return now }})
	src.set(valueobject.PlanUsage{}, limitedErr(time.Hour))

	if _, err := app.Refresh(context.Background(), KindAgent, "claude"); !is429(err) {
		t.Fatalf("err = %v", err)
	}
	// The throttle has lapsed but the quiet has not: AfterTurn starts no
	// read for this subject, while another subject reads as usual.
	now = now.Add(6 * time.Minute)
	app.AfterTurn(KindAgent, "claude")
	time.Sleep(10 * time.Millisecond)
	if src.count() != 1 {
		t.Fatalf("AfterTurn inside the quiet called the source: calls %d", src.count())
	}
	app.AfterTurn(KindAgent, "other")
	waitCount(t, src, 2)
}

func TestLimitedReadInsideQuietDoesNotNotify(t *testing.T) {
	agents := newFakeAgents("claude")
	src := &fakeSource{usage: goodUsage()}
	var mu sync.Mutex
	var notes []Reading
	app := New(Deps{
		Credentials: testCredentials{}, Agents: agents, Source: src,
		Notify: func(r Reading) { mu.Lock(); notes = append(notes, r); mu.Unlock() },
	})

	if _, err := app.Refresh(context.Background(), KindAgent, "claude"); err != nil {
		t.Fatal(err)
	}
	src.set(valueobject.PlanUsage{}, limitedErr(0))
	if _, err := app.Refresh(context.Background(), KindAgent, "claude"); !is429(err) {
		t.Fatalf("err = %v", err)
	}
	mu.Lock()
	if len(notes) != 2 {
		t.Fatalf("notifications = %d, want success + the 429", len(notes))
	}
	mu.Unlock()
	// The refused read changes nothing, so it must not notify again.
	if _, err := app.Refresh(context.Background(), KindAgent, "claude"); !is429(err) {
		t.Fatalf("err = %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(notes) != 2 {
		t.Fatalf("a refused read notified: %d notifications", len(notes))
	}
}

// resetUsage is a reading whose primary window resets at resetsAt — the
// shape refreshReset watches for.
func resetUsage(resetsAt time.Time) valueobject.PlanUsage {
	return valueobject.PlanUsage{
		Primary: &valueobject.UsageWindow{UsedPercent: 10, Window: 5 * time.Hour, ResetsAt: resetsAt},
	}
}

func TestRefreshResetReadsOnceAfterTheWindowResets(t *testing.T) {
	agents := newFakeAgents("claude")
	resetAt := time.Date(2026, 12, 23, 2, 0, 0, 0, time.UTC)
	src := &fakeSource{usage: resetUsage(resetAt)}
	now := resetAt.Add(-time.Hour)
	app := New(Deps{Credentials: testCredentials{}, Agents: agents, Source: src, Now: func() time.Time { return now }})

	if _, err := app.Refresh(context.Background(), KindAgent, "claude"); err != nil {
		t.Fatal(err)
	}
	if src.count() != 1 {
		t.Fatalf("calls = %d", src.count())
	}

	// Before ResetsAt + resetGrace the window has not finished resetting.
	now = resetAt.Add(resetGrace - time.Second)
	app.refreshReset(context.Background())
	if src.count() != 1 {
		t.Fatalf("read before the grace ended: calls %d", src.count())
	}

	// At ResetsAt + resetGrace exactly one read runs.
	now = resetAt.Add(resetGrace)
	src.set(resetUsage(resetAt.Add(5*time.Hour)), nil)
	app.refreshReset(context.Background())
	if src.count() != 2 {
		t.Fatalf("calls = %d, want the reset read", src.count())
	}

	// The fresh reading's window is hours away: no further read.
	app.refreshReset(context.Background())
	if src.count() != 2 {
		t.Fatalf("a fresh reading was read again: calls %d", src.count())
	}
}

func TestRefreshResetRetriesAnHourAfterAFailedRead(t *testing.T) {
	agents := newFakeAgents("claude")
	resetAt := time.Date(2026, 12, 23, 2, 0, 0, 0, time.UTC)
	src := &fakeSource{usage: resetUsage(resetAt)}
	now := resetAt.Add(-time.Hour)
	app := New(Deps{Credentials: testCredentials{}, Agents: agents, Source: src, Now: func() time.Time { return now }})

	if _, err := app.Refresh(context.Background(), KindAgent, "claude"); err != nil {
		t.Fatal(err)
	}
	src.set(valueobject.PlanUsage{}, errors.New("provider down"))
	now = resetAt.Add(resetGrace)
	app.refreshReset(context.Background())
	if src.count() != 2 {
		t.Fatalf("the reset read did not run: calls %d", src.count())
	}
	// The failed read keeps the old windows, so the subject stays due —
	// but a failed reading retries on the hour gap, not every tick.
	now = now.Add(30 * time.Minute)
	app.refreshReset(context.Background())
	if src.count() != 2 {
		t.Fatalf("retried inside the hour gap: calls %d", src.count())
	}
	now = now.Add(31 * time.Minute)
	app.refreshReset(context.Background())
	if src.count() != 3 {
		t.Fatalf("did not retry after the hour gap: calls %d", src.count())
	}
}

func TestRefreshResetSkipsAQuietAndAFreshReading(t *testing.T) {
	agents := newFakeAgents("claude")
	base := time.Date(2026, 12, 23, 1, 0, 0, 0, time.UTC)
	resetAt := base.Add(30 * time.Minute)
	src := &fakeSource{usage: resetUsage(resetAt)}
	now := base
	app := New(Deps{Credentials: testCredentials{}, Agents: agents, Source: src, Now: func() time.Time { return now }})

	if _, err := app.Refresh(context.Background(), KindAgent, "claude"); err != nil {
		t.Fatal(err)
	}
	// The window is due at 01:31; the source answers 429 instead.
	now = resetAt.Add(resetGrace)
	src.set(valueobject.PlanUsage{}, limitedErr(30*time.Minute))
	if _, err := app.Refresh(context.Background(), KindAgent, "claude"); !is429(err) {
		t.Fatalf("err = %v, want a 429", err)
	}
	if src.count() != 2 {
		t.Fatalf("calls = %d", src.count())
	}
	// Inside the quiet the reset watcher does not ask either.
	app.refreshReset(context.Background())
	if src.count() != 2 {
		t.Fatalf("the quiet subject was read: calls %d", src.count())
	}
	// Past the quiet and the failed-reading gap the read runs; the fresh
	// reading it stores is not due.
	now = now.Add(61 * time.Minute)
	src.set(resetUsage(now.Add(2*time.Hour)), nil)
	app.refreshReset(context.Background())
	if src.count() != 3 {
		t.Fatalf("calls = %d, want the post-quiet read", src.count())
	}
	app.refreshReset(context.Background())
	if src.count() != 3 {
		t.Fatalf("a fresh reading was read again: calls %d", src.count())
	}
}

func TestRefreshResetReadsDueProviders(t *testing.T) {
	providers := newFakeProviders("opencodego")
	resetAt := time.Date(2026, 12, 23, 2, 0, 0, 0, time.UTC)
	src := &fakeSource{usage: resetUsage(resetAt)}
	now := resetAt.Add(-time.Hour)
	app := New(Deps{Credentials: testCredentials{}, Providers: providers, Source: src, Now: func() time.Time { return now }})

	if _, err := app.Refresh(context.Background(), KindProvider, "opencodego"); err != nil {
		t.Fatal(err)
	}
	_, provs := src.kindCounts()
	if provs != 1 {
		t.Fatalf("provider reads = %d", provs)
	}
	now = resetAt.Add(resetGrace)
	app.refreshReset(context.Background())
	_, provs = src.kindCounts()
	if provs != 2 {
		t.Fatalf("provider reads after the reset = %d, want 2", provs)
	}
}
