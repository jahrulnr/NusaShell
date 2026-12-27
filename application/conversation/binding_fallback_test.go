package appconversation

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoagent "github.com/jahrulnr/nusashell/infrastructure/repository/agent"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	repoprovider "github.com/jahrulnr/nusashell/infrastructure/repository/provider"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
	coretext "github.com/jahrulnr/nusashell/infrastructure/service/core/text"
	textcompletion "github.com/jahrulnr/nusashell/infrastructure/service/core/text/completion"
)

func providerFixture(t *testing.T, id, model, answer string) (*aggregate.Provider, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": answer}, "finish_reason": "stop"}},
			"usage":   map[string]any{"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2},
		})
	}))
	t.Cleanup(srv.Close)
	prov, err := aggregate.NewProvider(id, "stub", srv.URL, enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	prov.SetCredential(valueobject.NewAPIKeyCredential("sk-test"))
	prov.DisableStream()
	m, _ := entity.NewModel(model)
	prov.SetModels([]entity.Model{m})
	return &prov, srv
}

func fallbackFixture(t *testing.T, role config.ModelRole) (*ConversationApp, drepo.Provider, *aggregate.Provider, *aggregate.Provider) {
	t.Helper()
	return fallbackFixtureRoles(t, role, role)
}

func fallbackFixtureRoles(t *testing.T, threadsRole, chatRole config.ModelRole, opts ...Option) (*ConversationApp, drepo.Provider, *aggregate.Provider, *aggregate.Provider) {
	t.Helper()
	oldProv, _ := providerFixture(t, "gw-old", "m-old", "original-pong")
	fallbackProv, _ := providerFixture(t, "gw-fallback", "m-fallback", "fallback-pong")
	secrets, err := reposecret.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { secrets.Close() })
	providers := repoprovider.NewProviderRepository(t.TempDir(), secrets)
	for _, prov := range []*aggregate.Provider{oldProv, fallbackProv} {
		if err := providers.Save(t.Context(), prov); err != nil {
			t.Fatal(err)
		}
	}
	cfg := config.NewConfig()
	cfg.Models.Threads = threadsRole
	cfg.Models.Chat = chatRole
	app := New(
		repoconversation.NewConversationRepository(t.TempDir()), providers,
		map[enum.Environment]appjob.EnvironmentDriver{enum.EnvironmentLocal: appjob.EnvironmentBundle{
			WorkspaceStore: repoworkspace.NewLocal(),
			Services:       map[enum.Style]dservice.TextModelService{enum.StyleCompletion: textcompletion.New(coretext.Options{})},
		}},
		cfg, nil, "", nil, nil, append([]Option{WithCredentials(testCredentials{})}, opts...)...,
	)
	t.Cleanup(func() { _ = app.Shutdown(context.Background()) })
	return app, providers, oldProv, fallbackProv
}

func fallbackNotices(msgs []entity.Message) []entity.Message {
	var out []entity.Message
	for _, msg := range msgs {
		if _, ok := msg.BindingFallback(); ok {
			out = append(out, msg)
		}
	}
	return out
}

func sendPlain(t *testing.T, app *ConversationApp, room, text string, origin valueobject.TurnOrigin) error {
	opts := appjob.SendOptions{Origin: origin}
	if origin.Kind == enum.TurnOriginAutomation {
		d := valueobject.NewAutomationDispatch("au_1", origin.Name)
		opts.Dispatch = &d
		opts.AutomationWorkspace = t.TempDir()
	}
	_, err := app.Send(context.Background(), room, "", "", text, nil, opts, nil)
	return err
}

func TestFallbackAfterProviderDeleteRunsRoleKeepsBindingAndWritesOneNotice(t *testing.T) {
	role := config.ModelRole{Provider: "gw-fallback", Model: "m-fallback"}
	app, providers, _, _ := fallbackFixture(t, role)
	ctx := context.Background()
	if _, err := app.Send(ctx, "fallback-room", "gw-old", "m-old", "first", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	before, err := app.Info(ctx, "fallback-room")
	if err != nil || before.BindingStatus != enum.BindingOK {
		t.Fatalf("healthy detail status = %s err=%v", before.BindingStatus, err)
	}
	if err := providers.Delete(ctx, "gw-old"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Send(ctx, "fallback-room", "gw-old", "m-old", "second", nil, appjob.SendOptions{Origin: valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}}, nil); err != nil {
		t.Fatalf("interactive send did not fall back: %v", err)
	}
	msgs, err := app.History(ctx, "fallback-room", 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	notices := fallbackNotices(msgs)
	if len(notices) != 1 {
		t.Fatalf("fallback notices = %d, want 1; messages=%v", len(notices), msgs)
	}
	if err := sendPlain(t, app, "fallback-room", "third", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}); err != nil {
		t.Fatalf("repeated interactive send did not fall back: %v", err)
	}
	msgs, err = app.History(ctx, "fallback-room", 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	notices = fallbackNotices(msgs)
	if len(notices) != 2 {
		t.Fatalf("repeated fallback notices = %d, want one per turn", len(notices))
	}
	notice := notices[0]
	if notice.Role() != enum.RoleUser || notice.UserType() != enum.LLMUserTypeSystem || notice.Editable() {
		t.Fatalf("notice shape role/usertype/editable = %s/%s/%v", notice.Role(), notice.UserType(), notice.Editable())
	}
	record, ok := notice.BindingFallback()
	if !ok || record.Reason != enum.BindingMissingProvider || record.Role != "threads" || record.From.ProviderID != "gw-old" || record.From.ModelID != "m-old" || record.To.ProviderID != "gw-fallback" || record.To.ModelID != "m-fallback" {
		t.Fatalf("notice record = %+v ok=%v", record, ok)
	}
	if !strings.Contains(notice.Content(), "gw-fallback/m-fallback") || !strings.Contains(notice.Content(), "gw-old/m-old") {
		t.Fatalf("notice content = %q", notice.Content())
	}
	noticeAt, assistantAt := -1, -1
	for i, msg := range msgs {
		if msg.ID() == notice.ID() {
			noticeAt = i
		}
		if msg.Role() == enum.RoleAssistant {
			assistantAt = i
		}
	}
	if noticeAt < 0 || assistantAt < 0 || noticeAt > assistantAt || msgs[assistantAt].Content() != "fallback-pong" {
		t.Fatalf("notice/assistant order or answer wrong: noticeAt=%d assistantAt=%d msgs=%v", noticeAt, assistantAt, msgs)
	}
	info, err := app.Info(ctx, "fallback-room")
	if err != nil {
		t.Fatal(err)
	}
	if info.ProviderID != "gw-old" || info.ModelID != "m-old" || info.BindingStatus != enum.BindingMissingProvider {
		t.Fatalf("stored binding/status after fallback = %s/%s %s", info.ProviderID, info.ModelID, info.BindingStatus)
	}
	if info.BindingFallback == nil || info.BindingFallback.Role != "threads" || info.BindingFallback.ProviderID != "gw-fallback" || info.BindingFallback.ModelID != "m-fallback" {
		t.Fatalf("detail preview = %+v", info.BindingFallback)
	}
	rows, err := app.List(ctx)
	if err != nil || len(rows) != 1 {
		t.Fatalf("list err=%v rows=%v", err, rows)
	}
	if rows[0].BindingStatus != enum.BindingMissingProvider || rows[0].BindingFallback == nil || rows[0].BindingFallback.Role != "threads" {
		t.Fatalf("list health = %s preview=%+v", rows[0].BindingStatus, rows[0].BindingFallback)
	}
	if info.Title == notice.Content() {
		t.Fatal("fallback notice became the room title")
	}
}

func TestFallbackAfterModelLeavesCatalogUsesSameRole(t *testing.T) {
	role := config.ModelRole{Provider: "gw-fallback", Model: "m-fallback"}
	app, providers, oldProv, _ := fallbackFixture(t, role)
	ctx := context.Background()
	if _, err := app.Send(ctx, "model-room", "gw-old", "m-old", "first", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	other, _ := entity.NewModel("m-other")
	oldProv.SetModels([]entity.Model{other})
	if err := providers.Save(ctx, oldProv); err != nil {
		t.Fatal(err)
	}
	if err := sendPlain(t, app, "model-room", "second", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}); err != nil {
		t.Fatalf("missing model did not fall back: %v", err)
	}
	msgs, _ := app.History(ctx, "model-room", 0, 100)
	notices := fallbackNotices(msgs)
	if len(notices) != 1 {
		t.Fatalf("notices = %d, want 1", len(notices))
	}
	record, _ := notices[0].BindingFallback()
	if record.Reason != enum.BindingMissingModel || record.From.ProviderID != "gw-old" || record.From.ModelID != "m-old" {
		t.Fatalf("record = %+v", record)
	}
	info, _ := app.Info(ctx, "model-room")
	if info.BindingStatus != enum.BindingMissingModel || info.ProviderID != "gw-old" || info.ModelID != "m-old" {
		t.Fatalf("info = %+v", info)
	}
	rows, err := app.List(ctx)
	if err != nil || len(rows) != 1 || rows[0].BindingStatus != enum.BindingMissingModel {
		t.Fatalf("list err=%v rows=%+v", err, rows)
	}
}

func TestBindingFallbackRefusalsReturnOriginalFailure(t *testing.T) {
	for _, tc := range []struct {
		name   string
		role   config.ModelRole
		origin valueobject.TurnOrigin
	}{
		{"role unassigned", config.ModelRole{}, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}},
		{"fallback also missing", config.ModelRole{Provider: "gw-missing", Model: "m-missing"}, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}},
		{"automation hard fails", config.ModelRole{Provider: "gw-fallback", Model: "m-fallback"}, valueobject.TurnOrigin{Kind: enum.TurnOriginAutomation, Name: "nightly"}},
		{"boss event hard fails", config.ModelRole{Provider: "gw-fallback", Model: "m-fallback"}, valueobject.TurnOrigin{Kind: enum.TurnOriginEvent, Name: "heartbeat"}},
		{"agent role is not a provider fallback", config.ModelRole{Agent: "fake"}, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}},
		{"fusion role is not a provider fallback", config.ModelRole{Fusion: "pair"}, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, providers, _, _ := fallbackFixture(t, tc.role)
			ctx := context.Background()
			if _, err := app.Send(ctx, "room", "gw-old", "m-old", "first", nil, appjob.SendOptions{}, nil); err != nil {
				t.Fatal(err)
			}
			if err := providers.Delete(ctx, "gw-old"); err != nil {
				t.Fatal(err)
			}
			err := sendPlain(t, app, "room", "second", tc.origin)
			if apperror.As(err).StatusCode() != 404 || !strings.Contains(err.Error(), "provider gw-old not found") {
				t.Fatalf("err = %v, want original dangling-provider 404", err)
			}
			msgs, _ := app.History(ctx, "room", 0, 100)
			if len(fallbackNotices(msgs)) != 0 {
				t.Fatalf("refused path wrote a fallback notice: %v", msgs)
			}
		})
	}
}

func TestDifferentExplicitOverrideDoesNotFallBack(t *testing.T) {
	role := config.ModelRole{Provider: "gw-fallback", Model: "m-fallback"}
	app, providers, _, _ := fallbackFixture(t, role)
	ctx := context.Background()
	if _, err := app.Send(ctx, "room", "gw-old", "m-old", "first", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	if err := providers.Delete(ctx, "gw-old"); err != nil {
		t.Fatal(err)
	}
	_, err := app.Send(ctx, "room", "gw-other", "m-other", "second", nil, appjob.SendOptions{Origin: valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}}, nil)
	if apperror.As(err).StatusCode() != 404 || !strings.Contains(err.Error(), "provider gw-other not found") {
		t.Fatalf("err = %v, want the explicit override's own 404", err)
	}
	msgs, _ := app.History(ctx, "room", 0, 100)
	if len(fallbackNotices(msgs)) != 0 {
		t.Fatal("an explicit different override used the room fallback")
	}
}

// openContacts stands in for the contact use case a channel turn
// re-resolves through: every asserted sender admits with the owner's
// unrestricted rules, so the turn under test runs exactly as an owner
// DM would.
type openContacts struct{}

func (openContacts) AuthorizeTurn(context.Context, valueobject.ChatSource) (aggregate.Admission, error) {
	p, _ := aggregate.BuiltinAccessPolicy(valueobject.ContactPolicyOwner)
	return aggregate.Admission{Admit: true, Reason: aggregate.AdmitContact, Access: p.Rules()}, nil
}

func (openContacts) ClaimTurn(context.Context, valueobject.ChatSource, aggregate.Admission) error {
	return nil
}

func (openContacts) SpeakerBriefs(context.Context, []valueobject.ContactIdentity) (map[string]valueobject.SpeakerNote, error) {
	return map[string]valueobject.SpeakerNote{}, nil
}

func TestChannelOriginUsesChatRole(t *testing.T) {
	role := config.ModelRole{Provider: "gw-fallback", Model: "m-fallback"}
	app2, providers2, _, _ := fallbackFixtureRoles(t, config.ModelRole{}, role, WithContacts(openContacts{}))
	ctx := context.Background()
	if _, err := app2.Send(ctx, "chan", "gw-old", "m-old", "first", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	if err := providers2.Delete(ctx, "gw-old"); err != nil {
		t.Fatal(err)
	}
	if err := sendPlain(t, app2, "chan", "second", valueobject.TurnOrigin{Kind: enum.TurnOriginChannel, Name: "telegram"}); err != nil {
		t.Fatalf("channel send did not fall back: %v", err)
	}
	msgs, _ := app2.History(ctx, "chan", 0, 100)
	notices := fallbackNotices(msgs)
	if len(notices) != 1 {
		t.Fatalf("notices = %d", len(notices))
	}
	record, _ := notices[0].BindingFallback()
	if record.Role != "chat" {
		t.Fatalf("channel fallback role = %q, want chat", record.Role)
	}
}

type testChannelLinks struct {
	links []aggregate.ChannelLink
	// listCalls and byConvCalls count the store's reads, so a test can prove
	// a projection takes one per surface, never one per room.
	listCalls   *int
	byConvCalls *int
}

func (f testChannelLinks) Find(context.Context, valueobject.ChatRef) (*aggregate.ChannelLink, error) {
	return nil, apperror.NewNotFoundError("channel link", nil)
}
func (f testChannelLinks) Save(context.Context, aggregate.ChannelLink) error { return nil }
func (f testChannelLinks) List(context.Context) ([]aggregate.ChannelLink, error) {
	if f.listCalls != nil {
		*f.listCalls++
	}
	return append([]aggregate.ChannelLink(nil), f.links...), nil
}
func (f testChannelLinks) ListByConversation(_ context.Context, convID string) ([]aggregate.ChannelLink, error) {
	if f.byConvCalls != nil {
		*f.byConvCalls++
	}
	var out []aggregate.ChannelLink
	for _, link := range f.links {
		if link.ConversationID() == convID {
			out = append(out, link)
		}
	}
	return out, nil
}
func (f testChannelLinks) Delete(context.Context, valueobject.ChatRef) error  { return nil }
func (f testChannelLinks) DeleteByConversation(context.Context, string) error { return nil }

func TestChannelLinkedRoomPreviewIsOmitted(t *testing.T) {
	role := config.ModelRole{Provider: "gw-fallback", Model: "m-fallback"}
	chatRef, err := valueobject.NewChatRef("telegram", "42", "")
	if err != nil {
		t.Fatal(err)
	}
	link, err := aggregate.NewChannelLink(chatRef, "chan-preview", "Chat", false, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	app, providers, _, _ := fallbackFixtureRoles(t, config.ModelRole{}, role, WithChannelLinks(testChannelLinks{links: []aggregate.ChannelLink{link}}))
	ctx := context.Background()
	if _, err := app.Send(ctx, "chan-preview", "gw-old", "m-old", "first", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	if err := providers.Delete(ctx, "gw-old"); err != nil {
		t.Fatal(err)
	}
	info, err := app.Info(ctx, "chan-preview")
	if err != nil {
		t.Fatal(err)
	}
	if info.BindingStatus != enum.BindingMissingProvider {
		t.Fatalf("bindingStatus = %q, want missing_provider", info.BindingStatus)
	}
	if info.BindingFallback != nil {
		t.Fatalf("channel-linked preview = %+v, want omitted", info.BindingFallback)
	}
}

func agentFixtureWithRepo(t *testing.T, cfg config.Config) (*ConversationApp, *scriptedAgent, drepo.Agent) {
	t.Helper()
	secrets, err := reposecret.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { secrets.Close() })
	providers := repoprovider.NewProviderRepository(t.TempDir(), secrets)
	agents := repoagent.New(t.TempDir(), secrets)
	a, _ := aggregate.NewAgent("fake", "Fake", "fake-acp", nil, enum.ApprovalPolicyAutoAll)
	if err := agents.Save(t.Context(), &a); err != nil {
		t.Fatal(err)
	}
	rt := &scriptedAgent{}
	app := New(
		repoconversation.NewConversationRepository(t.TempDir()), providers,
		map[enum.Environment]appjob.EnvironmentDriver{enum.EnvironmentLocal: appjob.EnvironmentBundle{DefaultRoot: t.TempDir()}},
		cfg, nil, "", nil, nil, WithAgents(agents, agents, rt), WithCredentials(testCredentials{}),
	)
	t.Cleanup(func() { _ = app.Shutdown(context.Background()) })
	return app, rt, agents
}

func TestMissingAgentHardFailsWithoutProviderFallback(t *testing.T) {
	cfg := config.NewConfig()
	cfg.Models.Threads = config.ModelRole{Provider: "gw-fallback", Model: "m-fallback"}
	app, rt, agents := agentFixtureWithRepo(t, cfg)
	ctx := context.Background()
	if _, err := app.Send(ctx, "agent-room", "", "", "first", nil, appjob.SendOptions{Agent: "fake"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := agents.Delete(ctx, "fake"); err != nil {
		t.Fatal(err)
	}
	err := sendPlain(t, app, "agent-room", "second", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb})
	if apperror.As(err).StatusCode() != 400 || !strings.Contains(err.Error(), "conversation agent unavailable") {
		t.Fatalf("err = %v, want original agent-unavailable 400", err)
	}
	if len(rt.Prompts()) != 1 {
		t.Fatalf("missing agent reached runtime %d times", len(rt.Prompts()))
	}
	msgs, _ := app.History(ctx, "agent-room", 0, 100)
	if len(fallbackNotices(msgs)) != 0 {
		t.Fatal("agent loss wrote a provider fallback notice")
	}
	info, err := app.Info(ctx, "agent-room")
	if err != nil {
		t.Fatal(err)
	}
	if info.BindingStatus != enum.BindingMissingAgent || info.BindingFallback != nil {
		t.Fatalf("agent health = %s preview=%+v", info.BindingStatus, info.BindingFallback)
	}
	rows, _ := app.List(ctx)
	if len(rows) != 1 || rows[0].BindingStatus != enum.BindingMissingAgent {
		t.Fatalf("list agent health rows=%+v", rows)
	}
}
