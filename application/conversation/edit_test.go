package appconversation

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"

	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	repoprovider "github.com/jahrulnr/nusashell/infrastructure/repository/provider"
)

// Edit rewrites the target user message, drops the old assistant suffix,
// and regenerates — the room ends as [edited user, fresh assistant].
func TestEditRegeneratesFromTarget(t *testing.T) {
	app, _ := fixture(t, okHandler)
	if _, err := app.Send(t.Context(), "room", "gw1", "m1", "original", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Send(t.Context(), "room", "", "", "second", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	conv, _ := app.deps.Convs.Load(t.Context(), "room")
	target := conv.Messages()[0].ID() // first user message

	if err := app.Edit(t.Context(), "room", "", "", target, valueobject.UserInput{Text: "edited"}, nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	conv, err := app.deps.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	msgs := conv.Messages()
	if len(msgs) != 2 || msgs[0].Content() != "edited" || msgs[0].ID() != target {
		t.Fatalf("edited history wrong: %+v", msgs)
	}
	if msgs[1].Role() != enum.RoleAssistant {
		t.Fatal("edit must regenerate the assistant turn")
	}
}

// An edit re-sends the owner's words, so its browser_tab references
// resolve at edit time exactly as a send's do: a live tab stores the
// server's URL and marks live; a missing tab keeps the client's URL,
// closed, and the edit still lands. SelectTab is never called.
func TestEditResolvesBrowserTabReferences(t *testing.T) {
	app, _ := fixture(t, okHandler)
	fake := &fakeBrowserTabs{tabs: map[string][]dservice.BrowserTab{
		"room-live": twoTabs,
		"room-gone": twoTabs,
	}}
	app.UseBrowser(fake)

	for _, tc := range []struct {
		room   string
		tabID  string
		client string
		want   string
		live   bool
	}{
		{"room-live", "t2", "https://client.example", "https://server.example", true},
		{"room-gone", "t9", "https://client.example", "https://client.example", false},
	} {
		if _, err := app.Send(t.Context(), tc.room, "gw1", "m1", "original "+tc.room, nil, appjob.SendOptions{}, nil); err != nil {
			t.Fatal(err)
		}
		conv, err := app.deps.Convs.Load(t.Context(), tc.room)
		if err != nil {
			t.Fatal(err)
		}
		target := conv.Messages()[0].ID()

		text := "summarize this tab"
		ref, err := valueobject.NewReference("browser_tab", tc.tabID, "this tab", tc.client, 10, 18)
		if err != nil {
			t.Fatal(err)
		}
		if err := app.Edit(t.Context(), tc.room, "", "", target,
			valueobject.UserInput{Text: text, References: []valueobject.Reference{ref}},
			nil, appjob.SendOptions{}, nil); err != nil {
			t.Fatalf("%s: edit failed: %v", tc.room, err)
		}
		conv, err = app.deps.Convs.Load(t.Context(), tc.room)
		if err != nil {
			t.Fatal(err)
		}
		got := conv.Messages()[0].References()
		if len(got) != 1 {
			t.Fatalf("%s: stored references = %+v", tc.room, got)
		}
		if got[0].ID() != tc.tabID || got[0].URL() != tc.want || got[0].Live() != tc.live {
			t.Fatalf("%s: resolved reference id=%q url=%q live=%v, want id=%q url=%q live=%v",
				tc.room, got[0].ID(), got[0].URL(), got[0].Live(), tc.tabID, tc.want, tc.live)
		}
	}
	if fake.selects != 0 {
		t.Fatalf("SelectTab called %d times", fake.selects)
	}
}

// Empty replacement text is rejected before the job ever posts — the
// use case owns the submittable rule, same as Send.
func TestEditRejectsEmpty(t *testing.T) {
	app, _ := fixture(t, okHandler)
	for _, content := range []string{"", "   "} {
		if err := app.Edit(t.Context(), "room", "", "", "m_x", valueobject.UserInput{Text: content}, nil, appjob.SendOptions{}, nil); apperror.As(err).StatusCode() != 400 {
			t.Fatalf("empty edit %q → %v, want 400", content, err)
		}
	}
	waitWorkers(t, app, 0)
}

func TestEditRejectsNonUser(t *testing.T) {
	app, _ := fixture(t, okHandler)
	if _, err := app.Send(t.Context(), "room", "gw1", "m1", "hi", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	conv, _ := app.deps.Convs.Load(t.Context(), "room")
	assistant := conv.Messages()[1].ID()
	if err := app.Edit(t.Context(), "room", "", "", assistant, valueobject.UserInput{Text: "hijack"}, nil, appjob.SendOptions{}, nil); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("assistant edit → %v, want 400", err)
	}
	// A head reminder is a non-editable harness user line — the same
	// predicate excludes it. Rebind the workspace so the next turn's
	// head diff lands one.
	conv.SetWorkspace("/elsewhere")
	if err := app.deps.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Send(t.Context(), "room", "gw1", "m1", "again", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	conv, _ = app.deps.Convs.Load(t.Context(), "room")
	var reminder string
	for _, m := range conv.Messages() {
		if m.UserType() == enum.LLMUserTypeHarness {
			reminder = m.ID()
			break
		}
	}
	if reminder == "" {
		t.Fatal("workspace rebind left no head reminder to reject")
	}
	if err := app.Edit(t.Context(), "room", "", "", reminder, valueobject.UserInput{Text: "hijack"}, nil, appjob.SendOptions{}, nil); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("reminder edit → %v, want 400", err)
	}
}

func TestEditNotFound(t *testing.T) {
	app, _ := fixture(t, okHandler)
	if _, err := app.Send(t.Context(), "room", "gw1", "m1", "hi", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	if err := app.Edit(t.Context(), "room", "", "", "m_nope", valueobject.UserInput{Text: "x"}, nil, appjob.SendOptions{}, nil); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("missing id → %v, want 404", err)
	}
	if err := app.Edit(t.Context(), "ghost", "", "", "m_x", valueobject.UserInput{Text: "x"}, nil, appjob.SendOptions{}, nil); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("missing room → %v, want 404", err)
	}
	waitWorkers(t, app, 0)
}

// The headline edge case: the edited message lives in a sealed segment.
// The worker repromotes its era and regenerates from there.
func TestEditCompactedMessage(t *testing.T) {
	app, _ := fixture(t, okHandler)
	if _, err := app.Send(t.Context(), "room", "gw1", "m1", "old question", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	conv, _ := app.deps.Convs.Load(t.Context(), "room")
	target := conv.Messages()[0].ID()

	// Seal the first turn — the user message leaves the live tail.
	sum, _ := entity.NewMessage(enum.RoleUser, "summary of old turn")
	sum.SetUserType(enum.LLMUserTypeSystem)
	if err := app.deps.Convs.Compact(t.Context(), "room", sum, 1, conv.Messages()[1:]); err != nil {
		t.Fatal(err)
	}
	conv, _ = app.deps.Convs.Load(t.Context(), "room")
	if conv.Messages()[0].Content() == "old question" {
		t.Fatal("setup failed — target must be sealed out of the live tail")
	}

	if err := app.Edit(t.Context(), "room", "", "", target, valueobject.UserInput{Text: "new question"}, nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	conv, _ = app.deps.Convs.Load(t.Context(), "room")
	msgs := conv.Messages()
	if len(msgs) != 2 || msgs[0].ID() != target || msgs[0].Content() != "new question" {
		t.Fatalf("repromoted history wrong: %+v", msgs)
	}
	info, _ := app.deps.Convs.Info(t.Context(), "room")
	if info.SealedSegments != 0 {
		t.Fatalf("sealed era must be promoted: %+v", info)
	}
}

// A sealed target resolves keepAttachments through the stored record the
// repository will repromote — the live tail never saw the message, so the
// file selection and the screenshot tail must come from LoadAt history.
func TestEditSealedTargetKeepAttachments(t *testing.T) {
	app, _ := fixture(t, okHandler)
	if _, err := app.Send(t.Context(), "room", "gw1", "m1", "look",
		[]valueobject.Attachment{
			editTestAttachment(t, "file:///a.png"),
			editTestAttachment(t, "file:///b.png"),
			editTestAttachment(t, "file:///shot.png"),
		},
		appjob.SendOptions{
			Annotations: []valueobject.Annotation{{Marker: 1, Screenshot: true, Descriptor: valueobject.AnnotationDescriptor{Kind: enum.AnnotationPage}}},
		}, nil); err != nil {
		t.Fatal(err)
	}
	conv, _ := app.deps.Convs.Load(t.Context(), "room")
	target := conv.Messages()[0].ID()

	sum, _ := entity.NewMessage(enum.RoleUser, "summary of old turn")
	sum.SetUserType(enum.LLMUserTypeSystem)
	if err := app.deps.Convs.Compact(t.Context(), "room", sum, 1, conv.Messages()[1:]); err != nil {
		t.Fatal(err)
	}
	conv, _ = app.deps.Convs.Load(t.Context(), "room")
	if conv.Messages()[0].Content() == "look" {
		t.Fatal("setup failed — target must be sealed out of the live tail")
	}

	keep := []int{1}
	if err := app.Edit(t.Context(), "room", "", "", target,
		valueobject.UserInput{Text: "edited"}, &keep, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	want := []string{"file:///b.png", "file:///shot.png"}
	if got := attachmentURIs(t, app, "room"); !slices.Equal(got, want) {
		t.Fatalf("attachments = %v, want %v", got, want)
	}
}

// Edit preempts a live turn: the running send is canceled (408) and the
// edit runs on the truncated history.
func TestEditPreemptsRunningSend(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	var calls atomic.Int32
	app, _ := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 2 {
			<-release // hold the second response — the send stays live
		}
		okHandler(w, r)
	})
	// Seed the room so the edit has a target.
	if _, err := app.Send(t.Context(), "room", "gw1", "m1", "v1", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	conv, _ := app.deps.Convs.Load(t.Context(), "room")
	target := conv.Messages()[0].ID()

	sent := make(chan error, 1)
	go func() {
		_, err := app.Send(t.Context(), "room", "", "", "v2", nil, appjob.SendOptions{}, nil)
		sent <- err
	}()
	// The second request blocks upstream — calls==2 means the send is
	// provably holding the slot before the edit preempts it.
	deadline := time.Now().Add(2 * time.Second)
	for calls.Load() != 2 {
		if time.Now().After(deadline) {
			t.Fatal("second send did not reach the upstream")
		}
		time.Sleep(5 * time.Millisecond)
	}

	if err := app.Edit(t.Context(), "room", "", "", target, valueobject.UserInput{Text: "edited"}, nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-sent:
		if apperror.As(err).StatusCode() != 408 {
			t.Fatalf("preempted send → %v, want 408", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("preempted send never returned")
	}
	conv, _ = app.deps.Convs.Load(t.Context(), "room")
	msgs := conv.Messages()
	if len(msgs) != 2 || msgs[0].Content() != "edited" {
		t.Fatalf("post-edit history wrong: %+v", msgs)
	}
}

// Edit while a tool call is executing: the tool's ctx dies, the send
// reports 408, and the pending call is truncated away by the rewrite.
func TestEditPreemptsRunningTool(t *testing.T) {
	entered := make(chan struct{})
	tool := &blockingTool{entered: entered}
	svc := &blockingScriptSvc{}
	prov, _ := aggregate.NewProvider("gw1", "stub", "http://unused", enum.StyleCompletion)
	prov.DisableStream()
	m, _ := entity.NewModel("m1")
	prov.SetModels([]entity.Model{m})
	providers := repoprovider.NewProviderRepository(t.TempDir(), nil)
	if err := providers.Save(t.Context(), &prov); err != nil {
		t.Fatal(err)
	}
	convs := repoconversation.NewConversationRepository(t.TempDir())
	app := New(convs, providers,
		map[enum.Environment]appjob.EnvironmentDriver{enum.EnvironmentLocal: appjob.EnvironmentBundle{
			Services: map[enum.Style]dservice.TextModelService{enum.StyleCompletion: svc},
			Tools:    map[string]dservice.Tool{"blocking": tool},
		}},
		config.NewConfig(), nil, "", nil, nil, WithCredentials(testCredentials{}))
	seed, _ := aggregate.NewConversation("room")
	seed.SetTools([]valueobject.ToolSchema{tool.Schema()})
	seed.SetProviderID("gw1")
	seed.SetModelID("m1") // binding must pre-exist — Edit resolves providerID "" from it
	if err := convs.Save(t.Context(), seed); err != nil {
		t.Fatal(err)
	}

	sent := make(chan error, 1)
	go func() {
		_, err := app.Send(t.Context(), "room", "gw1", "m1", "run it", nil, appjob.SendOptions{}, nil)
		sent <- err
	}()
	<-entered // the tool call is mid-execution

	conv, _ := convs.Load(t.Context(), "room")
	target := conv.Messages()[0].ID()
	if err := app.Edit(t.Context(), "room", "", "", target, valueobject.UserInput{Text: "edited instead"}, nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-sent:
		if apperror.As(err).StatusCode() != 408 {
			t.Fatalf("preempted send → %v, want 408", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("edit did not interrupt the running tool")
	}
	conv, _ = convs.Load(t.Context(), "room")
	msgs := conv.Messages()
	if len(msgs) != 2 || msgs[0].Content() != "edited instead" || msgs[1].Content() != "done" {
		t.Fatalf("post-edit history wrong: %+v", msgs)
	}
	// The truncated suffix must not leave a pending call behind.
	for _, m := range msgs {
		for _, tc := range m.ToolCalls() {
			if tc.Output() == "" {
				t.Fatalf("orphaned pending call survived the rewrite: %+v", tc)
			}
		}
	}
}

// A turn that fails on the bound model must be retryable on another
// one: the edit carries the caller's new selection upstream, and the
// successful regenerate re-binds the room to it. Before providerID/modelID
// rode turn.edit, a retry always re-resolved the binding that failed.
func TestEditRetriesWithNewModelSelection(t *testing.T) {
	var mu sync.Mutex
	var models []string
	app, prov := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		models = append(models, body.Model)
		mu.Unlock()
		if body.Model == "m1" {
			w.WriteHeader(http.StatusPaymentRequired) // balance exhausted
			return
		}
		okHandler(w, r)
	})
	m1, _ := entity.NewModel("m1")
	m2, _ := entity.NewModel("m2")
	prov.SetModels([]entity.Model{m1, m2})
	if err := app.deps.Providers.Save(t.Context(), prov); err != nil {
		t.Fatal(err)
	}

	// m1 dies upstream — the fresh room still binds it, the failure the
	// picker-driven retry must escape.
	if _, err := app.Send(t.Context(), "room", "gw1", "m1", "hi", nil, appjob.SendOptions{}, nil); err == nil {
		t.Fatal("m1 send must fail")
	}
	conv, err := app.deps.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	target := conv.Messages()[0].ID()

	if err := app.Edit(t.Context(), "room", "gw1", "m2", target, valueobject.UserInput{Text: "hi"}, nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatalf("edit retry on m2: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(models) != 2 || models[0] != "m1" || models[1] != "m2" {
		t.Fatalf("upstream models = %v, want [m1 m2]", models)
	}
	after, err := app.deps.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	if after.ModelID() != "m2" {
		t.Fatalf("room binding = %q, want m2 after a successful retry", after.ModelID())
	}
}

// An override workspace is validated before the rewrite but bound
// after it: a sealed target swaps in a fresh aggregate, and a workspace
// set on the old handle would be lost with it. The regenerated room
// must carry the override.
func TestEditSealedTargetBindsOverrideWorkspace(t *testing.T) {
	prov, _ := aggregate.NewProvider("gw1", "stub", "http://unused", enum.StyleCompletion)
	m, _ := entity.NewModel("m1")
	prov.SetModels([]entity.Model{m})
	providers := repoprovider.NewProviderRepository(t.TempDir(), nil)
	if err := providers.Save(t.Context(), &prov); err != nil {
		t.Fatal(err)
	}
	convs := repoconversation.NewConversationRepository(t.TempDir())
	app := New(convs, providers,
		map[enum.Environment]appjob.EnvironmentDriver{enum.EnvironmentLocal: appjob.EnvironmentBundle{
			WorkspaceStore: virtualWorkspace{},
			Services:       map[enum.Style]dservice.TextModelService{enum.StyleCompletion: environmentService{label: "local"}},
			Tools:          map[string]dservice.Tool{"echo": environmentTool{label: "local"}},
		}},
		config.NewConfig(), nil, "", nil, nil, WithCredentials(testCredentials{}))
	t.Cleanup(func() { _ = app.Shutdown(context.Background()) })

	if _, err := app.Send(t.Context(), "room", "gw1", "m1", "old question", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	conv, err := convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	target := conv.Messages()[0].ID()

	// Seal the first turn — the edit repromotes and reloads the aggregate.
	sum, _ := entity.NewMessage(enum.RoleUser, "summary of old turn")
	sum.SetUserType(enum.LLMUserTypeSystem)
	if err := convs.Compact(t.Context(), "room", sum, 1, conv.Messages()[1:]); err != nil {
		t.Fatal(err)
	}

	err = app.Edit(t.Context(), "room", "", "", target, valueobject.UserInput{Text: "moved"}, nil,
		appjob.SendOptions{Workspace: "/remote/project"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	after, err := convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	if after.Workspace() != "/remote/project" {
		t.Fatalf("sealed-target edit dropped the workspace override: %q", after.Workspace())
	}
}

// An override that fails keeps the old binding — the same
// re-bind-only-on-success rule Send already follows.
func TestEditFailedOverrideKeepsBinding(t *testing.T) {
	app, prov := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Model == "m2" {
			w.WriteHeader(http.StatusPaymentRequired) // definitive failure, no retry
			return
		}
		okHandler(w, r)
	})
	m1, _ := entity.NewModel("m1")
	m2, _ := entity.NewModel("m2")
	prov.SetModels([]entity.Model{m1, m2})
	if err := app.deps.Providers.Save(t.Context(), prov); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Send(t.Context(), "room", "gw1", "m1", "hi", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	conv, err := app.deps.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	target := conv.Messages()[0].ID()
	if err := app.Edit(t.Context(), "room", "gw1", "m2", target, valueobject.UserInput{Text: "hi"}, nil, appjob.SendOptions{}, nil); err == nil {
		t.Fatal("edit on failing m2 must fail")
	}
	after, err := app.deps.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	if after.ModelID() != "m1" {
		t.Fatalf("failed override re-bound the room: %q", after.ModelID())
	}
}

// blockingTool blocks in Execute until its ctx dies — a stuck tool.
type blockingTool struct{ entered chan struct{} }

func (b *blockingTool) Schema() valueobject.ToolSchema {
	s, _ := valueobject.NewToolSchema("blocking", "blocks forever", nil, true, enum.ToolPermissionAgent)
	return s
}

func (b *blockingTool) Execute(ctx context.Context, _ entity.ToolCall, _ dservice.ToolEmitter) (dservice.ToolResult, error) {
	close(b.entered)
	<-ctx.Done()
	return dservice.ToolResult{}, ctx.Err()
}

// blockingScriptSvc scripts a stuck tool: first call demands the
// "blocking" tool, any later call (the post-edit resend) answers "done".
type blockingScriptSvc struct{ calls atomic.Int32 }

func (s *blockingScriptSvc) Send(_ context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ string, _ string, _ entity.Model, _ event.TurnEventHandler) error {
	var m entity.Message
	if s.calls.Add(1) == 1 {
		m, _ = entity.NewMessage(enum.RoleAssistant, "need a tool")
		tc, err := entity.NewToolCall("call_1", "blocking", "{}", enum.TooltypeOrigin)
		if err != nil {
			return err
		}
		m.AddToolCall(tc)
		m.SetFinishReason(enum.FinishReasonToolCalls)
	} else {
		m, _ = entity.NewMessage(enum.RoleAssistant, "done")
		m.SetFinishReason(enum.FinishReasonStop)
	}
	conv.Append(m)
	return nil
}

// The driver is resolved before any persistent rewrite: an edit in a room
// whose environment is unavailable must fail without touching history.
func TestEditResolvesEnvironmentBeforeRewrite(t *testing.T) {
	prov, _ := aggregate.NewProvider("gw1", "stub", "http://unused", enum.StyleCompletion)
	m, _ := entity.NewModel("m1")
	prov.SetModels([]entity.Model{m})
	providers := repoprovider.NewProviderRepository(t.TempDir(), nil)
	if err := providers.Save(t.Context(), &prov); err != nil {
		t.Fatal(err)
	}
	convs := repoconversation.NewConversationRepository(t.TempDir())
	seed, err := aggregate.NewConversation("room")
	if err != nil {
		t.Fatal(err)
	}
	seed.SetProviderID("gw1")
	seed.SetModelID("m1")
	if err := convs.Save(t.Context(), seed); err != nil {
		t.Fatal(err)
	}
	user, _ := entity.NewMessage(enum.RoleUser, "original")
	if _, err := convs.AppendMessage(t.Context(), "room", user); err != nil {
		t.Fatal(err)
	}
	assistant, _ := entity.NewMessage(enum.RoleAssistant, "reply")
	if _, err := convs.AppendMessage(t.Context(), "room", assistant); err != nil {
		t.Fatal(err)
	}

	app := New(convs, providers, map[enum.Environment]appjob.EnvironmentDriver{}, config.NewConfig(), nil, "", nil, nil, WithCredentials(testCredentials{}))
	t.Cleanup(func() { _ = app.Shutdown(context.Background()) })

	if err := app.Edit(t.Context(), "room", "", "", user.ID(), valueobject.UserInput{Text: "edited"}, nil, appjob.SendOptions{}, nil); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("edit with unavailable environment => %v, want 400", err)
	}

	after, err := convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	msgs := after.Messages()
	if len(msgs) != 2 || msgs[0].Content() != "original" || msgs[1].Content() != "reply" {
		t.Fatalf("failed edit mutated history: %+v", msgs)
	}
}

// editTestAttachment builds one stored file reference — the shape
// turninput.Resolve writes for an upload or an annotation screenshot.
func editTestAttachment(t *testing.T, uri string) valueobject.Attachment {
	t.Helper()
	a, err := valueobject.NewAttachment(uri, "image/png")
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// seedAttachmentRoom sends the message an edit rewrites: two file
// attachments, one annotation screenshot at the tail, and a recording —
// the stored shape turninput.Resolve produces.
func seedAttachmentRoom(t *testing.T, app *ConversationApp, room string) string {
	t.Helper()
	if _, err := app.Send(t.Context(), room, "gw1", "m1", "look at these",
		[]valueobject.Attachment{
			editTestAttachment(t, "file:///a.png"),
			editTestAttachment(t, "file:///b.png"),
			editTestAttachment(t, "file:///shot.png"),
		},
		appjob.SendOptions{
			Annotations: []valueobject.Annotation{{Marker: 1, Screenshot: true, Descriptor: valueobject.AnnotationDescriptor{Kind: enum.AnnotationPage}}},
			Recording:   &valueobject.RecordingRef{ID: "rec_1", Status: "stopped"},
		}, nil); err != nil {
		t.Fatal(err)
	}
	conv, err := app.deps.Convs.Load(t.Context(), room)
	if err != nil {
		t.Fatal(err)
	}
	return conv.Messages()[0].ID()
}

func attachmentURIs(t *testing.T, app *ConversationApp, room string) []string {
	t.Helper()
	conv, err := app.deps.Convs.Load(t.Context(), room)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, a := range conv.Messages()[0].Attachments() {
		out = append(out, a.URI())
	}
	return out
}

// An edit replaces the message's whole body: the kept file attachments
// in stored order, then the new uploads, then the annotation screenshots
// — which stay with the message exactly as stored, marks and recording
// included. keepAttachments absent keeps every file.
func TestEditReplacesBodyKeepsScreenshotTail(t *testing.T) {
	app, _ := fixture(t, okHandler)
	target := seedAttachmentRoom(t, app, "room")

	keep := []int{0}
	ref, err := valueobject.NewReference("file", "/p/cache.go", "cache.go", "", 4, 12)
	if err != nil {
		t.Fatal(err)
	}
	if err := app.Edit(t.Context(), "room", "", "", target,
		valueobject.UserInput{
			Text:        "see cache.go now",
			References:  []valueobject.Reference{ref},
			Attachments: []valueobject.Attachment{editTestAttachment(t, "file:///up.png")},
		},
		&keep, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	want := []string{"file:///a.png", "file:///up.png", "file:///shot.png"}
	if got := attachmentURIs(t, app, "room"); !slices.Equal(got, want) {
		t.Fatalf("attachments = %v, want %v", got, want)
	}
	conv, _ := app.deps.Convs.Load(t.Context(), "room")
	m := conv.Messages()[0]
	if len(m.Annotations()) != 1 || !m.Annotations()[0].Screenshot {
		t.Fatalf("annotations changed: %+v", m.Annotations())
	}
	if m.Recording() == nil || m.Recording().ID != "rec_1" {
		t.Fatalf("recording changed: %+v", m.Recording())
	}
	if len(m.References()) != 1 || m.References()[0].ID() != "/p/cache.go" {
		t.Fatalf("references = %+v", m.References())
	}
}

// keepAttachments absent keeps every file, [] drops them all, and an
// index past the file count — including one that would name the
// screenshot tail — fails the turn with the contract's 400.
func TestEditKeepAttachmentsVariants(t *testing.T) {
	cases := []struct {
		name    string
		keep    *[]int
		want    []string
		wantErr string
	}{
		{"absent keeps all files", nil, []string{"file:///a.png", "file:///b.png", "file:///shot.png"}, ""},
		{"empty drops all files", &[]int{}, []string{"file:///shot.png"}, ""},
		{"one index keeps one file", &[]int{1}, []string{"file:///b.png", "file:///shot.png"}, ""},
		{"screenshot tail is not selectable", &[]int{2}, nil, "payload.keepAttachments names a file the message does not hold"},
		{"out of range", &[]int{7}, nil, "payload.keepAttachments names a file the message does not hold"},
		{"negative", &[]int{-1}, nil, "payload.keepAttachments names a file the message does not hold"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app, _ := fixture(t, okHandler)
			target := seedAttachmentRoom(t, app, "room")
			err := app.Edit(t.Context(), "room", "", "", target,
				valueobject.UserInput{Text: "edited"}, tc.keep, appjob.SendOptions{}, nil)
			if tc.wantErr != "" {
				if err == nil || err.Error() != tc.wantErr {
					t.Fatalf("edit = %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := attachmentURIs(t, app, "room"); !slices.Equal(got, tc.want) {
				t.Fatalf("attachments = %v, want %v", got, tc.want)
			}
		})
	}
}
