package job

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/prompt"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	repomodelcall "github.com/jahrulnr/nusashell/infrastructure/repository/modelcall"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	coretext "github.com/jahrulnr/nusashell/infrastructure/service/core/text"
	textmessages "github.com/jahrulnr/nusashell/infrastructure/service/core/text/messages"
	"github.com/jahrulnr/nusashell/migration"
)

// sidekickSide is an agent side a fusion test can pair a lead with.
func sidekickSide(t *testing.T) valueobject.FusionSide {
	t.Helper()
	b, err := valueobject.NewAgentBinding("codex", "gpt-x")
	if err != nil {
		t.Fatal(err)
	}
	s, err := valueobject.NewFusionSide(b, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// criticFusion builds a stored fusion whose lead is the provider model and
// whose sidekick is the agent, and sets the critic when asked.
func criticFusion(t *testing.T, fusions *memFusions, withCritic bool) *aggregate.Fusion {
	t.Helper()
	f := fusionWith(t, fusions, providerSide(t, ""), sidekickSide(t))
	if withCritic {
		f.SetCritic(providerSide(t, "high"))
	}
	return f
}

// The critic tool is offered to a lead whose fusion has a critic and to
// nobody else: a fusion without one keeps the four sidekick tools and no
// critic, a sidekick room gets no fusion tool at all, and a plain room never
// sees the critic however the flag reads.
func TestCriticToolOfferedOnlyToALeadWhoseFusionHasACritic(t *testing.T) {
	tools := map[string]dservice.Tool{"read_file": quickTool{mustSchema(t, "read_file")}}
	for _, name := range append(append([]string{}, FusionTools...), dservice.ToolCritic) {
		tools[name] = quickTool{mustSchema(t, name)}
	}
	driver := EnvironmentBundle{Tools: tools}
	names := func(conv *aggregate.Conversation, hasCritic bool) []string {
		var out []string
		for _, s := range RoomTools(conv, driver, hasCritic) {
			out = append(out, s.Name())
		}
		return out
	}

	plain, _ := aggregate.NewConversation("plain")
	if got := names(plain, false); contains(got, dservice.ToolCritic) || contains(got, dservice.ToolSidekick) {
		t.Fatalf("a plain room is offered fusion tools: %v", got)
	}
	if got := names(plain, true); contains(got, dservice.ToolCritic) {
		t.Fatalf("a plain room is offered the critic: %v", got)
	}

	lead, _ := aggregate.NewConversation("lead")
	if err := lead.SetFusion("fusion_t"); err != nil {
		t.Fatal(err)
	}
	without := names(lead, false)
	if contains(without, dservice.ToolCritic) || !contains(without, dservice.ToolSidekick) {
		t.Fatalf("a lead whose fusion has no critic is offered %v", without)
	}
	with := names(lead, true)
	if !contains(with, dservice.ToolCritic) || !contains(with, dservice.ToolSidekick) {
		t.Fatalf("a lead whose fusion has a critic is offered %v", with)
	}

	sidekick, _ := aggregate.NewConversation("side")
	if err := sidekick.SetSidekickOf("lead"); err != nil {
		t.Fatal(err)
	}
	if got := names(sidekick, true); contains(got, dservice.ToolCritic) || contains(got, dservice.ToolSidekick) {
		t.Fatalf("a sidekick room is offered fusion tools: %v", got)
	}
}

func contains(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

// FusionHasCritic answers from the room's fusion: a lead whose fusion was
// given a critic reads true, a fusion without one, a sidekick room, a plain
// room, and a fusion deleted under the room all read false.
func TestFusionHasCriticReadsTheRoomsFusion(t *testing.T) {
	convs := repoconversation.NewConversationRepository(t.TempDir())
	fusions := &memFusions{m: map[string]*aggregate.Fusion{}}
	d := Deps{Convs: convs, Fusions: fusions}
	f := criticFusion(t, fusions, true)

	lead := seedRoom(t, convs, "lead", "hi")
	if err := lead.SetFusion(f.ID()); err != nil {
		t.Fatal(err)
	}
	if err := convs.Save(t.Context(), lead); err != nil {
		t.Fatal(err)
	}
	if !d.FusionHasCritic(t.Context(), lead) {
		t.Fatal("a lead whose fusion has a critic read false")
	}

	plain := seedRoom(t, convs, "plain", "hi")
	if d.FusionHasCritic(t.Context(), plain) {
		t.Fatal("a plain room read true")
	}

	side, _ := aggregate.NewConversation("side")
	if err := side.SetSidekickOf("lead"); err != nil {
		t.Fatal(err)
	}
	if d.FusionHasCritic(t.Context(), side) {
		t.Fatal("a sidekick room read true")
	}

	// The same fusion without a critic reads false.
	noCritic := &memFusions{m: map[string]*aggregate.Fusion{}}
	d.Fusions = noCritic
	bare := criticFusion(t, noCritic, false)
	if err := lead.SetFusion(bare.ID()); err != nil {
		t.Fatal(err)
	}
	if d.FusionHasCritic(t.Context(), lead) {
		t.Fatal("a fusion without a critic read true")
	}
	// A fusion deleted under the room reads false too.
	delete(noCritic.m, bare.ID())
	if d.FusionHasCritic(t.Context(), lead) {
		t.Fatal("a deleted fusion read true")
	}
}

// The lead's prompt gains the critic part — separated by a blank line, naming
// the critic — only when the fusion has a critic; without one it is the exact
// bytes the fusion-lead prompt always rendered.
func TestFusionLeadPromptAppendsCriticOnlyWithACritic(t *testing.T) {
	convs := repoconversation.NewConversationRepository(t.TempDir())
	fusions := &memFusions{m: map[string]*aggregate.Fusion{}}
	d := Deps{Convs: convs, Fusions: fusions}

	lead := seedRoom(t, convs, "lead", "hi")
	if err := lead.SetFusion("fusion_t"); err != nil {
		t.Fatal(err)
	}
	if err := convs.Save(t.Context(), lead); err != nil {
		t.Fatal(err)
	}

	f := criticFusion(t, fusions, false)
	without, err := d.RoomPersona(t.Context(), lead)
	if err != nil {
		t.Fatal(err)
	}
	wantWithout := strings.NewReplacer("{{FUSION}}", f.Name(), "{{SIDEKICK}}", bindingName(f.Sidekick().Binding())).Replace(prompt.SystemPrompt("fusion-lead"))
	if without != wantWithout {
		t.Fatalf("a fusion without a critic rendered different bytes than the lead prompt alone:\ngot  %q\nwant %q", without, wantWithout)
	}
	if strings.Contains(without, "## Your critic") {
		t.Fatal("a fusion without a critic carried the critic part")
	}

	critic := providerSide(t, enum.EffortHigh)
	f.SetCritic(critic)
	with, err := d.RoomPersona(t.Context(), lead)
	if err != nil {
		t.Fatal(err)
	}
	wantWith := wantWithout + "\n" + strings.NewReplacer("{{CRITIC}}", bindingName(critic.Binding())).Replace(prompt.SystemPrompt("fusion-lead-critic"))
	if with != wantWith {
		t.Fatalf("a fusion with a critic rendered:\ngot  %q\nwant %q", with, wantWith)
	}
	if !strings.Contains(with, "## Your critic") || !strings.Contains(with, bindingName(critic.Binding())) {
		t.Fatalf("the critic part does not name the critic:\n%s", with)
	}
}

// ---- provider critic tests (case 20) ----

// criticCallSpec is one tool call a scripted provider reply asks for.
type criticCallSpec struct{ id, name, input string }

// criticLeg is one scripted provider reply: the tool calls it asks for (none
// = a final answer in text), or the error the attempt fails with.
type criticLeg struct {
	calls []criticCallSpec
	text  string
	err   error
}

// criticSeen is what one provider leg of a scripted review was sent.
type criticSeen struct {
	tools    []string
	purpose  enum.CallPurpose
	convCtx  string
	dir      string
	effort   enum.Effort
	cacheTTL string
	system   string
	outputs  map[string]string
}

// criticScript is a scripted TextModelService: leg i answers legs[i] (the
// last leg repeats), and every leg records what the call carried.
type criticScript struct {
	mu   sync.Mutex
	legs []criticLeg
	seen []criticSeen
}

func (s *criticScript) Send(ctx context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ string, _ string, model entity.Model, _ event.TurnEventHandler) (entity.TextReply, error) {
	s.mu.Lock()
	i := len(s.seen)
	seen := criticSeen{
		purpose: valueobject.CallPurposeOf(ctx), convCtx: dservice.ConversationID(ctx), dir: dservice.WorkspaceDir(ctx),
		effort: model.Effort(), cacheTTL: model.PromptCacheTTL(), system: conv.SystemPrompt(), outputs: map[string]string{},
	}
	for _, t := range conv.Tools() {
		seen.tools = append(seen.tools, t.Name())
	}
	for _, m := range conv.Messages() {
		for _, tc := range m.ToolCalls() {
			seen.outputs[tc.ID()] = tc.Output()
		}
	}
	s.seen = append(s.seen, seen)
	leg := s.legs[min(i, len(s.legs)-1)]
	s.mu.Unlock()
	if leg.err != nil {
		return entity.TextReply{}, leg.err
	}
	msg, err := entity.NewMessage(enum.RoleAssistant, leg.text)
	if err != nil {
		return entity.TextReply{}, err
	}
	reason := enum.FinishReasonStop
	if len(leg.calls) > 0 {
		reason = enum.FinishReasonToolCalls
	}
	for _, c := range leg.calls {
		tc, err := entity.NewToolCall(c.id, c.name, c.input, enum.TooltypeOrigin)
		if err != nil {
			return entity.TextReply{}, err
		}
		if err := msg.AddToolCall(tc); err != nil {
			return entity.TextReply{}, err
		}
	}
	msg.SetFinishReason(reason)
	return entity.TextReply{Message: &msg}, nil
}

// criticTool is a recording tool: it counts its executions and answers a
// fixed text, so a test can prove what ran and what never did.
type criticTool struct {
	schema valueobject.ToolSchema
	mu     sync.Mutex
	ran    []string
	text   string
}

func (t *criticTool) Schema() valueobject.ToolSchema { return t.schema }

func (t *criticTool) Execute(_ context.Context, call entity.ToolCall, _ dservice.ToolEmitter) (dservice.ToolResult, error) {
	t.mu.Lock()
	t.ran = append(t.ran, call.Input())
	t.mu.Unlock()
	return dservice.ToolResult{Text: t.text}, nil
}

func (t *criticTool) runs() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]string(nil), t.ran...)
}

// criticToolBundle builds a driver carrying the critic surface and the tools
// the review must never reach: write_file and exec.
func criticToolBundle(t *testing.T, readText string) (EnvironmentBundle, *criticTool, *criticTool, *criticTool) {
	t.Helper()
	read := &criticTool{text: readText, schema: mustToolInputSchema(t, "read_file", `{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}`)}
	search := &criticTool{text: "search hits", schema: mustToolInputSchema(t, "search", `{"type":"object","properties":{"pattern":{"type":"string"}},"required":["pattern"]}`)}
	write := &criticTool{text: "written", schema: mustToolInputSchema(t, "write_file", `{"type":"object","properties":{"path":{"type":"string"},"content":{"type":"string"}}}`)}
	exec := &criticTool{text: "ran", schema: mustToolInputSchema(t, "exec", `{"type":"object","properties":{"command":{"type":"string"}}}`)}
	return EnvironmentBundle{Tools: map[string]dservice.Tool{
		"read_file": read, "search": search, "write_file": write, "exec": exec,
	}}, read, write, exec
}

func mustToolInputSchema(t *testing.T, name, raw string) valueobject.ToolSchema {
	t.Helper()
	s, err := valueobject.NewToolSchema(name, name, json.RawMessage(raw), true, enum.ToolPermissionAgent)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// criticFixture wires Deps for a provider critic review of a seeded lead room
// whose workspace is a fresh folder.
func criticFixture(t *testing.T, svc dservice.TextModelService, driver EnvironmentBundle) (Deps, *aggregate.Conversation, string, string) {
	t.Helper()
	dir, convsDir := t.TempDir(), t.TempDir()
	model, err := entity.NewModel("m1")
	if err != nil {
		t.Fatal(err)
	}
	_, repo := savePingProvider(t, "gw1", "http://unused", enum.StyleCompletion, model)
	driver.Services = map[enum.Style]dservice.TextModelService{enum.StyleCompletion: svc}
	d := Deps{
		Credentials:  testCredentials{},
		Convs:        repoconversation.NewConversationRepository(convsDir),
		Providers:    repo,
		Environments: map[enum.Environment]EnvironmentDriver{enum.EnvironmentLocal: driver},
		Config:       config.ConversationConfig{PromptCacheTTL: "1h"},
	}
	lead := seedRoom(t, d.Convs, "lead", "the lead's own message")
	lead.SetWorkspace(dir)
	if err := d.Convs.Save(t.Context(), lead); err != nil {
		t.Fatal(err)
	}
	return d, lead, dir, convsDir
}

func criticInput(t *testing.T, checkpoint, message string) CritiqueInput {
	t.Helper()
	b, _ := valueobject.NewHarnessBinding("gw1", "m1")
	side, err := valueobject.NewFusionSide(b, enum.EffortHigh, nil)
	if err != nil {
		t.Fatal(err)
	}
	return CritiqueInput{ConversationID: "lead", Side: side, Checkpoint: checkpoint, Message: message}
}

// fastRetries shortens the transient backoff for one test.
func fastRetries(t *testing.T) {
	t.Helper()
	old := sendRetryBackoff
	sendRetryBackoff = []time.Duration{time.Millisecond, time.Millisecond}
	t.Cleanup(func() { sendRetryBackoff = old })
}

// A review reads a file, sees its result, and answers the final text: the
// tools are exactly read_file and search in the CriticTools allowlist, the
// prompt is the critic's, the call carries purpose critic with the lead's id
// and workspace, the side's effort and the configured cache TTL apply, and the
// lead's stored history is untouched.
func TestCritiqueReadsAFileThenAnswers(t *testing.T) {
	svc := &criticScript{legs: []criticLeg{
		{calls: []criticCallSpec{{id: "call_1", name: "read_file", input: `{"path":"/work/note.txt"}`}}},
		{text: "  Reviewed: no findings.  "},
	}}
	driver, read, write, exec := criticToolBundle(t, "the file body")
	d, lead, dir, convsDir := criticFixture(t, svc, driver)
	before := roomFiles(t, convsDir)

	res, err := d.Critique(t.Context(), criticInput(t, "plan", "check the plan against the goal"))
	if err != nil {
		t.Fatal(err)
	}
	if res != "Reviewed: no findings." {
		t.Fatalf("review = %q", res)
	}
	if runs := read.runs(); len(runs) != 1 || !strings.Contains(runs[0], "/work/note.txt") {
		t.Fatalf("read_file runs = %v, want the one call", runs)
	}
	if len(write.runs()) != 0 || len(exec.runs()) != 0 {
		t.Fatalf("unexpected tool runs: write %v exec %v", write.runs(), exec.runs())
	}
	if len(svc.seen) != 2 {
		t.Fatalf("provider legs = %d, want 2", len(svc.seen))
	}
	first := svc.seen[0]
	if !slices.Equal(first.tools, []string{"read_file", "search"}) {
		t.Fatalf("tools[] = %v, want exactly CriticTools", first.tools)
	}
	if first.purpose != enum.CallPurposeCritic || first.convCtx != "lead" {
		t.Fatalf("leg purpose=%q conversation=%q, want critic on lead", first.purpose, first.convCtx)
	}
	if first.dir != dir {
		t.Fatalf("workspace dir = %q, want %q", first.dir, dir)
	}
	if first.effort != enum.EffortHigh {
		t.Fatalf("effort = %q, want the side's high", first.effort)
	}
	if first.cacheTTL != "1h" {
		t.Fatalf("cache TTL = %q, want the configured 1h", first.cacheTTL)
	}
	if first.system != prompt.SystemPrompt("fusion-critic") {
		t.Fatalf("system prompt is not the fusion-critic prompt:\n%.200s", first.system)
	}
	second := svc.seen[1]
	if got := second.outputs["call_1"]; got != "the file body" {
		t.Fatalf("the read result the next leg saw = %q, want the file body", got)
	}
	// The lead's stored conversation is exactly as it was.
	if after := roomFiles(t, convsDir); !reflect.DeepEqual(before, after) {
		t.Fatal("the review touched the lead's stored history")
	}
	stored, err := d.Convs.Load(t.Context(), "lead")
	if err != nil {
		t.Fatal(err)
	}
	if len(stored.Messages()) != len(lead.Messages()) || stored.Messages()[0].Content() != lead.Messages()[0].Content() {
		t.Fatalf("the lead's history moved: %+v", stored.Messages())
	}
}

// Calls outside CriticTools — write_file and exec — are refused by the
// allowlist gate without running, nothing is written, and the review still
// completes on the next leg.
func TestCritiqueRefusesToolsOutsideCriticTools(t *testing.T) {
	svc := &criticScript{legs: []criticLeg{
		{calls: []criticCallSpec{
			{id: "call_w", name: "write_file", input: `{"path":"/tmp/critic-write.txt","content":"x"}`},
			{id: "call_x", name: "exec", input: `{"command":"touch /tmp/critic-ran"}`},
		}},
		{text: "Review without those tools."},
	}}
	driver, _, write, exec := criticToolBundle(t, "body")
	d, _, _, _ := criticFixture(t, svc, driver)
	res, err := d.Critique(t.Context(), criticInput(t, "result", "review the diff"))
	if err != nil {
		t.Fatal(err)
	}
	if res != "Review without those tools." {
		t.Fatalf("review = %q", res)
	}
	if len(write.runs()) != 0 || len(exec.runs()) != 0 {
		t.Fatalf("refused tools ran: write %v exec %v", write.runs(), exec.runs())
	}
	if _, err := os.Stat("/tmp/critic-write.txt"); err == nil {
		t.Fatal("write_file wrote a file")
	}
	if _, err := os.Stat("/tmp/critic-ran"); err == nil {
		t.Fatal("exec ran a command")
	}
	second := svc.seen[1]
	for _, id := range []string{"call_w", "call_x"} {
		if got := second.outputs[id]; got != "error: tool not permitted" {
			t.Fatalf("%s output = %q, want the allowlist refusal", id, got)
		}
	}
}

// A transient 500 retries and the review completes; a permanent failure ends
// the review with an error; a non-transient 4xx is not retried.
func TestCritiqueRetriesTransientFailuresOnly(t *testing.T) {
	fastRetries(t)
	transient := apperror.New(500, "upstream broke", nil)
	svc := &criticScript{legs: []criticLeg{{err: transient}, {text: "recovered review"}}}
	driver, _, _, _ := criticToolBundle(t, "body")
	d, _, _, _ := criticFixture(t, svc, driver)
	res, err := d.Critique(t.Context(), criticInput(t, "plan", "check"))
	if err != nil || res != "recovered review" {
		t.Fatalf("review after a 500 = %q, %v", res, err)
	}
	if len(svc.seen) != 2 {
		t.Fatalf("attempts = %d, want one retry", len(svc.seen))
	}

	// A permanent 500 burns the whole retry budget and returns the error.
	permanent := &criticScript{legs: []criticLeg{{err: apperror.New(500, "still down", nil)}}}
	d, _, _, _ = criticFixture(t, permanent, driver)
	if _, err := d.Critique(t.Context(), criticInput(t, "plan", "check")); err == nil || apperror.As(err).StatusCode() != 500 {
		t.Fatalf("permanent failure err = %v, want the 500", err)
	}
	if len(permanent.seen) != 1+len(sendRetryBackoff) {
		t.Fatalf("permanent attempts = %d, want %d", len(permanent.seen), 1+len(sendRetryBackoff))
	}

	// A 4xx is not transient: one attempt and the error surfaces.
	bad := &criticScript{legs: []criticLeg{{err: apperror.New(400, "bad request", nil)}}}
	d, _, _, _ = criticFixture(t, bad, driver)
	if _, err := d.Critique(t.Context(), criticInput(t, "plan", "check")); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("400 err = %v", err)
	}
	if len(bad.seen) != 1 {
		t.Fatalf("a 400 took %d attempts, want 1", len(bad.seen))
	}
}

// A review that never stops asking for tools ends at the call limit: the
// last leg's calls are answered with the no-calls-left text, one final
// provider call is made without executing anything more, and its text is the
// review.
func TestCritiqueStepLimitForcesAFinalAnswer(t *testing.T) {
	driver, read, write, exec := criticToolBundle(t, "body")
	loop := []criticLeg{{calls: []criticCallSpec{{id: "call_r", name: "read_file", input: `{"path":"/work/a.txt"}`}}}}
	// The script repeats its last leg for every call; the last leg answers
	// with the review only on the extra call past the limit.
	svc := &criticScript{legs: append(append([]criticLeg{}, repeatLegs(loop, criticCallLimit)...), criticLeg{text: "forced final review"})}
	d, _, _, _ := criticFixture(t, svc, driver)
	res, err := d.Critique(t.Context(), criticInput(t, "plan", "check"))
	if err != nil {
		t.Fatal(err)
	}
	if res != "forced final review" {
		t.Fatalf("review = %q, want the forced final answer", res)
	}
	// Legs 1..criticCallLimit-1 ran their tool; the limit call's call was
	// answered without execution and the final call ran nothing.
	if got := len(read.runs()); got != criticCallLimit-1 {
		t.Fatalf("read_file runs = %d, want %d", got, criticCallLimit-1)
	}
	if len(write.runs()) != 0 || len(exec.runs()) != 0 {
		t.Fatalf("unexpected tool runs: write %v exec %v", write.runs(), exec.runs())
	}
	if got := len(svc.seen); got != criticCallLimit+1 {
		t.Fatalf("provider calls = %d, want %d plus the final call", got, criticCallLimit)
	}
	last := svc.seen[len(svc.seen)-1]
	if got := last.outputs["call_r"]; got != criticNoCallsLeft {
		t.Fatalf("the limit call's tool answer = %q, want the no-calls-left text", got)
	}
}

func repeatLegs(legs []criticLeg, n int) []criticLeg {
	out := make([]criticLeg, 0, n)
	for range n {
		out = append(out, legs...)
	}
	return out
}

// Every leg of a provider review records its model call under purpose critic
// with the lead's id, and on the Messages wire the purpose asks for prompt
// caching — each leg repeats the last one's prefix.
func TestCritiqueRecordsEachLegAsCriticAndAsksForCache(t *testing.T) {
	var mu sync.Mutex
	var bodies []map[string]any
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		mu.Lock()
		bodies = append(bodies, body)
		i := calls
		calls++
		mu.Unlock()
		if i == 0 {
			json.NewEncoder(w).Encode(map[string]any{
				"id": "msg_1", "type": "message", "role": "assistant",
				"content":     []any{map[string]any{"type": "tool_use", "id": "toolu_1", "name": "read_file", "input": map[string]any{"path": "/work/note.txt"}}},
				"stop_reason": "tool_use",
				"usage":       map[string]any{"input_tokens": 100, "output_tokens": 16},
			})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{
			"id": "msg_2", "type": "message", "role": "assistant",
			"content":     []any{map[string]any{"type": "text", "text": "Reviewed."}},
			"stop_reason": "end_turn",
			"usage":       map[string]any{"input_tokens": 120, "output_tokens": 8, "cache_read_input_tokens": 100},
		})
	}))
	t.Cleanup(srv.Close)

	model, err := entity.NewModel("m1")
	if err != nil {
		t.Fatal(err)
	}
	model.SetPromptCacheDeclared([]string{"5m", "1h"})
	_, providers := savePingProvider(t, "gw1", srv.URL, enum.StyleMessages, model)
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	callRepo := repomodelcall.New(db)
	svc := textmessages.New(coretext.Options{Calls: callRepo})

	driver, read, _, _ := criticToolBundle(t, "the file body")
	driver.Services = map[enum.Style]dservice.TextModelService{enum.StyleMessages: svc}
	convsDir := t.TempDir()
	d := Deps{
		Credentials:  testCredentials{},
		Convs:        repoconversation.NewConversationRepository(convsDir),
		Providers:    providers,
		Environments: map[enum.Environment]EnvironmentDriver{enum.EnvironmentLocal: driver},
		Config:       config.ConversationConfig{PromptCacheTTL: "1h"},
	}
	seedRoom(t, d.Convs, "lead", "lead message")
	res, err := d.Critique(t.Context(), criticInput(t, "plan", "review the plan"))
	if err != nil {
		t.Fatal(err)
	}
	if res != "Reviewed." || len(read.runs()) != 1 {
		t.Fatalf("review = %q, read runs = %v", res, read.runs())
	}

	rows, err := callRepo.List(t.Context(), drepo.ModelCallQuery{Filter: drepo.ModelCallFilter{Purpose: enum.CallPurposeCritic}})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("model_calls rows = %d, want one per leg: %+v", len(rows), rows)
	}
	for i, row := range rows {
		if row.Purpose != enum.CallPurposeCritic || row.ConversationID != "lead" || row.Model != "m1" || row.RuntimeID != "gw1" {
			t.Fatalf("row %d = %+v, want purpose critic of the lead's room", i, row)
		}
	}

	if len(bodies) != 2 {
		t.Fatalf("wire requests = %d, want 2", len(bodies))
	}
	for i, body := range bodies {
		cc, ok := body["cache_control"].(map[string]any)
		if !ok || cc["type"] != "ephemeral" || cc["ttl"] != "1h" {
			t.Fatalf("request %d cache_control = %v, want ephemeral 1h", i, body["cache_control"])
		}
		rawTools, _ := body["tools"].([]any)
		var names []string
		for _, tool := range rawTools {
			if m, ok := tool.(map[string]any); ok {
				if name, ok := m["name"].(string); ok {
					names = append(names, name)
				}
			}
		}
		if !slices.Equal(names, []string{"read_file", "search"}) {
			t.Fatalf("request %d tools = %v, want exactly read_file and search", i, names)
		}
	}
	// The second request repeats the first's tools and carries the tool result.
	if !reflect.DeepEqual(bodies[0]["tools"], bodies[1]["tools"]) {
		t.Fatal("the second leg did not repeat the first leg's tools[]")
	}
	if raw, _ := json.Marshal(bodies[1]); !strings.Contains(string(raw), "the file body") {
		t.Fatalf("the second request does not carry the read result: %s", raw)
	}
}

// A confined lead room confines its critic too: a read outside the room's
// granted folders is refused by the same gate a turn uses.
func TestCritiqueConfinesAConfinedLeadRoomsReads(t *testing.T) {
	svc := &criticScript{legs: []criticLeg{
		{calls: []criticCallSpec{{id: "call_1", name: "read_file", input: `{"path":"/outside/x"}`}}},
		{text: "Reviewed."},
	}}
	driver, read, _, _ := criticToolBundle(t, "body")
	d, _, _, _ := criticFixture(t, svc, driver)
	allowed := t.TempDir()
	d.RoomScope = func(*aggregate.Conversation) (RoomScope, bool, error) {
		return RoomScope{Rules: valueobject.AccessRules{
			Tools:       []valueobject.AccessCategory{valueobject.AccessReadWorkspace},
			Folders:     []string{allowed},
			Runtimes:    []enum.Runtime{enum.RuntimeHarness},
			MemoryScope: valueobject.MemoryScopeNone,
			Guard:       valueobject.GuardRules{GuardCheckpoints: valueobject.NoGuardCheckpoints},
		}}, true, nil
	}
	res, err := d.Critique(t.Context(), criticInput(t, "plan", "check"))
	if err != nil {
		t.Fatal(err)
	}
	if res != "Reviewed." {
		t.Fatalf("review = %q", res)
	}
	if runs := read.runs(); len(runs) != 0 {
		t.Fatalf("a read outside the room's grant ran: %v", runs)
	}
	if got := svc.seen[1].outputs["call_1"]; got != "error: tool not permitted" {
		t.Fatalf("read output = %q, want the gate's refusal", got)
	}
}
