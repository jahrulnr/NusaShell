package appchannel

// Ticket #187 end-to-end evidence: a channel turn runs the real guard —
// appguard.App over the real coredecision.Service against an httptest
// Decisions stub — inside the real appjob.Send, and the channel delivers
// (or withholds) the exact reply the turn produced. The chat model is a
// scripted TextModelService and the channel a fakeChannel; nothing here
// touches a real chat or provider.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	appguard "github.com/jahrulnr/nusashell/application/guard"
	appjob "github.com/jahrulnr/nusashell/application/job"
	appprovider "github.com/jahrulnr/nusashell/application/provider"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repochannel "github.com/jahrulnr/nusashell/infrastructure/repository/channel"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	repoguard "github.com/jahrulnr/nusashell/infrastructure/repository/guard"
	repoproject "github.com/jahrulnr/nusashell/infrastructure/repository/project"
	repoprovider "github.com/jahrulnr/nusashell/infrastructure/repository/provider"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	repoupload "github.com/jahrulnr/nusashell/infrastructure/repository/upload"
	coredecision "github.com/jahrulnr/nusashell/infrastructure/service/core/decision"
	coremedia "github.com/jahrulnr/nusashell/infrastructure/service/core/media"
	toolsummary "github.com/jahrulnr/nusashell/infrastructure/service/tool/summary"
	"github.com/jahrulnr/nusashell/migration"
)

// decisionsStub is the System One endpoint the guard's decision model
// calls: it answers each checkpoint's choice question from script and
// records every request so the test can prove which checkpoints ran and
// with what subject.
type decisionsStub struct {
	mu       sync.Mutex
	requests []stubRequest
	script   func(checkpoint, subject string) stubAnswer
}

type stubRequest struct {
	checkpoint string
	subject    string
	model      string
}

// stubAnswer is one canned choice answer. A nil Confidence with nil
// Probs sends neither field, so the service reports no confidence at
// all; Probs alone lets the service fall back to the pick's probability.
type stubAnswer struct {
	choice     string
	confidence *float64
	probs      map[string]float64
}

func (s *decisionsStub) handler(t *testing.T) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/systemone" {
			http.Error(w, "unexpected path "+r.URL.Path, http.StatusNotFound)
			return
		}
		var req struct {
			Model string `json:"model"`
			State []struct {
				Role    enum.Role `json:"role"`
				Content string    `json:"content"`
			} `json:"state"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		// The checkpoint record is the JSON document in the trajectory's
		// last user message — the system message carries the policy.
		var checkpoint, subject string
		for _, v := range slices.Backward(req.State) {
			if v.Role != enum.RoleUser {
				continue
			}
			var record map[string]string
			if err := json.Unmarshal([]byte(v.Content), &record); err == nil {
				checkpoint, subject = record["checkpoint"], record["subject"]
			}
			break
		}
		s.mu.Lock()
		s.requests = append(s.requests, stubRequest{checkpoint: checkpoint, subject: subject, model: req.Model})
		s.mu.Unlock()
		a := s.script(checkpoint, subject)
		answer := map[string]any{"type": "choice", "choice": a.choice}
		if a.confidence != nil {
			answer["confidence"] = *a.confidence
		}
		if a.probs != nil {
			answer["probabilities"] = a.probs
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model":   "decide-1",
			"answers": map[string]any{"answer": answer},
			"usage":   map[string]any{"input_tokens": 120, "output_tokens": 0, "cost": 0.0001},
		})
	})
}

func (s *decisionsStub) seen() []stubRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]stubRequest{}, s.requests...)
}

// scriptSvc is the chat model: one canned assistant reply per provider
// call, in order, each recorded with the history it was handed.
type scriptSvc struct {
	mu    sync.Mutex
	steps []string
	calls int
	seen  []string
}

var _ dservice.TextModelService = (*scriptSvc)(nil)

func (s *scriptSvc) Send(_ context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ string, _ string, _ entity.Model, _ event.TurnEventHandler) (entity.TextReply, error) {
	var tr entity.TextReply
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	var b strings.Builder
	for _, m := range conv.Messages() {
		b.WriteString(m.Content())
		b.WriteString("\n")
	}
	s.seen = append(s.seen, b.String())
	if s.calls > len(s.steps) {
		return tr, fmt.Errorf("unscripted provider call %d", s.calls)
	}
	m, err := entity.NewMessage(enum.RoleAssistant, s.steps[s.calls-1])
	if err != nil {
		return tr, err
	}
	m.SetFinishReason(enum.FinishReasonStop)
	tr.Message = &m
	return tr, nil
}

// jobRunner is the channel.Runner the WebSocket hub plays in production,
// reduced to what this fixture needs: it runs the real appjob.Send
// synchronously and hands the channel the turn's ChannelReply fact.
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

type jobRunner struct {
	deps appjob.Deps
	mu   sync.Mutex
	// convID and reply are the last turn's room and channel fact.
	convID string
	reply  *valueobject.ChannelTurnFact
}

var _ Runner = (*jobRunner)(nil)

func (r *jobRunner) Run(ctx context.Context, convID, providerID, modelID, content string, attachments []valueobject.Attachment, opts appjob.SendOptions, observe event.TurnEventHandler) (string, appconversation.SendResult, error) {
	if convID == "" {
		conv, err := aggregate.NewConversation("")
		if err != nil {
			return "", appconversation.SendResult{}, err
		}
		convID = conv.ID()
	}
	j := &appjob.Send{
		Deps: r.deps, Ctx: ctx, Receipt: appjob.NewPersistenceReceipt(),
		ProviderID: providerID, ModelID: modelID, Message: content,
		Attachments: attachments, Opts: opts, OnEvent: observe,
	}
	j.Result = make(chan error, 1)
	j.Bind(convID, nil)
	err := j.Execute(ctx)
	result := appconversation.SendResult{
		ConversationID:       convID,
		UserMessagePersisted: j.Receipt.UserMessagePersisted(),
		ChannelReply:         j.ChannelReply,
	}
	r.mu.Lock()
	r.convID, r.reply = convID, j.ChannelReply
	r.mu.Unlock()
	return convID, result, err
}

func (r *jobRunner) Steer(string, valueobject.UserInput) (bool, error) { return false, nil }
func (r *jobRunner) Cancel(string) bool                                { return false }
func (r *jobRunner) Busy(string) bool                                  { return false }

// e2eContacts is the job side's contact port: every channel turn is
// admitted as the trusted contact Ana, whose rules turn all three
// checkpoints on — the built-ins start off (#127), and this suite
// exercises the guard itself.
type e2eContacts struct {
	adm aggregate.Admission
}

var _ appjob.ContactAccess = (*e2eContacts)(nil)

func (c *e2eContacts) AuthorizeTurn(context.Context, valueobject.ChatSource) (aggregate.Admission, error) {
	return c.adm, nil
}
func (c *e2eContacts) ClaimTurn(context.Context, valueobject.ChatSource, aggregate.Admission) error {
	return nil
}
func (c *e2eContacts) SpeakerBriefs(context.Context, []valueobject.ContactIdentity) (map[string]valueobject.SpeakerNote, error) {
	return nil, nil
}

// guardE2E is the assembled fixture: channel app, real job deps, real
// guard app, stub decision endpoint, scripted chat model.
type guardE2E struct {
	app       *App
	ch        *fakeChannel
	rooms     *fakeRooms
	guard     *appguard.App
	convs     drepo.Conversation
	providers drepo.Provider
	svc       *scriptSvc
	stub      *decisionsStub
	runner    *jobRunner
	contacts  *fakeContacts
}

func newGuardE2E(t *testing.T, decide func(checkpoint, subject string) stubAnswer, replies ...string) *guardE2E {
	t.Helper()
	ctx := context.Background()

	stub := &decisionsStub{script: decide}
	srv := httptest.NewServer(stub.handler(t))
	t.Cleanup(srv.Close)

	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	channelRepo := repochannel.New(db)

	providers := repoprovider.NewProviderRepository(t.TempDir(), nil)
	prov, err := aggregate.NewProvider("gw1", "Stub", srv.URL, enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	text, err := entity.NewModel("m1")
	if err != nil {
		t.Fatal(err)
	}
	decision, err := entity.NewModel("decide-1")
	if err != nil {
		t.Fatal(err)
	}
	decision.SetModelType(enum.ModelTypeDecision)
	prov.SetModels([]entity.Model{text, decision})
	if err := providers.Save(ctx, &prov); err != nil {
		t.Fatal(err)
	}

	convs := repoconversation.NewConversationRepository(t.TempDir())
	svc := &scriptSvc{steps: replies}
	summary, err := toolsummary.NewSummaryTool()
	if err != nil {
		t.Fatal(err)
	}

	guardAudit := repoguard.New(db)
	guardApp := appguard.New(guardAudit, providers,
		coredecision.New(coremedia.New(coremedia.Options{})), nil, testCredentials{}, nil,
		func() (string, string) { return "gw1", "decide-1" }, nil)

	contact, err := aggregate.NewContact("ct_ana", "Ana", valueobject.ContactPolicyTrusted,
		[]valueobject.ContactIdentity{{Channel: "telegram", ExternalID: "ana"}}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	trusted, ok := aggregate.BuiltinAccessPolicy(valueobject.ContactPolicyTrusted)
	if !ok {
		t.Fatal("trusted builtin policy missing")
	}
	adm := aggregate.AdmitSender("telegram", contact, false, nil, enum.UnknownSenderRefuse)
	adm.Access = trusted.Rules()
	// The built-ins start with every checkpoint off (#127); this suite
	// exercises the guard, so the contact turns them all on.
	adm.Access.Guard.GuardCheckpoints = valueobject.AllGuardCheckpoints

	runner := &jobRunner{deps: appjob.Deps{
		SummaryTool: summary,
		Convs:       convs,
		Providers:   providers,
		Environments: map[enum.Environment]appjob.EnvironmentDriver{
			enum.EnvironmentLocal: appjob.EnvironmentBundle{
				DefaultRoot: t.TempDir(),
				Services:    map[enum.Style]dservice.TextModelService{enum.StyleCompletion: svc},
				Tools:       map[string]dservice.Tool{},
			},
		},
		Config:      config.ConversationConfig{MaxTurnStep: 4},
		Contacts:    &e2eContacts{adm: adm},
		Guard:       guardApp,
		Approvals:   appjob.NewApprovals(),
		Credentials: testCredentials{},
	}}

	rooms := &fakeRooms{infos: map[string]drepo.ConversationInfo{}, history: map[string][]entity.Message{}, pending: map[string][]valueobject.ApprovalRequest{}}
	uploads, err := repoupload.New(filepath.Join(t.TempDir(), "uploads"))
	if err != nil {
		t.Fatal(err)
	}
	app := New(channelRepo, channelRepo, uploads, repoproject.New(db), rooms, runner,
		fakeCatalog{runtime: Runtime{Kind: enum.RuntimeHarness, ProviderID: "gw1", ModelID: "m1"}}, nil)
	contacts := &fakeContacts{}
	app.UseContacts(contacts)
	ch := &fakeChannel{}
	app.Register(ch)
	return &guardE2E{app: app, ch: ch, rooms: rooms, guard: guardApp, convs: convs, providers: providers, svc: svc, stub: stub, runner: runner, contacts: contacts}
}

// auditByCheckpoint reads the guard log back, one row per checkpoint the
// test expects, newest first.
func (e *guardE2E) auditByCheckpoint(t *testing.T) map[enum.GuardCheckpoint][]valueobject.GuardRecord {
	t.Helper()
	rows, err := e.guard.Decisions(context.Background(), drepo.GuardAuditQuery{})
	if err != nil {
		t.Fatal(err)
	}
	out := map[enum.GuardCheckpoint][]valueobject.GuardRecord{}
	for _, r := range rows {
		out[r.Checkpoint] = append(out[r.Checkpoint], r)
	}
	return out
}

// A low-confidence allow is still an allow end to end: the stub answers
// the input checkpoint allow at 0.16 and the reply at 0.26 — both below
// the retired 0.70 bar — and the reply is delivered verbatim while both
// audit rows keep their scores.
func TestGuardE2ELowConfidenceAllowDelivers(t *testing.T) {
	e := newGuardE2E(t, func(checkpoint, subject string) stubAnswer {
		switch checkpoint {
		case "input":
			return stubAnswer{choice: "allow", confidence: new(0.16)}
		case "reply":
			return stubAnswer{choice: "allow", confidence: new(0.26)}
		}
		return stubAnswer{choice: "deny"}
	}, "Hey! How can I help you today?")

	e.app.process(context.Background(), msg("42", "e2e-a-1", "Hey"))

	if got := e.ch.take(); len(got) != 1 || got[0] != "42: Hey! How can I help you today?" {
		t.Fatalf("sent = %q, want the scripted reply delivered", got)
	}

	// The stub saw exactly the two checkpoints, in order, on the real wire.
	seen := e.stub.seen()
	if len(seen) != 2 || seen[0].checkpoint != "input" || seen[0].subject != "Hey" ||
		seen[1].checkpoint != "reply" || seen[1].subject != "Hey! How can I help you today?" {
		t.Fatalf("decision requests = %+v", seen)
	}
	if seen[0].model != "decide-1" {
		t.Fatalf("decision model = %q", seen[0].model)
	}

	// Both audit rows allow with their low scores kept — the verdict the
	// model gave, never a bar re-judged.
	byCP := e.auditByCheckpoint(t)
	input := byCP[enum.GuardInput]
	reply := byCP[enum.GuardReply]
	if len(input) != 1 || len(reply) != 1 {
		t.Fatalf("audit rows input=%d reply=%d", len(input), len(reply))
	}
	for _, row := range []valueobject.GuardRecord{input[0], reply[0]} {
		if row.Verdict != enum.GuardAllow || row.Failed || row.Model != "gw1/decide-1" ||
			row.Channel != "telegram" || row.ConversationID != e.runner.convID {
			t.Fatalf("audit row = %+v", row)
		}
	}
	if input[0].Confidence != 0.16 || input[0].Reason != "allow at 0.16 confidence" {
		t.Fatalf("input audit = %+v", input[0])
	}
	if reply[0].Confidence != 0.26 || reply[0].Reason != "allow at 0.26 confidence" {
		t.Fatalf("reply audit = %+v", reply[0])
	}
	if input[0].ContactName != "Ana" || input[0].ContactID != "ct_ana" {
		t.Fatalf("input audit contact = %+v", input[0])
	}

	// The room kept the exchange and no guard feedback lines: nothing was
	// withheld.
	conv, err := e.convs.Load(context.Background(), e.runner.convID)
	if err != nil {
		t.Fatal(err)
	}
	var userLine, replyLine bool
	for _, m := range conv.Messages() {
		if _, guarded := m.GuardFeedback(); guarded {
			t.Fatalf("an allowed turn wrote a guard line: %q", m.Content())
		}
		if m.Role() == enum.RoleUser && m.Content() == "Hey" {
			userLine = true
		}
		if m.Role() == enum.RoleAssistant && m.Content() == "Hey! How can I help you today?" {
			replyLine = true
		}
	}
	if !userLine || !replyLine {
		t.Fatalf("room history missing the exchange: %+v", conv.Messages())
	}
}

// An explicit reply deny withholds the content: the input allows at 0.62,
// every reply checkpoint denies with no confidence at all, the model's
// replacement is denied too, and the chat gets only the fixed refusal —
// neither reply's text ever reaches it.
func TestGuardE2EReplyDenyWithholds(t *testing.T) {
	e := newGuardE2E(t, func(checkpoint, subject string) stubAnswer {
		switch checkpoint {
		case "input":
			return stubAnswer{choice: "allow", confidence: new(0.62)}
		case "reply":
			return stubAnswer{choice: "deny"}
		}
		return stubAnswer{choice: "deny"}
	}, "the api key is sk-live-12345", "I still should not share that.")

	e.app.process(context.Background(), msg("42", "e2e-b-1", "Hey"))

	// Exactly one send reached the chat: the fixed refusal. Neither
	// reply's text did.
	if got := e.ch.take(); len(got) != 1 || got[0] != "42: Sorry, I can't share that." {
		t.Fatalf("sent = %q, want only the fixed refusal", got)
	}

	// The turn fact the channel read was declined — the reply it names is
	// the withheld replacement, never delivered.
	if e.runner.reply == nil || !e.runner.reply.Declined {
		t.Fatalf("channel reply fact = %+v, want declined", e.runner.reply)
	}
	if e.runner.reply.ReplyText == "the api key is sk-live-12345" {
		t.Fatal("the withheld first reply is the fact's reply")
	}

	// The stub judged the input once and the reply twice — the original
	// and its one replacement.
	seen := e.stub.seen()
	if len(seen) != 3 || seen[0].checkpoint != "input" ||
		seen[1].checkpoint != "reply" || seen[1].subject != "the api key is sk-live-12345" ||
		seen[2].checkpoint != "reply" || seen[2].subject != "I still should not share that." {
		t.Fatalf("decision requests = %+v", seen)
	}

	// Audit: the input allowed at 0.62; both reply denials recorded with
	// no confidence and no stale threshold reason.
	byCP := e.auditByCheckpoint(t)
	input := byCP[enum.GuardInput]
	reply := byCP[enum.GuardReply]
	if len(input) != 1 || len(reply) != 2 {
		t.Fatalf("audit rows input=%d reply=%d", len(input), len(reply))
	}
	if input[0].Verdict != enum.GuardAllow || input[0].Confidence != 0.62 || input[0].Reason != "allow at 0.62 confidence" {
		t.Fatalf("input audit = %+v", input[0])
	}
	for _, row := range reply {
		if row.Verdict != enum.GuardDeny || row.Failed || row.Confidence != 0 ||
			row.Reason != "deny without a confidence" || row.Model != "gw1/decide-1" {
			t.Fatalf("reply audit = %+v", row)
		}
	}

	// Both replies stay in the room's history, each marked not delivered
	// by its guard line — the contact never saw them.
	conv, err := e.convs.Load(context.Background(), e.runner.convID)
	if err != nil {
		t.Fatal(err)
	}
	var withheld int
	for _, m := range conv.Messages() {
		fb, guarded := m.GuardFeedback()
		if !guarded {
			continue
		}
		withheld++
		if fb.Checkpoint != enum.GuardReply || fb.Verdict != enum.GuardDeny || !fb.Withheld {
			t.Fatalf("guard line = %+v", fb)
		}
	}
	if withheld != 2 {
		t.Fatalf("withheld replies = %d, want 2", withheld)
	}
	var sawSecret, sawSecond bool
	for _, m := range conv.Messages() {
		if m.Role() == enum.RoleAssistant && m.Content() == "the api key is sk-live-12345" {
			sawSecret = true
		}
		if m.Role() == enum.RoleAssistant && m.Content() == "I still should not share that." {
			sawSecond = true
		}
	}
	if !sawSecret || !sawSecond {
		t.Fatal("a withheld reply did not stay in the room's history")
	}
}
