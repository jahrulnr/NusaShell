package job

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	appcombo "github.com/jahrulnr/nusashell/application/combo"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repocombo "github.com/jahrulnr/nusashell/infrastructure/repository/combo"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	coretext "github.com/jahrulnr/nusashell/infrastructure/service/core/text"
	textcompletion "github.com/jahrulnr/nusashell/infrastructure/service/core/text/completion"
	"github.com/jahrulnr/nusashell/migration"
)

// scriptedProvider is one provider on the wire. Each call takes the next step
// of its script, and the last step repeats.
type scriptedProvider struct {
	mu     sync.Mutex
	steps  []string
	bodies []string
}

// next answers the step of this call: "say:TEXT", "tool:NAME", "status:CODE
// BODY", "cut:TEXT" (the stream breaks after TEXT), or "silent".
func (p *scriptedProvider) next(body string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.bodies = append(p.bodies, body)
	step := p.steps[0]
	if len(p.steps) > 1 {
		p.steps = p.steps[1:]
	}
	return step
}

func (p *scriptedProvider) calls() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.bodies)
}

func (p *scriptedProvider) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	kind, arg, _ := strings.Cut(p.next(string(raw)), ":")
	frame := func(v any) {
		b, _ := json.Marshal(v)
		fmt.Fprintf(w, "data: %s\n\n", b)
		w.(http.Flusher).Flush()
	}
	delta := func(d map[string]any, finish any) map[string]any {
		return map[string]any{"id": "x", "object": "chat.completion.chunk", "model": "m", "choices": []any{map[string]any{"index": 0, "delta": d, "finish_reason": finish}}}
	}
	switch kind {
	case "status":
		code, body, _ := strings.Cut(arg, " ")
		var status int
		_, _ = fmt.Sscan(code, &status)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		fmt.Fprintf(w, `{"error":{"message":%q}}`, body)
	case "silent":
		<-r.Context().Done()
	case "cut":
		w.Header().Set("Content-Type", "text/event-stream")
		frame(delta(map[string]any{"role": "assistant", "content": arg}, nil))
		panic(http.ErrAbortHandler)
	case "tool":
		w.Header().Set("Content-Type", "text/event-stream")
		frame(delta(map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": "call_" + arg, "type": "function", "function": map[string]any{"name": arg, "arguments": "{}"}}}}, nil))
		frame(delta(map[string]any{}, "tool_calls"))
		fmt.Fprint(w, "data: [DONE]\n\n")
	default:
		w.Header().Set("Content-Type", "text/event-stream")
		frame(delta(map[string]any{"role": "assistant", "content": arg}, nil))
		frame(delta(map[string]any{}, "stop"))
		fmt.Fprint(w, "data: [DONE]\n\n")
	}
}

// comboRig is a room on a combo of scripted providers, each with one model
// "m", and an agent "claude" where a test asks for it.
type comboRig struct {
	d     Deps
	store *repocombo.Repository
	wire  map[string]*scriptedProvider
	tool  *extTool
	hosts map[string]string
	// events are the kinds of the last turn's stream, in order.
	events []event.TurnEvent
}

func newComboRig(t *testing.T, scripts map[string][]string) *comboRig {
	t.Helper()
	prev := sendRetryBackoff
	sendRetryBackoff = []time.Duration{time.Millisecond, time.Millisecond}
	resetAgentHonesty()
	t.Cleanup(func() { sendRetryBackoff = prev; resetAgentHonesty() })

	// The providers have hosted names, so none counts as this computer.
	hosts := map[string]string{}
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		var dialer net.Dialer
		return dialer.DialContext(ctx, network, hosts[addr])
	}}}
	svc := textcompletion.New(coretext.Options{Client: client})
	d := hydrationDeps(t, svc)
	tool := &extTool{schema: allowlistSchema(t, "probe"), text: "probed"}
	d.Environments[enum.EnvironmentLocal] = EnvironmentBundle{
		Services: map[enum.Style]dservice.TextModelService{enum.StyleCompletion: svc},
		Tools:    map[string]dservice.Tool{"probe": tool},
	}
	rig := &comboRig{d: d, wire: map[string]*scriptedProvider{}, tool: tool, hosts: hosts}
	for id, steps := range scripts {
		p := &scriptedProvider{steps: steps}
		srv := httptest.NewServer(p)
		t.Cleanup(srv.Close)
		rig.wire[id] = p
		hosts[id+".test:80"] = srv.Listener.Addr().String()
		rig.addProvider(t, id, "http://"+id+".test", "m")
	}
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	rig.store = repocombo.New(db)
	rig.d.Combos = appcombo.NewCatalog(rig.store, d.Providers, nil)
	return rig
}

func (r *comboRig) addProvider(t *testing.T, id, url string, models ...string) {
	t.Helper()
	prov, err := aggregate.NewProvider(id, id, url, enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	var list []entity.Model
	for _, name := range models {
		m, err := entity.NewModel(name)
		if err != nil {
			t.Fatal(err)
		}
		list = append(list, m)
	}
	prov.SetModels(list)
	if err := r.d.Providers.Save(t.Context(), &prov); err != nil {
		t.Fatal(err)
	}
}

// withAgent registers the agent and its runtime, and makes combos see it.
func (r *comboRig) withAgent(t *testing.T, rt dservice.AgentRuntime) {
	t.Helper()
	useAgent(t, &r.d)
	r.d.AgentRuntime = rt
	r.d.Combos = appcombo.NewCatalog(r.store, r.d.Providers, r.d.Agents)
}

func modelMember(t *testing.T, provider, model string, effort enum.Effort) valueobject.FusionSide {
	t.Helper()
	b, err := valueobject.NewHarnessBinding(provider, model)
	if err != nil {
		t.Fatal(err)
	}
	s, err := valueobject.NewFusionSide(b, effort, nil)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func agentMember(t *testing.T) valueobject.FusionSide {
	t.Helper()
	b, err := valueobject.NewAgentBinding("claude", "")
	if err != nil {
		t.Fatal(err)
	}
	s, err := valueobject.NewFusionSide(b, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// combo stores a combo of the named providers' models; "claude" is the agent.
func (r *comboRig) combo(t *testing.T, mode enum.ComboMode, members ...string) {
	t.Helper()
	c, err := aggregate.NewCombo("combo_t", "Travel", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := c.SetMode(mode); err != nil {
		t.Fatal(err)
	}
	var list []valueobject.FusionSide
	for _, m := range members {
		if m == "claude" {
			list = append(list, agentMember(t))
			continue
		}
		list = append(list, modelMember(t, m, "m", ""))
	}
	if err := c.SetMembers(list); err != nil {
		t.Fatal(err)
	}
	var since time.Time
	if old, err := r.store.Get(t.Context(), c.ID()); err == nil {
		since = old.UpdatedAt()
	}
	if err := r.store.Save(t.Context(), c, since); err != nil {
		t.Fatal(err)
	}
}

func (r *comboRig) job(t *testing.T, message string) *Send {
	t.Helper()
	r.events = nil
	j := &Send{Deps: r.d, Ctx: t.Context(), Receipt: NewPersistenceReceipt(), ProviderID: valueobject.ComboProviderID, ModelID: "combo_t", Message: message,
		OnEvent: func(ev event.TurnEvent) { r.events = append(r.events, ev) }}
	j.Bind("room", nil)
	return j
}

func (r *comboRig) send(t *testing.T, message string) error {
	t.Helper()
	return r.job(t, message).Execute(t.Context())
}

func (r *comboRig) room(t *testing.T) *aggregate.Conversation {
	t.Helper()
	conv, err := r.d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	return conv
}

// switches are the room's switch records, in order.
func (r *comboRig) switches(t *testing.T) []valueobject.BindingFallbackNotice {
	t.Helper()
	var out []valueobject.BindingFallbackNotice
	for _, m := range r.room(t).Messages() {
		if n, ok := m.BindingFallback(); ok {
			out = append(out, n)
		}
	}
	return out
}

func (r *comboRig) mustServe(t *testing.T, err error, member, reply string) *aggregate.Conversation {
	t.Helper()
	if err != nil {
		t.Fatalf("the turn failed: %v", err)
	}
	conv := r.room(t)
	got := conv.ProviderID()
	if conv.AgentID() != "" {
		got = conv.AgentID()
	}
	if got != member || conv.ComboID() != "combo_t" {
		t.Fatalf("the room runs %q on combo %q, want %q on combo_t", got, conv.ComboID(), member)
	}
	if last := conv.Last(); last.Role() != enum.RoleAssistant || last.Content() != reply {
		t.Fatalf("the last line is %s %q, want the reply %q", last.Role(), last.Content(), reply)
	}
	if conv.Terminal() != "completed" {
		t.Fatalf("the room's outcome is %q", conv.Terminal())
	}
	return conv
}

// Each way a model can fail hands the turn to the next one, and the line in
// the thread names the reason.
func TestComboMovesOnWhenAModelFails(t *testing.T) {
	first := comboFirstWord
	comboFirstWord = 150 * time.Millisecond
	t.Cleanup(func() { comboFirstWord = first })
	for name, tc := range map[string]struct {
		step   string
		reason enum.ComboReason
	}{
		"rate limit":     {"status:429 slow down", enum.ComboRateLimited},
		"quota":          {"status:429 You exceeded your current quota", enum.ComboQuota},
		"credit":         {"status:402 insufficient credits", enum.ComboQuota},
		"server error":   {"status:500 boom", enum.ComboFailed},
		"overloaded":     {"status:503 overloaded", enum.ComboFailed},
		"bad key":        {"status:401 invalid api key", enum.ComboCredential},
		"unknown model":  {"status:404 model not found", enum.ComboMissingModel},
		"refused":        {"status:400 unsupported parameter", enum.ComboRefused},
		"gateway waited": {"status:504 timeout", enum.ComboTimeout},
		"silence":        {"silent:", enum.ComboTimeout},
		"broke off":      {"cut:half an ans", enum.ComboBrokeOff},
	} {
		t.Run(name, func(t *testing.T) {
			r := newComboRig(t, map[string][]string{"a": {tc.step}, "b": {"say:from b"}})
			r.combo(t, enum.ComboOrdered, "a", "b")
			start := time.Now()
			r.mustServe(t, r.send(t, "hi"), "b", "from b")
			if took := time.Since(start); took > 5*time.Second {
				t.Fatalf("the switch took %v", took)
			}
			got := r.switches(t)
			if len(got) != 1 || got[0].Combo == nil || len(got[0].Combo.Passed) != 1 {
				t.Fatalf("switches = %+v, want one naming one member", got)
			}
			if p := got[0].Combo.Passed[0]; p.ProviderID != "a" || p.Reason != tc.reason {
				t.Fatalf("passed = %+v, want a for %s", p, tc.reason)
			}
			if got[0].To.ProviderID != "b" {
				t.Fatalf("to = %+v, want b", got[0].To)
			}
			if !slices.ContainsFunc(r.events, func(ev event.TurnEvent) bool { return ev.Kind() == enum.TurnEventSwitched }) {
				t.Fatal("the stream never told the switch")
			}
		})
	}
}

// Every turn starts from the first member again: one that recovered answers
// the next turn.
func TestComboEveryTurnStartsFromTheFirst(t *testing.T) {
	r := newComboRig(t, map[string][]string{"a": {"status:429 slow", "say:back"}, "b": {"say:from b"}})
	r.combo(t, enum.ComboOrdered, "a", "b")
	r.mustServe(t, r.send(t, "one"), "b", "from b")
	r.mustServe(t, r.send(t, "two"), "a", "back")
	if n := len(r.switches(t)); n != 1 {
		t.Fatalf("switch lines = %d, want only the first turn's", n)
	}
}

// A model that fails after a tool ran leaves the tool's result for the next
// one, and the tool does not run twice.
func TestComboKeepsFinishedToolWork(t *testing.T) {
	r := newComboRig(t, map[string][]string{"a": {"tool:probe", "status:429 slow"}, "b": {"say:done by b"}})
	r.combo(t, enum.ComboOrdered, "a", "b")
	r.mustServe(t, r.send(t, "probe it"), "b", "done by b")
	if r.tool.calls != 1 {
		t.Fatalf("the tool ran %d times, want once", r.tool.calls)
	}
	body := r.wire["b"].calls()[0]
	if !strings.Contains(body, "probed") || !strings.Contains(body, "do not repeat a finished step") {
		t.Fatalf("b was not handed a's work:\n%s", body)
	}
}

// When nobody answers, one error names the combo and every member, and the
// room is failed once.
func TestComboWhenNobodyAnswers(t *testing.T) {
	r := newComboRig(t, map[string][]string{"a": {"status:429 slow"}, "b": {"status:401 bad key"}, "c": {"status:429 slow"}})
	r.combo(t, enum.ComboOrdered, "a", "b", "c")
	err := r.send(t, "hi")
	ae := apperror.As(err)
	if ae.Code() != appcombo.CodeExhausted {
		t.Fatalf("err = %v (%s), want %s", err, ae.Code(), appcombo.CodeExhausted)
	}
	for _, want := range []string{"Travel", "a/m reached its rate limit", "b/m refused the sign-in", "c/m reached its rate limit"} {
		if !strings.Contains(ae.Error(), want) {
			t.Errorf("the error does not say %q: %s", want, ae.Error())
		}
	}
	conv := r.room(t)
	if conv.Terminal() != "failed" {
		t.Fatalf("outcome = %q, want failed", conv.Terminal())
	}
	if f, ok := conv.Failure(); !ok || !strings.Contains(f.Message, "None of the models") {
		t.Fatalf("the stored failure is %+v", f)
	}
}

// The owner's Stop ends the turn; no other model is asked.
func TestComboStopsWithTheOwner(t *testing.T) {
	r := newComboRig(t, map[string][]string{"a": {"silent:"}, "b": {"say:no"}})
	r.combo(t, enum.ComboOrdered, "a", "b")
	ctx, cancel := context.WithCancel(t.Context())
	j := r.job(t, "hi")
	j.Ctx = ctx
	time.AfterFunc(100*time.Millisecond, cancel)
	if err := j.Execute(ctx); err == nil {
		t.Fatal("a stopped turn answered")
	}
	if n := len(r.wire["b"].calls()); n != 0 {
		t.Fatalf("b was asked %d times after Stop", n)
	}
}

// Two models of one provider share its key: a refused key passes both over.
func TestComboSkipsTheSameProviderAfterARefusedKey(t *testing.T) {
	r := newComboRig(t, map[string][]string{"a": {"status:401 bad key"}, "b": {"say:from b"}})
	r.addProviderModels(t, "a", "m", "m2")
	c, _ := aggregate.NewCombo("combo_t", "Travel", time.Now())
	if err := c.SetMembers([]valueobject.FusionSide{modelMember(t, "a", "m", ""), modelMember(t, "a", "m2", ""), modelMember(t, "b", "m", "")}); err != nil {
		t.Fatal(err)
	}
	if err := r.store.Save(t.Context(), c, time.Time{}); err != nil {
		t.Fatal(err)
	}
	r.mustServe(t, r.send(t, "hi"), "b", "from b")
	if n := len(r.wire["a"].calls()); n != 1 {
		t.Fatalf("provider a was called %d times, want once", n)
	}
}

// addProviderModels gives a provider a new model list on its own server.
func (r *comboRig) addProviderModels(t *testing.T, id string, models ...string) {
	t.Helper()
	r.addProvider(t, id, "http://"+id+".test", models...)
}

// A model or a provider deleted since is passed over without a call.
func TestComboPassesOverRemovedMembers(t *testing.T) {
	r := newComboRig(t, map[string][]string{"a": {"say:no"}, "b": {"say:no"}, "c": {"say:from c"}})
	r.combo(t, enum.ComboOrdered, "a", "b", "c")
	if err := r.d.Providers.Delete(t.Context(), "a"); err != nil {
		t.Fatal(err)
	}
	r.addProviderModels(t, "b", "other")
	r.mustServe(t, r.send(t, "hi"), "c", "from c")
	got := r.switches(t)
	if len(got) != 1 || len(got[0].Combo.Passed) != 2 ||
		got[0].Combo.Passed[0].Reason != enum.ComboMissingProvider || got[0].Combo.Passed[1].Reason != enum.ComboMissingModel {
		t.Fatalf("switches = %+v", got)
	}
}

// Taking turns starts one further each turn, and whoever starts has the rest
// of the list behind it.
func TestComboRoundRobin(t *testing.T) {
	r := newComboRig(t, map[string][]string{"a": {"say:a"}, "b": {"say:b", "status:500 x"}, "c": {"say:c"}})
	r.combo(t, enum.ComboRoundRobin, "a", "b", "c")
	for _, want := range []string{"a", "b", "c", "a"} {
		r.mustServe(t, r.send(t, "hi"), want, want)
	}
	// b's turn to start; it fails, and c stands behind it.
	r.mustServe(t, r.send(t, "hi"), "c", "c")
}

// The tab of a room on a combo may still send the member it drew; that is no
// pick. Another model is one, and takes the room off the combo.
func TestComboPicksOfASend(t *testing.T) {
	r := newComboRig(t, map[string][]string{"a": {"say:a"}, "b": {"say:b"}})
	r.combo(t, enum.ComboOrdered, "a", "b")
	r.mustServe(t, r.send(t, "one"), "a", "a")
	j := r.job(t, "two")
	j.ProviderID, j.ModelID = "a", "m"
	r.mustServe(t, j.Execute(t.Context()), "a", "a")
	j = r.job(t, "three")
	j.ProviderID, j.ModelID = "b", "m"
	if err := j.Execute(t.Context()); err != nil {
		t.Fatal(err)
	}
	if conv := r.room(t); conv.ComboID() != "" || conv.ProviderID() != "b" {
		t.Fatalf("room = combo %q on %q, want b alone", conv.ComboID(), conv.ProviderID())
	}
}

// A deleted combo leaves the room on the member that served last.
func TestDeletedComboLeavesTheLastMember(t *testing.T) {
	r := newComboRig(t, map[string][]string{"a": {"status:429 x"}, "b": {"say:b"}})
	r.combo(t, enum.ComboOrdered, "a", "b")
	r.mustServe(t, r.send(t, "one"), "b", "b")
	if err := r.store.Delete(t.Context(), "combo_t"); err != nil {
		t.Fatal(err)
	}
	j := r.job(t, "two")
	j.ProviderID, j.ModelID = "", ""
	if err := j.Execute(t.Context()); err != nil {
		t.Fatal(err)
	}
	if conv := r.room(t); conv.ComboID() != "" || conv.ProviderID() != "b" {
		t.Fatalf("room = combo %q on %q", conv.ComboID(), conv.ProviderID())
	}
}

// An edit regenerates on the combo and stores the edited message once.
func TestComboEditMovesOn(t *testing.T) {
	r := newComboRig(t, map[string][]string{"a": {"say:a", "status:500 x"}, "b": {"say:b"}})
	r.combo(t, enum.ComboOrdered, "a", "b")
	r.mustServe(t, r.send(t, "one"), "a", "a")
	msg := r.room(t).Messages()[0]
	j := &Edit{Deps: r.d, Ctx: t.Context(), MsgID: msg.ID(), Input: valueobject.UserInput{Text: "uno"}}
	j.Bind("room", nil)
	conv := r.mustServe(t, j.Execute(t.Context()), "b", "b")
	if got := conv.Messages()[0].Content(); got != "uno" || len(conv.Messages()) != 3 {
		t.Fatalf("history = %d lines from %q, want the edit, the switch, and the answer", len(conv.Messages()), got)
	}
}

// A retry after everybody failed starts from the first again and goes on with
// the work that is there.
func TestComboResumeStartsOverAndKeepsTheWork(t *testing.T) {
	r := newComboRig(t, map[string][]string{"a": {"tool:probe", "status:500 x", "status:500 x", "status:500 x", "status:500 x", "say:finished"}, "b": {"status:429 x"}})
	r.combo(t, enum.ComboOrdered, "a", "b")
	if err := r.send(t, "probe it"); err == nil {
		t.Fatal("nobody could answer, and the turn did not fail")
	}
	r.wire["a"].mu.Lock()
	r.wire["a"].steps = []string{"say:finished"}
	r.wire["a"].mu.Unlock()
	j := &Resume{Deps: r.d, Ctx: t.Context()}
	j.Bind("room", nil)
	r.mustServe(t, j.Execute(t.Context()), "a", "finished")
	if r.tool.calls != 1 {
		t.Fatalf("the tool ran %d times, want once", r.tool.calls)
	}
}

// memberAgent is the agent of a combo: it opens a session, records every
// prompt, and fails where fail says so.
type memberAgent struct {
	dservice.AgentRuntime
	prompts []dservice.AgentPrompt
	// read is what each prompt said the session had read through.
	read []string
	// fail answers the nth prompt's failure; text is what it wrote first.
	fail func(n int) (text string, err error)
}

func (a *memberAgent) Exclusive(ctx context.Context, _ string, fn func(context.Context) error) error {
	return fn(ctx)
}

func (a *memberAgent) Steer(context.Context, string, valueobject.UserInput, *entity.Message, string, func()) bool {
	return false
}

func (a *memberAgent) Prompt(_ context.Context, p dservice.AgentPrompt, _ event.TurnEventHandler, _ dservice.Approver) error {
	n := len(a.prompts)
	a.prompts = append(a.prompts, p)
	a.read = append(a.read, p.ReadThrough)
	if p.Conversation.AgentSession() == "" {
		p.Conversation.SetAgentSession(fmt.Sprintf("session-%d", n+1))
	}
	text, reason := "from claude", enum.FinishReasonStop
	var err error
	if a.fail != nil {
		if said, ferr := a.fail(n); ferr != nil {
			text, reason, err = said, enum.FinishReasonInterrupted, ferr
		}
	}
	if text != "" {
		m, merr := entity.NewMessage(enum.RoleAssistant, text)
		if merr != nil {
			return merr
		}
		m.SetFinishReason(reason)
		p.Conversation.Append(m)
	}
	return err
}

// An agent keeps its session while other members serve, and is told from
// where on it has missed the thread.
func TestComboAgentKeepsItsSessionBetweenItsTurns(t *testing.T) {
	r := newComboRig(t, map[string][]string{"a": {"status:429 x", "say:from a", "status:429 x"}})
	agent := &memberAgent{}
	r.withAgent(t, agent)
	r.combo(t, enum.ComboOrdered, "a", "claude")

	conv := r.mustServe(t, r.send(t, "one"), "claude", "from claude")
	seen := conv.Last().ID()
	conv = r.mustServe(t, r.send(t, "two"), "a", "from a")
	if got := conv.ParkedSessions()["claude"]; got.ID != "session-1" || got.ReadThrough != seen {
		t.Fatalf("parked = %+v, want session-1 read through %s", got, seen)
	}
	conv = r.mustServe(t, r.send(t, "three"), "claude", "from claude")
	if conv.AgentSession() != "session-1" || conv.AgentReadThrough() != "" || len(conv.ParkedSessions()) != 0 {
		t.Fatalf("session = %q read %q parked %v", conv.AgentSession(), conv.AgentReadThrough(), conv.ParkedSessions())
	}
	if want := []string{"", seen}; !slices.Equal(agent.read, want) {
		t.Fatalf("read through = %q, want %q", agent.read, want)
	}
}

// An agent that takes over after a tool ran starts from the switch line, so
// the work above it is told.
func TestComboAgentTakesOverUnfinishedWork(t *testing.T) {
	r := newComboRig(t, map[string][]string{"a": {"tool:probe", "status:429 x"}})
	agent := &memberAgent{}
	r.withAgent(t, agent)
	r.combo(t, enum.ComboOrdered, "a", "claude")
	r.mustServe(t, r.send(t, "probe it"), "claude", "from claude")
	in := agent.prompts[0].Inputs
	if len(in) != 2 || !strings.Contains(in[0].Content(), "do not repeat a finished step") || in[1].Content() != "probe it" {
		t.Fatalf("inputs = %d, want the switch line and the message", len(in))
	}
	if r.tool.calls != 1 {
		t.Fatalf("the tool ran %d times", r.tool.calls)
	}
}

// An agent that fails hands over like a model does, before it said anything
// and after.
func TestComboMovesOnWhenAnAgentFails(t *testing.T) {
	for name, tc := range map[string]struct {
		text   string
		err    error
		reason enum.ComboReason
		lines  int
	}{
		"rate limit":     {"", rateLimited("slow", time.Minute), enum.ComboRateLimited, 3},
		"quota":          {"", apperror.NewAgentFailure(apperror.AgentClassQuotaExhausted, 429, "upstream_error", "out", nil, 0), enum.ComboQuota, 3},
		"after text":     {"half an ans", rateLimited("slow", 0), enum.ComboBrokeOff, 4},
		"refused model":  {"", dservice.ErrAgentModelRefused, enum.ComboMissingModel, 3},
		"lapsed sign-in": {"", apperror.NewAgentFailure(apperror.AgentClassCredential, 401, "upstream_error", "login", nil, 0), enum.ComboCredential, 3},
	} {
		t.Run(name, func(t *testing.T) {
			r := newComboRig(t, map[string][]string{"b": {"say:from b"}})
			agent := &memberAgent{fail: func(int) (string, error) { return tc.text, tc.err }}
			r.withAgent(t, agent)
			r.combo(t, enum.ComboOrdered, "claude", "b")
			conv := r.mustServe(t, r.send(t, "hi"), "b", "from b")
			if len(agent.prompts) != 1 {
				t.Fatalf("the agent was asked %d times, want once", len(agent.prompts))
			}
			got := r.switches(t)
			if len(got) != 1 || got[0].Combo.Passed[0].Reason != tc.reason || got[0].Combo.Passed[0].AgentID != "claude" {
				t.Fatalf("switches = %+v, want claude for %s", got, tc.reason)
			}
			if len(conv.Messages()) != tc.lines {
				for _, m := range conv.Messages() {
					t.Logf("%s %s %q", m.Role(), m.UserType(), m.Content())
				}
				t.Fatalf("lines = %d, want %d", len(conv.Messages()), tc.lines)
			}
		})
	}
}

// An agent that is waiting out a limit is asked last, without being called.
func TestComboAsksAPausedAgentLast(t *testing.T) {
	r := newComboRig(t, map[string][]string{"b": {"say:from b"}})
	agent := &memberAgent{fail: func(int) (string, error) { return "", rateLimited("slow", time.Minute) }}
	r.withAgent(t, agent)
	r.combo(t, enum.ComboOrdered, "claude", "b")
	r.mustServe(t, r.send(t, "one"), "b", "from b")
	r.mustServe(t, r.send(t, "two"), "b", "from b")
	if len(agent.prompts) != 1 {
		t.Fatalf("the paused agent was asked %d times, want once", len(agent.prompts))
	}
}

// A retry that starts with an agent after another member did part of the
// turn tells the agent that work.
func TestComboResumeTellsAnAgentTheWorkOfOthers(t *testing.T) {
	r := newComboRig(t, map[string][]string{"b": {"tool:probe", "status:400 no"}})
	agent := &memberAgent{fail: func(n int) (string, error) {
		if n == 0 {
			return "", apperror.New(502, "agent crashed", nil)
		}
		return "", nil
	}}
	r.withAgent(t, agent)
	r.combo(t, enum.ComboOrdered, "claude", "b")
	if err := r.send(t, "probe it"); err == nil {
		t.Fatal("the turn should have failed")
	}
	j := &Resume{Deps: r.d, Ctx: t.Context()}
	j.Bind("room", nil)
	r.mustServe(t, j.Execute(t.Context()), "claude", "from claude")
	in := agent.prompts[1].Inputs
	if len(in) != 2 || !strings.Contains(in[0].Content(), "already done above") || in[1].Content() != "probe it" {
		t.Fatalf("the retry's inputs are %d lines, want the note and the message", len(in))
	}
}

// Where a member may run, place by place.
func TestComboMembersByPlace(t *testing.T) {
	for name, tc := range map[string]struct {
		prepare func(t *testing.T, r *comboRig, j *Send)
		members []string
		serves  string
		refusal string
	}{
		"this computer runs the agent": {nil, []string{"claude", "b"}, "claude", ""},
		"another machine skips the agent": {func(t *testing.T, r *comboRig, j *Send) {
			r.remote(t)
			j.Opts.Environment, j.Opts.EnvironmentTargetID = enum.EnvironmentSSH, "ssh_1"
		}, []string{"claude", "b"}, "b", ""},
		"another machine with agents only": {func(t *testing.T, r *comboRig, j *Send) {
			r.remote(t)
			j.Opts.Environment, j.Opts.EnvironmentTargetID = enum.EnvironmentSSH, "ssh_1"
		}, []string{"claude"}, "", "agents cannot run here"},
		"a local-only project skips hosted models": {func(t *testing.T, r *comboRig, j *Send) {
			r.localProject(t)
			j.Opts.Project = "proj_local"
		}, []string{"claude", "b"}, "", "runs on this computer"},
		"a local-only project runs a local model": {func(t *testing.T, r *comboRig, j *Send) {
			r.localProject(t)
			j.Opts.Project = "proj_local"
		}, []string{"claude", "b", "near"}, "near", ""},
	} {
		t.Run(name, func(t *testing.T) {
			r := newComboRig(t, map[string][]string{"b": {"say:from b"}})
			near := &scriptedProvider{steps: []string{"say:from near"}}
			srv := httptest.NewServer(near)
			t.Cleanup(srv.Close)
			r.hosts[srv.Listener.Addr().String()] = srv.Listener.Addr().String()
			r.addProvider(t, "near", srv.URL, "m")
			r.withAgent(t, &memberAgent{})
			r.combo(t, enum.ComboOrdered, tc.members...)
			j := r.job(t, "hi")
			if tc.prepare != nil {
				tc.prepare(t, r, j)
				j.Deps = r.d
			}
			err := j.Execute(t.Context())
			if tc.refusal != "" {
				if err == nil || !strings.Contains(err.Error(), tc.refusal) {
					t.Fatalf("err = %v, want %q", err, tc.refusal)
				}
				return
			}
			r.mustServe(t, err, tc.serves, "from "+tc.serves)
			if n := len(r.switches(t)); n != 0 {
				t.Fatalf("a member the place rules out every time drew %d lines", n)
			}
		})
	}
}

// remote lets the rig's rooms run on another machine with the same models.
func (r *comboRig) remote(t *testing.T) {
	t.Helper()
	local := r.d.Environments[enum.EnvironmentLocal].(EnvironmentBundle)
	r.d.SSH = func(context.Context, string) (EnvironmentDriver, error) {
		return EnvironmentBundle{DefaultRoot: t.TempDir(), Services: local.Services}, nil
	}
}

// localProject registers a project that keeps model calls on this computer.
func (r *comboRig) localProject(t *testing.T) {
	t.Helper()
	p, err := aggregate.NewProject("proj_local", "Local", []string{t.TempDir()}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	p.SetLocalModelsOnly(true)
	r.d.Projects = stubProjectRepo{p: p}
}

// A room's marks narrow its place the way its machine does: a sandboxed room
// takes no agent.
func TestComboPlaceOfARoom(t *testing.T) {
	d := Deps{}
	for name, tc := range map[string]struct {
		env    enum.Environment
		marks  valueobject.RoomMarks
		agents bool
	}{
		"this computer": {enum.EnvironmentLocal, valueobject.RoomMarks{}, true},
		"NusaBoss":      {enum.EnvironmentLocal, valueobject.RoomMarks{Resident: true}, true},
		"sandboxed":     {enum.EnvironmentLocal, valueobject.RoomMarks{Sandboxed: true}, false},
		"SSH":           {enum.EnvironmentSSH, valueobject.RoomMarks{}, false},
		"Docker":        {enum.EnvironmentDocker, valueobject.RoomMarks{}, false},
	} {
		if got := d.ComboPlace(t.Context(), tc.env, tc.marks, ""); got.Agents != tc.agents || got.LocalModelsOnly {
			t.Errorf("%s: place = %+v, want agents %v", name, got, tc.agents)
		}
	}
}

// A contact who may not use agents is answered by the combo's models alone,
// and by nobody when it holds only agents.
func TestComboLeavesOutWhatAContactMayNotUse(t *testing.T) {
	r := newComboRig(t, map[string][]string{"a": {"say:from a"}})
	agent := &memberAgent{}
	r.withAgent(t, agent)
	r.d.Contacts = &fakeContactAccess{adm: admittedContact(valueobject.AccessRules{
		Folders: []string{"*"}, Projects: []string{"*"}, Runtimes: []enum.Runtime{enum.RuntimeHarness},
	})}
	ask := func() error {
		j := r.job(t, "hi")
		j.Opts = channelOpts()
		return j.Execute(t.Context())
	}
	r.combo(t, enum.ComboOrdered, "claude", "a")
	r.mustServe(t, ask(), "a", "from a")
	r.combo(t, enum.ComboOrdered, "claude")
	if err := ask(); err == nil {
		t.Fatal("a combo of agents answered a contact who may not use them")
	}
	if len(agent.prompts) != 0 {
		t.Fatalf("the agent was asked %d times", len(agent.prompts))
	}
}

// A fusion's side runs on a combo like a thread does, and the member that
// answered is the one the side's room is left on.
func TestComboServesAFusionSide(t *testing.T) {
	r := newComboRig(t, map[string][]string{"a": {"status:429 slow down"}, "b": {"say:from b"}})
	r.combo(t, enum.ComboOrdered, "a", "b")
	fusions := &memFusions{m: map[string]*aggregate.Fusion{}}
	r.d.Fusions = fusions
	side := modelMember(t, valueobject.ComboProviderID, "combo_t", "")
	fusionWith(t, fusions, modelMember(t, "b", "m", ""), side)
	lead := seedRoom(t, r.d.Convs, "lead", "plan")
	if err := lead.SetFusion("fusion_t"); err != nil {
		t.Fatal(err)
	}
	if err := r.d.Convs.Save(t.Context(), lead); err != nil {
		t.Fatal(err)
	}
	room := seedRoom(t, r.d.Convs, "room", "do it")
	if err := room.SetSideOf(enum.RoomSidekick, "lead"); err != nil {
		t.Fatal(err)
	}
	if err := r.d.Convs.Save(t.Context(), room); err != nil {
		t.Fatal(err)
	}
	j := r.job(t, "go")
	j.ProviderID, j.ModelID = "", ""
	r.mustServe(t, j.Execute(t.Context()), "b", "from b")
	if s := r.switches(t); len(s) != 1 || s[0].Combo.Passed[0].Reason != enum.ComboRateLimited {
		t.Fatalf("switches = %+v", s)
	}
}

// Deleting a room also closes the sessions its combo's agents kept while
// others served.
func TestDeleteDiscardsParkedSessions(t *testing.T) {
	r := newComboRig(t, map[string][]string{"a": {"status:429 x", "say:from a"}})
	r.withAgent(t, &memberAgent{})
	r.combo(t, enum.ComboOrdered, "a", "claude")
	r.mustServe(t, r.send(t, "one"), "claude", "from claude")
	r.mustServe(t, r.send(t, "two"), "a", "from a")
	gone := &recordingAgentRuntime{}
	r.d.AgentRuntime = gone
	runDelete(t, r.d)
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if _, _, discarded := gone.snapshot(); len(discarded) == 1 {
			return
		} else if time.Now().After(deadline) {
			t.Fatalf("discarded %q, want the parked session", discarded)
		}
	}
}
