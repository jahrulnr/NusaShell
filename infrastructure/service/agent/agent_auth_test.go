package agent

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/service/agent/acp"
)

// clearOpenAIEnv insulates the openai api-key projection from keys the
// test machine itself exports.
func clearOpenAIEnv(t *testing.T) {
	t.Helper()
	t.Setenv("CODEX_API_KEY", "")
	t.Setenv("OPENAI_API_KEY", "")
}

// The projection orders the owner-facing list — device-code first, then
// terminal, then the rest, stable inside each group — drops the openai
// api-key method unless the launch environment carries a key, and marks
// which methods may open a browser on this machine.
func TestAgentAuthMethodsProjection(t *testing.T) {
	launch := []string{"agent", "--flag"}
	apiKey := func(provider string) json.RawMessage {
		return json.RawMessage(`{"api-key":{"provider":"` + provider + `"}}`)
	}
	methods := []acp.AuthMethod{
		{ID: "api-key", Name: "API key", Meta: apiKey("openai")},
		{ID: "chat-gpt", Name: "ChatGPT"},
		{ID: "chat-gpt-device-code", Name: "Device code"},
		{ID: "term", Name: "Terminal", Type: "terminal", Args: []string{"--login"}},
		{ID: "other", Name: "Other"},
	}

	got := agentAuthMethods(methods, launch, true)
	wantOrder := []string{"chat-gpt-device-code", "term", "api-key", "chat-gpt", "other"}
	if len(got) != len(wantOrder) {
		t.Fatalf("methods = %+v", got)
	}
	for i, id := range wantOrder {
		if got[i].ID != id {
			t.Fatalf("order = %v, want %v", got, wantOrder)
		}
	}
	local := map[string]bool{}
	for _, m := range got {
		local[m.ID] = m.LocalBrowser
	}
	for id, want := range map[string]bool{
		"chat-gpt-device-code": false,
		"term":                 false,
		"api-key":              false,
		"chat-gpt":             true,
		"other":                true,
	} {
		if local[id] != want {
			t.Fatalf("LocalBrowser[%s] = %v, want %v", id, local[id], want)
		}
	}
	if term := got[1]; !slices.Equal(term.Command, []string{"agent", "--flag", "--login"}) {
		t.Fatalf("terminal command = %v", term.Command)
	}

	// Without a key the openai api-key method is dropped; a google one is
	// never filtered.
	got = agentAuthMethods([]acp.AuthMethod{
		{ID: "api-key-openai", Name: "OpenAI", Meta: apiKey("openai")},
		{ID: "api-key-google", Name: "Google", Meta: apiKey("google")},
		{ID: "plain", Name: "Plain"},
	}, launch, false)
	ids := make([]string, 0, len(got))
	for _, m := range got {
		ids = append(ids, m.ID)
	}
	if want := []string{"api-key-google", "plain"}; !slices.Equal(ids, want) {
		t.Fatalf("filtered order = %v, want %v", ids, want)
	}
	if got[0].LocalBrowser {
		t.Fatalf("api-key method LocalBrowser = true, want false")
	}

	// A two-method list keeps wire order inside its groups: terminal first.
	got = agentAuthMethods([]acp.AuthMethod{
		{ID: "other", Name: "Other"},
		{ID: "term", Name: "Terminal", Type: "terminal"},
	}, launch, false)
	if len(got) != 2 || got[0].ID != "term" || got[1].ID != "other" {
		t.Fatalf("two-method order = %+v", got)
	}
	if got[1].LocalBrowser != true || got[0].LocalBrowser {
		t.Fatalf("LocalBrowser = %v/%v, want other=true term=false", got[1].LocalBrowser, got[0].LocalBrowser)
	}
}

// The openai api-key fact comes from the environment the process really
// gets: the login environ overlaid with the agent's own launch env.
func TestOpenAIKeyConfigured(t *testing.T) {
	clearOpenAIEnv(t)
	for name, tc := range map[string]struct {
		launch map[string]string
		osEnv  string
		want   bool
	}{
		"nothing":            {nil, "", false},
		"codex in launch":    {map[string]string{"CODEX_API_KEY": "k"}, "", true},
		"openai in launch":   {map[string]string{"OPENAI_API_KEY": "k"}, "", true},
		"empty in launch":    {map[string]string{"CODEX_API_KEY": ""}, "", false},
		"openai in os env":   {nil, "os-key", true},
		"launch beats empty": {map[string]string{"OPENAI_API_KEY": "k"}, "", true},
	} {
		t.Run(name, func(t *testing.T) {
			if tc.osEnv != "" {
				t.Setenv("OPENAI_API_KEY", tc.osEnv)
			}
			if got := openAIKeyConfigured(tc.launch); got != tc.want {
				t.Fatalf("openAIKeyConfigured = %v, want %v", got, tc.want)
			}
		})
	}
}

// A sessionless url elicitation parks as the sign-in prompt only inside an
// Authenticate window and only for an http(s) URL the elicitation rules
// accept.
func TestNoteSignInPromptWindowAndURL(t *testing.T) {
	rt := New(Options{ClientName: "nusashell-test", ClientVersion: "0"})
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })
	p := &proc{agentID: "fake"}

	// No sign-in window: nothing is stored.
	if rt.noteSignInPrompt(p, "msg", "https://example.test/login") {
		t.Fatal("prompt stored outside an Authenticate call")
	}
	st := rt.statusLocked("fake")
	st.signIn = &agentSignIn{token: 1}
	for _, raw := range []string{"ftp://example.test/x", "notaurl", "file:///etc/passwd", ""} {
		if rt.noteSignInPrompt(p, "msg", raw) {
			t.Fatalf("non-http URL %q stored", raw)
		}
	}
	if st.signIn.prompt != nil {
		t.Fatalf("prompt = %+v after rejected URLs", st.signIn.prompt)
	}
	if !rt.noteSignInPrompt(p, "open this", "https://example.test/device") {
		t.Fatal("https URL not stored inside the window")
	}
	if st.signIn.prompt == nil || st.signIn.prompt.URL != "https://example.test/device" || st.signIn.prompt.Message != "open this" {
		t.Fatalf("prompt = %+v", st.signIn.prompt)
	}
}

// A prompt refused with ACP's auth-required code is a credential failure
// at 401 — and signing in afterwards lets the same turn through.
func TestPromptAuthRequiredIsACredentialFailure(t *testing.T) {
	rt, in := setup(t, "hello")
	if err := in.Agent.SetEnv(map[string]string{"FAKE_ACP_AUTH": "1", "FAKE_ACP_AUTH_OPEN": "1"}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	err := rt.Prompt(ctx, in, (&recorder{}).handle, nil)
	ae := apperror.As(err)
	if ae.StatusCode() != 401 || ae.Code() != "agent_credential" {
		t.Fatalf("prompt error = %v (%d %s), want 401 agent_credential", err, ae.StatusCode(), ae.Code())
	}
	if class, _ := apperror.AgentClass(err); class != apperror.AgentClassCredential {
		t.Fatalf("class = %s, want credential", class)
	}
	if err := rt.Authenticate(ctx, in.Agent, "fake-login"); err != nil {
		t.Fatal(err)
	}
	if err := rt.Prompt(ctx, in, (&recorder{}).handle, nil); err != nil {
		t.Fatalf("prompt after sign-in: %v", err)
	}
}

// The openai api-key method is hidden unless the agent's own environment
// carries a key; a google api-key method is never filtered.
func TestProbeProjectsAPIKeyMethodsByEnv(t *testing.T) {
	clearOpenAIEnv(t)
	rt := New(Options{ClientName: "nusashell-test", ClientVersion: "0"})
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	probe, err := rt.Probe(ctx, probeCandidate(t, "no-key", map[string]string{
		"FAKE_ACP_AUTH": "1", "FAKE_ACP_AUTH_APIKEY": "1",
	}))
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 0, len(probe.AuthMethods))
	local := map[string]bool{}
	for _, m := range probe.AuthMethods {
		ids = append(ids, m.ID)
		local[m.ID] = m.LocalBrowser
	}
	// Wire order fake-login, fake-terminal, api-key-openai, api-key-google;
	// the openai key method drops, terminal sorts ahead of the rest.
	if want := []string{"fake-terminal", "fake-login", "api-key-google"}; !slices.Equal(ids, want) {
		t.Fatalf("methods without a key = %v, want %v", ids, want)
	}
	if local["api-key-google"] || !local["fake-login"] {
		t.Fatalf("LocalBrowser = %v, want api-key false / fake-login true", local)
	}

	probe, err = rt.Probe(ctx, probeCandidate(t, "with-key", map[string]string{
		"FAKE_ACP_AUTH": "1", "FAKE_ACP_AUTH_APIKEY": "1", "CODEX_API_KEY": "test-key",
	}))
	if err != nil {
		t.Fatal(err)
	}
	ids = ids[:0]
	for _, m := range probe.AuthMethods {
		ids = append(ids, m.ID)
	}
	if want := []string{"fake-terminal", "fake-login", "api-key-openai", "api-key-google"}; !slices.Equal(ids, want) {
		t.Fatalf("methods with CODEX_API_KEY = %v, want %v", ids, want)
	}
}

// The device-code sign-in: authenticate parks the agent's url elicitation
// as the agent's sign-in prompt, Status shows it while the call waits, and
// the call's return clears only its own.
func TestAuthenticateDeviceCodeSignInPrompt(t *testing.T) {
	rt, in := setup(t, "hello")
	if err := in.Agent.SetEnv(map[string]string{
		"FAKE_ACP_AUTH": "1", "FAKE_ACP_AUTH_DEVICE": "1", "FAKE_ACP_AUTH_DEVICE_DELAY": "400ms",
	}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	errCh := make(chan error, 1)
	go func() { errCh <- rt.Authenticate(ctx, in.Agent, "chat-gpt-device-code") }()

	var promptURL, promptMessage string
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if st := rt.Status("fake"); st.SignInPrompt != nil {
			promptURL, promptMessage = st.SignInPrompt.URL, st.SignInPrompt.Message
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if promptURL == "" {
		t.Fatal("Status never showed the sign-in prompt")
	}
	if promptURL != "https://example.test/device" || promptMessage != "Enter code FAKE-1234" {
		t.Fatalf("prompt = %q %q", promptURL, promptMessage)
	}
	if err := <-errCh; err != nil {
		t.Fatalf("authenticate: %v", err)
	}
	if st := rt.Status("fake"); st.SignInPrompt != nil {
		t.Fatalf("prompt outlived the call: %+v", st.SignInPrompt)
	}
}

// An older Authenticate returning does not clear the prompt a newer call
// parked — each call owns its sign-in window by token.
func TestAuthenticateDeviceCodePromptOutlivesOlderCall(t *testing.T) {
	rt, in := setup(t, "hello")
	if err := in.Agent.SetEnv(map[string]string{
		"FAKE_ACP_AUTH": "1", "FAKE_ACP_AUTH_DEVICE": "1", "FAKE_ACP_AUTH_DEVICE_DELAY": "1500ms",
	}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	first := make(chan error, 1)
	go func() { first <- rt.Authenticate(ctx, in.Agent, "chat-gpt-device-code") }()
	waitSignInPrompt(t, rt)
	time.Sleep(300 * time.Millisecond)
	second := make(chan error, 1)
	go func() { second <- rt.Authenticate(ctx, in.Agent, "chat-gpt-device-code") }()

	if err := <-first; err != nil {
		t.Fatalf("first authenticate: %v", err)
	}
	// The first call returned; the second is still inside its delay. Its
	// elicitation may still be in flight, so wait for the prompt to
	// reappear — the older call's return must not have closed the window.
	waitSignInPrompt(t, rt)
	if err := <-second; err != nil {
		t.Fatalf("second authenticate: %v", err)
	}
	if st := rt.Status("fake"); st.SignInPrompt != nil {
		t.Fatalf("prompt outlived both calls: %+v", st.SignInPrompt)
	}
}

// Cancelling Authenticate still sends $/cancel_request: the agent ends the
// sign-in without writing its auth file, so the next turn is still refused.
func TestAuthenticateDeviceCodeCancel(t *testing.T) {
	rt, in := setup(t, "hello")
	if err := in.Agent.SetEnv(map[string]string{
		"FAKE_ACP_AUTH": "1", "FAKE_ACP_AUTH_DEVICE": "1", "FAKE_ACP_AUTH_DEVICE_DELAY": "300ms",
	}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	signInCtx, signInCancel := context.WithCancel(ctx)
	defer signInCancel()

	errCh := make(chan error, 1)
	go func() { errCh <- rt.Authenticate(signInCtx, in.Agent, "chat-gpt-device-code") }()
	waitSignInPrompt(t, rt)
	signInCancel()
	if err := <-errCh; err == nil {
		t.Fatal("authenticate after cancel = nil, want an error")
	}
	if st := rt.Status("fake"); st.SignInPrompt != nil {
		t.Fatalf("prompt outlived the cancelled call: %+v", st.SignInPrompt)
	}
	// Past the delay: had the cancel not reached the agent, the auth file
	// would exist by now and session/new would stop refusing.
	time.Sleep(500 * time.Millisecond)
	if err := rt.Prompt(ctx, in, (&recorder{}).handle, nil); apperror.As(err).StatusCode() != 401 {
		t.Fatalf("prompt after cancelled sign-in = %v, want still 401", err)
	}
}

// A sign-in URL that is not http(s) is never parked: the elicitation falls
// through to the ordinary path and authenticate fails.
func TestAuthenticateDeviceCodeRejectsNonHTTPPrompt(t *testing.T) {
	rt, in := setup(t, "hello")
	if err := in.Agent.SetEnv(map[string]string{
		"FAKE_ACP_AUTH": "1", "FAKE_ACP_AUTH_DEVICE": "1",
		"FAKE_ACP_AUTH_DEVICE_URL": "ftp://example.test/device",
	}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := rt.Authenticate(ctx, in.Agent, "chat-gpt-device-code"); err == nil {
		t.Fatal("authenticate with a non-http prompt = nil, want an error")
	}
	if st := rt.Status("fake"); st.SignInPrompt != nil {
		t.Fatalf("non-http prompt stored: %+v", st.SignInPrompt)
	}
}

// waitSignInPrompt polls Status until the agent's sign-in prompt appears.
func waitSignInPrompt(t *testing.T, rt *Runtime) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if rt.Status("fake").SignInPrompt != nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("Status never showed the sign-in prompt")
}
