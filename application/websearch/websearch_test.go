package appwebsearch

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appprovider "github.com/jahrulnr/nusashell/application/provider"
	"github.com/jahrulnr/nusashell/application/setting"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoconfig "github.com/jahrulnr/nusashell/infrastructure/repository/config"
	repoprovider "github.com/jahrulnr/nusashell/infrastructure/repository/provider"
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

type vault map[string]string

func (v vault) Get(_ context.Context, k string) (string, error) {
	if s, ok := v[k]; ok {
		return s, nil
	}
	return "", apperror.New(404, "not found", nil)
}
func (v vault) Set(_ context.Context, k, s string) error { v[k] = s; return nil }
func (v vault) Delete(_ context.Context, k string) error {
	if _, ok := v[k]; !ok {
		return apperror.New(404, "not found", nil)
	}
	delete(v, k)
	return nil
}
func (v vault) Close() error { return nil }

var _ drepo.SecretStore = vault{}

func newApp(t *testing.T) (*App, vault, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	raw, err := json.Marshal(config.NewConfig())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	secrets := vault{}
	app := New(Deps{
		Config: func() (config.WebSearchConfig, error) {
			c := config.NewConfig()
			if err := c.Load(repoconfig.NewLocal(), path); err != nil {
				return config.WebSearchConfig{}, err
			}
			return c.WebSearch, nil
		},
		Settings:    setting.New(repoconfig.NewLocal(), path),
		Secrets:     secrets,
		Credentials: testCredentials{},
		Native: func(p *aggregate.Provider) (bool, bool) {
			return p.Aggregator() == enum.AggregatorOmniRoute, false
		},
		Defaults: Defaults{Limit: 10, Timeout: 10 * time.Second},
	})
	return app, secrets, path
}

func sourceIn(t *testing.T, st Status, id string) SourceView {
	t.Helper()
	for _, s := range st.Sources {
		if s.ID == id {
			return s
		}
	}
	t.Fatalf("no source %q in %+v", id, st.Sources)
	return SourceView{}
}

func TestDefaultsWithoutKeys(t *testing.T) {
	for _, env := range []string{"BRAVE_SEARCH_API_KEY", "SERPER_API_KEY", "TAVILY_API_KEY", "GITHUB_TOKEN",
		"PIXABAY_API_KEY", "PEXELS_API_KEY", "YOUTUBE_API_KEY", "GOOGLE_API_KEY"} {
		t.Setenv(env, "")
	}
	app, _, _ := newApp(t)
	st, err := app.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !st.Enabled || st.Backend != "auto" || st.Limit != 0 || st.Defaults.Limit != 10 {
		t.Fatalf("status = %+v", st)
	}
	brave, serper := sourceIn(t, st, "brave"), sourceIn(t, st, "serper")
	if !brave.Active || brave.KeyState != "unset" || serper.Enabled || serper.Active || !serper.NeedsKey {
		t.Fatalf("brave=%+v serper=%+v", brave, serper)
	}
	for _, id := range []string{"pixabay", "pexels", "youtube"} {
		s := sourceIn(t, st, id)
		if !s.Keyed || !s.NeedsKey || !s.Media || s.Enabled || s.Active || s.KeyState != "unset" {
			t.Fatalf("%s = %+v", id, s)
		}
	}
	if tv := sourceIn(t, st, "tavily"); tv.Enabled || tv.Active || !tv.NeedsKey || tv.KeyState != "unset" {
		t.Fatalf("tavily = %+v", tv)
	}
	if g := sourceIn(t, st, "google"); !g.Keyed || !g.NeedsKey || g.Media || g.Enabled || g.Active || g.KeyState != "unset" {
		t.Fatalf("google = %+v", g)
	}
	for _, id := range []string{"openverse", "commons", "internetarchive"} {
		if s := sourceIn(t, st, id); !s.Fixed || !s.Media || !s.Enabled || !s.Active {
			t.Fatalf("%s = %+v", id, s)
		}
	}
	if sp := sourceIn(t, st, "startpage"); !sp.Fixed || !sp.Active {
		t.Fatalf("startpage = %+v", sp)
	}
}

func TestKeyedSourcesCarryKeyURL(t *testing.T) {
	app, _, _ := newApp(t)
	st, err := app.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"brave":   "https://api-dashboard.search.brave.com/app/keys",
		"serper":  "https://serper.dev/dashboard",
		"tavily":  "https://app.tavily.com/home",
		"github":  "https://github.com/settings/tokens",
		"pixabay": "https://pixabay.com/api/docs/",
		"pexels":  "https://www.pexels.com/api/",
		"youtube": "https://console.cloud.google.com/apis/credentials",
		"google":  "https://console.cloud.google.com/apis/credentials",
	}
	for id, url := range want {
		if s := sourceIn(t, st, id); !s.Keyed || s.KeyURL != url {
			t.Fatalf("%s = %+v", id, s)
		}
	}
	for _, s := range st.Sources {
		if s.Fixed && s.KeyURL != "" {
			t.Fatalf("fixed source %s carries keyUrl %q", s.ID, s.KeyURL)
		}
	}
	out, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `"keyUrl"`) {
		t.Fatalf("status JSON lacks keyUrl: %s", out)
	}
}

func TestSetKeyVaultsAndNeverAnswersIt(t *testing.T) {
	t.Setenv("SERPER_API_KEY", "")
	app, secrets, path := newApp(t)
	ctx := context.Background()
	st, err := app.SetKey(ctx, "serper", "  sk-serper-123  ")
	if err != nil {
		t.Fatal(err)
	}
	serper := sourceIn(t, st, "serper")
	if serper.KeyState != "vaulted" || !serper.Enabled || !serper.Active {
		t.Fatalf("serper = %+v", serper)
	}
	if secrets[drepo.WebSearchSecretKey("serper")] != "sk-serper-123" {
		t.Fatalf("vault = %v", secrets)
	}
	file, _ := os.ReadFile(path)
	if strings.Contains(string(file), "sk-serper-123") ||
		!strings.Contains(string(file), valueobject.SecretRef(drepo.WebSearchSecretKey("serper"))) {
		t.Fatalf("config file = %s", file)
	}
	out, _ := json.Marshal(st)
	if strings.Contains(string(out), "sk-serper-123") {
		t.Fatalf("status leaks the key: %s", out)
	}
	resolved, err := app.WebSearchSettings(ctx)
	if err != nil || resolved.Serper.Key != "sk-serper-123" || !resolved.Serper.Enabled {
		t.Fatalf("resolved = %+v %v", resolved.Serper, err)
	}

	st, err = app.ClearKey(ctx, "serper")
	if err != nil {
		t.Fatal(err)
	}
	if s := sourceIn(t, st, "serper"); s.KeyState != "unset" || s.Active {
		t.Fatalf("after clear = %+v", s)
	}
	if _, ok := secrets[drepo.WebSearchSecretKey("serper")]; ok {
		t.Fatal("the vault still holds the key")
	}
	// Clearing again is fine: nothing is left to forget.
	if _, err := app.ClearKey(ctx, "serper"); err != nil {
		t.Fatal(err)
	}
}

func TestEnvReference(t *testing.T) {
	t.Setenv("MY_BRAVE", "brave-from-env")
	app, secrets, _ := newApp(t)
	st, err := app.SetKey(context.Background(), "brave", "env:MY_BRAVE")
	if err != nil {
		t.Fatal(err)
	}
	if b := sourceIn(t, st, "brave"); b.KeyState != "env" || len(secrets) != 0 {
		t.Fatalf("brave = %+v vault = %v", b, secrets)
	}
	resolved, _ := app.WebSearchSettings(context.Background())
	if resolved.Brave.Key != "brave-from-env" {
		t.Fatalf("key = %q", resolved.Brave.Key)
	}
	t.Setenv("MY_BRAVE", "")
	st, _ = app.Status(context.Background())
	if b := sourceIn(t, st, "brave"); b.KeyState != "missing" || b.Note == "" {
		t.Fatalf("brave without its variable = %+v", b)
	}
}

func TestDanglingVaultReferenceReadsAsMissing(t *testing.T) {
	app, secrets, _ := newApp(t)
	ctx := context.Background()
	if _, err := app.SetKey(ctx, "tavily", "tv-1"); err != nil {
		t.Fatal(err)
	}
	delete(secrets, drepo.WebSearchSecretKey("tavily"))
	app.forget()
	st, _ := app.Status(ctx)
	if tv := sourceIn(t, st, "tavily"); tv.KeyState != "missing" || tv.Active {
		t.Fatalf("tavily = %+v", tv)
	}
	resolved, err := app.WebSearchSettings(ctx)
	if err != nil || resolved.Tavily.Key != "" {
		t.Fatalf("resolved = %+v %v", resolved.Tavily, err)
	}
}

func TestLiteralReferenceRefused(t *testing.T) {
	app, _, _ := newApp(t)
	if _, err := app.d.Settings.SetMany(map[string]string{"websearch.brave.key_ref": "plain-key"}); err == nil {
		t.Fatal("a literal key in the config was accepted")
	}
	if _, err := app.SetKey(context.Background(), "brave", "secret:other"); err == nil {
		t.Fatal("a vault reference was accepted as a key")
	}
	if _, err := app.SetKey(context.Background(), "bing", "k"); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("unknown source: %v", err)
	}
}

// A keyed media source behaves like the keyed text sources: SetKey vaults
// the key, turns the source on, and the resolved settings carry both; the
// media toggle is editable and ClearKey forgets the vault entry.
func TestMediaSourceKeyLifecycle(t *testing.T) {
	t.Setenv("PIXABAY_API_KEY", "")
	app, secrets, _ := newApp(t)
	ctx := context.Background()

	st, err := app.SetKey(ctx, "pixabay", "px-1")
	if err != nil {
		t.Fatal(err)
	}
	px := sourceIn(t, st, "pixabay")
	if !px.Keyed || !px.NeedsKey || !px.Media || !px.Enabled || !px.Active || px.KeyState != "vaulted" {
		t.Fatalf("pixabay = %+v", px)
	}
	if secrets[drepo.WebSearchSecretKey("pixabay")] != "px-1" {
		t.Fatalf("vault = %v", secrets)
	}
	resolved, err := app.WebSearchSettings(ctx)
	if err != nil || resolved.Pixabay.Key != "px-1" || !resolved.Pixabay.Enabled {
		t.Fatalf("resolved = %+v %v", resolved.Pixabay, err)
	}

	st, err = app.Update(ctx, map[string]json.RawMessage{"pixabay.enabled": json.RawMessage(`"off"`)})
	if err != nil {
		t.Fatal(err)
	}
	if px := sourceIn(t, st, "pixabay"); px.Enabled || px.Active {
		t.Fatalf("pixabay after off = %+v", px)
	}

	st, err = app.ClearKey(ctx, "pixabay")
	if err != nil {
		t.Fatal(err)
	}
	if px := sourceIn(t, st, "pixabay"); px.KeyState != "unset" || px.Active {
		t.Fatalf("pixabay after clear = %+v", px)
	}
	if _, ok := secrets[drepo.WebSearchSecretKey("pixabay")]; ok {
		t.Fatal("the vault still holds the key")
	}
}

func TestUpdateIsLiveAndWhitelisted(t *testing.T) {
	app, _, _ := newApp(t)
	ctx := context.Background()
	if _, err := app.WebSearchSettings(ctx); err != nil { // warm the cache
		t.Fatal(err)
	}
	st, err := app.Update(ctx, map[string]json.RawMessage{"limit": json.RawMessage(`20`), "enabled": json.RawMessage(`"off"`)})
	if err != nil {
		t.Fatal(err)
	}
	if st.Limit != 20 || st.Enabled {
		t.Fatalf("status = %+v", st)
	}
	resolved, _ := app.WebSearchSettings(ctx)
	if resolved.Limit != 20 || resolved.Enabled {
		t.Fatalf("resolved = %+v", resolved)
	}
	if _, err := app.Update(ctx, map[string]json.RawMessage{"brave.key_ref": json.RawMessage(`"env:X"`)}); err == nil {
		t.Fatal("a key reference was set through Update")
	}
	if _, err := app.Update(ctx, map[string]json.RawMessage{"limit": json.RawMessage(`99`)}); err == nil {
		t.Fatal("an out-of-range limit was accepted")
	}
}

func TestEditsMadeElsewhereArriveAfterTheCache(t *testing.T) {
	app, _, _ := newApp(t)
	clock := time.Now()
	app.now = func() time.Time { return clock }
	ctx := context.Background()
	if _, err := app.WebSearchSettings(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := app.d.Settings.SetMany(map[string]string{"websearch.limit": "7"}); err != nil {
		t.Fatal(err)
	}
	if st, _ := app.WebSearchSettings(ctx); st.Limit != 0 {
		t.Fatalf("within the cache window limit = %d", st.Limit)
	}
	clock = clock.Add(cacheFor)
	if st, _ := app.WebSearchSettings(ctx); st.Limit != 7 {
		t.Fatalf("after the cache window limit = %d", st.Limit)
	}
}

func TestProviderBackendProblem(t *testing.T) {
	app, _, _ := newApp(t)
	st, err := app.Update(context.Background(), map[string]json.RawMessage{
		"backend": json.RawMessage(`"provider"`), "provider": json.RawMessage(`"openai"`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if st.ProviderProblem == "" {
		t.Fatal("a provider without native search was not flagged")
	}
}

// Native search is read off the loaded provider — its declared
// aggregator — never its id, so a router named anything is recognized and
// a provider named "omniroute" without the declaration is not.
func TestProviderBackendNativeByAggregator(t *testing.T) {
	app, _, _ := newApp(t)
	providers := repoprovider.NewProviderRepository(t.TempDir(), nil)
	router, _ := aggregate.NewProvider("my-router", "", "http://localhost:20128/v1", enum.StyleCompletion)
	_ = router.SetAggregator(enum.AggregatorOmniRoute)
	named, _ := aggregate.NewProvider("omniroute", "", "http://localhost:20129/v1", enum.StyleCompletion)
	for _, p := range []*aggregate.Provider{&router, &named} {
		if err := providers.Save(context.Background(), p); err != nil {
			t.Fatal(err)
		}
	}
	app.d.Providers = providers
	for id, flagged := range map[string]bool{"my-router": false, "omniroute": true, "missing": true} {
		st, err := app.Update(context.Background(), map[string]json.RawMessage{
			"backend": json.RawMessage(`"provider"`), "provider": json.RawMessage(`"` + id + `"`),
		})
		if err != nil {
			t.Fatal(err)
		}
		if (st.ProviderProblem != "") != flagged {
			t.Errorf("%s: problem %q, want flagged=%v", id, st.ProviderProblem, flagged)
		}
	}
}

type stubTool struct {
	name string
	text string
	err  error
	got  string
}

func (s *stubTool) Schema() valueobject.ToolSchema {
	sch, _ := valueobject.NewToolSchema(s.name, "stub", json.RawMessage(`{"type":"object"}`), true, enum.ToolPermissionAgent)
	return sch
}
func (s *stubTool) Execute(_ context.Context, call entity.ToolCall, _ dservice.ToolEmitter) (dservice.ToolResult, error) {
	s.got = call.Input()
	return dservice.ToolResult{Text: s.text}, s.err
}

func TestRunsTheRealTool(t *testing.T) {
	app, _, _ := newApp(t)
	search := &stubTool{name: "web_search", text: `{"results":[{"title":"x"}],"backend":"searchwire"}`}
	fetch := &stubTool{name: "web_fetch", err: apperror.New(502, "brave: 429 too many requests", nil)}
	media := &stubTool{name: "web_search_media", text: `{"results":[{"title":"cat"}]}`}
	app.UseTools(search, fetch, media)
	ctx := context.Background()

	res, err := app.Test(ctx, TestInput{Tool: "search", Query: "golang", Limit: 3})
	if err != nil || !strings.Contains(string(res.Output), `"title"`) {
		t.Fatalf("search = %+v %v", res, err)
	}
	if !strings.Contains(search.got, `"query":"golang"`) || !strings.Contains(search.got, `"limit":3`) {
		t.Fatalf("search input = %s", search.got)
	}
	res, err = app.Test(ctx, TestInput{Tool: "fetch", URL: "https://example.com"})
	if err != nil || res.Error != "brave: 429 too many requests" {
		t.Fatalf("fetch = %+v %v", res, err)
	}
	res, err = app.Test(ctx, TestInput{Tool: "media", Query: "cats", Limit: 2})
	if err != nil || !strings.Contains(string(res.Output), `"cat"`) {
		t.Fatalf("media = %+v %v", res, err)
	}
	if !strings.Contains(media.got, `"query":"cats"`) || !strings.Contains(media.got, `"limit":2`) {
		t.Fatalf("media input = %s", media.got)
	}
	if _, err := app.Test(ctx, TestInput{Tool: "search"}); err == nil {
		t.Fatal("an empty query was run")
	}
	if _, err := app.Test(ctx, TestInput{Tool: "media"}); err == nil {
		t.Fatal("an empty media query was run")
	}
	if _, err := app.Test(ctx, TestInput{Tool: "answer", Query: "x"}); err == nil {
		t.Fatal("an unknown tool was run")
	}
}

// hangingSearch blocks until its ctx dies — the shape of an endpoint that
// never answers.
type hangingSearch struct{ schema valueobject.ToolSchema }

func newHangingSearch(t *testing.T) hangingSearch {
	t.Helper()
	schema, err := valueobject.NewToolSchema("websearch", "never answers",
		json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"}},"required":["query"]}`),
		true, enum.ToolPermissionGeneral)
	if err != nil {
		t.Fatal(err)
	}
	return hangingSearch{schema}
}

func (h hangingSearch) Schema() valueobject.ToolSchema { return h.schema }

func (h hangingSearch) Execute(ctx context.Context, _ entity.ToolCall, _ dservice.ToolEmitter) (dservice.ToolResult, error) {
	<-ctx.Done()
	return dservice.ToolResult{}, ctx.Err()
}

// The test-run seam: a search that outlives the ceiling answers the shared
// timed-out text in the response body — not a transport error, not the
// parent cancel. Mutation target: dropping the WithTimeout at this seam
// leaves the parent ctx (2s below) as the only stopper, so Error carries
// the ctx error text instead — red.
func TestTryItDeadlineAnswersTimedOutText(t *testing.T) {
	old := toolCallDeadline
	toolCallDeadline = 150 * time.Millisecond
	t.Cleanup(func() { toolCallDeadline = old })

	app, _, _ := newApp(t)
	app.UseTools(newHangingSearch(t), nil, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := app.Test(ctx, TestInput{Tool: "search", Query: "anything"})
	if err != nil {
		t.Fatalf("a timed-out test-run is a response, not a transport error: %v", err)
	}
	if out.Error != dservice.ToolCallTimeoutText {
		t.Fatalf("Error = %q, want the shared %q", out.Error, dservice.ToolCallTimeoutText)
	}
	if out.DurationMS >= 2000 {
		t.Fatalf("the run waited for the parent ctx (%dms) — the seam deadline never fired", out.DurationMS)
	}
}

// failCredentials answers CredentialFor with a fixed error — the shape of
// a signed-out or unrefreshable provider credential.
type failCredentials struct{ err error }

func (f failCredentials) CredentialFor(context.Context, *aggregate.Provider, string) (appprovider.Bearer, error) {
	return appprovider.Bearer{}, f.err
}

// chatGPTPlanRepo saves one ChatGPT-plan provider whose OAuth credential is
// revoked — the needs-sign-in state — or signed in when revoked is false.
func chatGPTPlanRepo(t *testing.T, app *App, revoked bool) {
	t.Helper()
	providers := repoprovider.NewProviderRepository(t.TempDir(), vault{})
	g, err := aggregate.NewProvider("plan", "ChatGPT plan", "https://chatgpt.com/backend-api/codex", enum.StyleResponses)
	if err != nil {
		t.Fatal(err)
	}
	g.SetCredential(valueobject.NewOAuthCredential(valueobject.OAuthToken{
		AccessToken:  "at-1",
		RefreshToken: "rt-1",
		ExpiresAt:    time.Now().Add(time.Hour),
		Revoked:      revoked,
		Account:      valueobject.OAuthAccount{ID: "acct-1"},
	}))
	if err := providers.Save(context.Background(), &g); err != nil {
		t.Fatal(err)
	}
	app.d.Providers = providers
	// The app's Native dep must recognize the ChatGPT host like production.
	app.d.Native = func(p *aggregate.Provider) (bool, bool) {
		native := strings.Contains(p.Endpoint(), "chatgpt.com")
		return native, native
	}
}

// W1: a provider backend whose credential cannot be used resolves to no
// provider and carries the reason for the tools' backendFallback note.
func TestProviderBackendCredentialFailureSetsProviderProblem(t *testing.T) {
	app, _, _ := newApp(t)
	chatGPTPlanRepo(t, app, true)
	app.d.Credentials = failCredentials{err: apperror.NewCoded(401, appprovider.ErrCodeProviderNeedsSignIn, "sign in again to use this provider", nil)}
	_, err := app.Update(context.Background(), map[string]json.RawMessage{
		"backend": json.RawMessage(`"provider"`), "provider": json.RawMessage(`"plan"`),
		"model": json.RawMessage(`"gpt-5-codex"`),
	})
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := app.WebSearchSettings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if resolved.Provider.Endpoint != "" {
		t.Fatalf("provider = %+v", resolved.Provider)
	}
	if resolved.ProviderProblem != "sign in again to use this provider" {
		t.Fatalf("ProviderProblem = %q", resolved.ProviderProblem)
	}
}

// W2: a native provider whose credential needs sign-in lists native:false
// with the signed-out problem, and as the selected provider reports the
// signed-out providerProblem; signed in it lists native with needsModel.
func TestStatusMarksSignedOutNativeProvider(t *testing.T) {
	for _, tc := range []struct {
		name        string
		revoked     bool
		wantNative  bool
		wantProblem string
	}{
		{"signed out", true, false, "Signed out — sign in on its card in Settings → Providers."},
		{"signed in", false, true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, _, _ := newApp(t)
			chatGPTPlanRepo(t, app, tc.revoked)
			st, err := app.Update(context.Background(), map[string]json.RawMessage{
				"backend": json.RawMessage(`"provider"`), "provider": json.RawMessage(`"plan"`),
				"model": json.RawMessage(`"gpt-5-codex"`),
			})
			if err != nil {
				t.Fatal(err)
			}
			var opt *ProviderOption
			for i := range st.Providers {
				if st.Providers[i].ID == "plan" {
					opt = &st.Providers[i]
				}
			}
			if opt == nil {
				t.Fatalf("no plan provider in %+v", st.Providers)
			}
			if opt.Native != tc.wantNative || opt.Problem != tc.wantProblem {
				t.Fatalf("option = %+v", opt)
			}
			if tc.revoked {
				want := "This provider is signed out — sign in on its card in Settings → Providers; until then searches use the built-in metasearch."
				if st.ProviderProblem != want {
					t.Fatalf("providerProblem = %q", st.ProviderProblem)
				}
			} else if st.ProviderProblem != "" {
				t.Fatalf("providerProblem = %q", st.ProviderProblem)
			}
		})
	}
}

// W3: the provider backend's web identity carries the sign-in's account id
// so the plan search can send ChatGPT-Account-ID.
func TestProviderBackendBindsAccountID(t *testing.T) {
	app, _, _ := newApp(t)
	chatGPTPlanRepo(t, app, false)
	app.d.Credentials = testCredentials{}
	// testCredentials answers the oauth access token and account id.
	_, err := app.Update(context.Background(), map[string]json.RawMessage{
		"backend": json.RawMessage(`"provider"`), "provider": json.RawMessage(`"plan"`),
		"model": json.RawMessage(`"gpt-5-codex"`),
	})
	if err != nil {
		t.Fatal(err)
	}
	app.forget()
	resolved, err := app.WebSearchSettings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if resolved.Provider.AccountID != "acct-1" || resolved.Provider.APIKey != "at-1" {
		t.Fatalf("provider = %+v", resolved.Provider)
	}
}

// Tavily's "auto" follows the key: the implicit environment variable turns
// it on in the status and the resolved settings, an explicit off vetoes
// it, and an explicit reference that resolves to nothing does not let the
// library's own environment read take over.
func TestTavilyAutoFollowsTheKey(t *testing.T) {
	t.Setenv("TAVILY_API_KEY", "tv-env")
	t.Setenv("TAVILY_MISSING", "")
	app, _, _ := newApp(t)
	ctx := context.Background()

	st, err := app.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if tv := sourceIn(t, st, "tavily"); !tv.Enabled || !tv.Active || tv.KeyState != "env" {
		t.Fatalf("tavily with env key = %+v", tv)
	}
	resolved, err := app.WebSearchSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !resolved.Tavily.Enabled || resolved.Tavily.Key != "tv-env" {
		t.Fatalf("resolved tavily = %+v", resolved.Tavily)
	}

	if _, err := app.d.Settings.SetMany(map[string]string{"websearch.tavily.enabled": "off"}); err != nil {
		t.Fatal(err)
	}
	app.forget()
	st, _ = app.Status(ctx)
	if tv := sourceIn(t, st, "tavily"); tv.Enabled || tv.Active {
		t.Fatalf("tavily after off = %+v", tv)
	}
	resolved, _ = app.WebSearchSettings(ctx)
	if resolved.Tavily.Enabled {
		t.Fatal("tavily stayed on after explicit off")
	}

	// Point the reference at a variable that is not set while the
	// implicit one still is: the source stays off rather than silently
	// reading TAVILY_API_KEY behind the owner's back.
	if _, err := app.d.Settings.SetMany(map[string]string{
		"websearch.tavily.enabled": "auto",
		"websearch.tavily.key_ref": "env:TAVILY_MISSING",
	}); err != nil {
		t.Fatal(err)
	}
	app.forget()
	resolved, _ = app.WebSearchSettings(ctx)
	if resolved.Tavily.Enabled || resolved.Tavily.Key != "" {
		t.Fatalf("tavily with a broken reference = %+v", resolved.Tavily)
	}
	st, _ = app.Status(ctx)
	if tv := sourceIn(t, st, "tavily"); tv.KeyState != "missing" || tv.Enabled || tv.Active {
		t.Fatalf("tavily broken reference = %+v", tv)
	}
}

// The shared Google Cloud key is a credential like any other: stored in
// the vault, turned on with it, carried into the resolved settings for
// the runtime — and never serialized into the status.
func TestGoogleKeyStaysOutOfStatus(t *testing.T) {
	t.Setenv("GOOGLE_API_KEY", "")
	app, secrets, _ := newApp(t)
	ctx := context.Background()
	st, err := app.SetKey(ctx, "google", "gcp-secret-1")
	if err != nil {
		t.Fatal(err)
	}
	g := sourceIn(t, st, "google")
	if !g.Keyed || !g.Enabled || !g.Active || !g.NeedsKey || g.KeyState != "vaulted" || g.Media {
		t.Fatalf("google = %+v", g)
	}
	if secrets[drepo.WebSearchSecretKey("google")] != "gcp-secret-1" {
		t.Fatalf("vault = %v", secrets)
	}
	out, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "gcp-secret-1") {
		t.Fatalf("status leaks the key: %s", out)
	}
	resolved, err := app.WebSearchSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !resolved.Google.Enabled || resolved.Google.Key != "gcp-secret-1" {
		t.Fatalf("resolved google = %+v", resolved.Google)
	}
}

// YouTube borrows the shared Google Cloud key only while it has no key
// reference of its own and Google is on; a dedicated key wins, an
// explicit missing reference does not borrow, and turning Google off
// removes the fallback.
func TestYouTubeSharesTheGoogleKey(t *testing.T) {
	t.Setenv("YOUTUBE_API_KEY", "")
	t.Setenv("GOOGLE_API_KEY", "")
	t.Setenv("YOUTUBE_MISSING", "")
	app, _, _ := newApp(t)
	ctx := context.Background()
	set := func(kv map[string]string) {
		t.Helper()
		if _, err := app.d.Settings.SetMany(kv); err != nil {
			t.Fatal(err)
		}
		app.forget()
	}

	// YouTube on with no key anywhere stays off.
	set(map[string]string{"websearch.youtube.enabled": "on"})
	resolved, err := app.WebSearchSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if resolved.YouTube.Enabled || resolved.YouTube.Key != "" {
		t.Fatalf("youtube without any key = %+v", resolved.YouTube)
	}

	// The Google key turns on and YouTube picks it up.
	if _, err := app.SetKey(ctx, "google", "gcp-shared"); err != nil {
		t.Fatal(err)
	}
	resolved, _ = app.WebSearchSettings(ctx)
	if !resolved.Google.Enabled || resolved.Google.Key != "gcp-shared" {
		t.Fatalf("google = %+v", resolved.Google)
	}
	if !resolved.YouTube.Enabled || resolved.YouTube.Key != "gcp-shared" {
		t.Fatalf("youtube did not borrow the google key = %+v", resolved.YouTube)
	}
	st, _ := app.Status(ctx)
	if yt := sourceIn(t, st, "youtube"); yt.NeedsKey || !yt.Active || yt.Note != "Uses the shared Google Cloud key." {
		t.Fatalf("youtube status = %+v", yt)
	}

	// A dedicated YouTube key wins over the shared one.
	if _, err := app.SetKey(ctx, "youtube", "yt-own"); err != nil {
		t.Fatal(err)
	}
	resolved, _ = app.WebSearchSettings(ctx)
	if resolved.YouTube.Key != "yt-own" {
		t.Fatalf("youtube key = %q, want its own", resolved.YouTube.Key)
	}

	// An explicit reference that resolves to nothing does not borrow.
	set(map[string]string{"websearch.youtube.key_ref": "env:YOUTUBE_MISSING"})
	resolved, _ = app.WebSearchSettings(ctx)
	if resolved.YouTube.Enabled || resolved.YouTube.Key != "" {
		t.Fatalf("youtube with broken reference = %+v", resolved.YouTube)
	}

	// Back to no reference: the share returns, until Google goes off.
	if _, err := app.ClearKey(ctx, "youtube"); err != nil {
		t.Fatal(err)
	}
	resolved, _ = app.WebSearchSettings(ctx)
	if !resolved.YouTube.Enabled || resolved.YouTube.Key != "gcp-shared" {
		t.Fatalf("youtube after clear = %+v", resolved.YouTube)
	}
	set(map[string]string{"websearch.google.enabled": "off"})
	resolved, _ = app.WebSearchSettings(ctx)
	if resolved.Google.Enabled || resolved.YouTube.Enabled || resolved.YouTube.Key != "" {
		t.Fatalf("after google off: google %+v youtube %+v", resolved.Google, resolved.YouTube)
	}
	st, _ = app.Status(ctx)
	if yt := sourceIn(t, st, "youtube"); !yt.NeedsKey {
		t.Fatalf("youtube after google off = %+v", yt)
	}
}
