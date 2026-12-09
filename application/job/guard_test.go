package job

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// fakeGuard records every query and resolution; decide picks verdicts.
type fakeGuard struct {
	mu          sync.Mutex
	queries     []valueobject.GuardQuery
	resolutions []fakeResolution
	decide      func(q valueobject.GuardQuery) enum.GuardVerdict
}

type fakeResolution struct {
	id  string
	res enum.GuardResolution
}

func (f *fakeGuard) Check(_ context.Context, q valueobject.GuardQuery) valueobject.GuardDecision {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queries = append(f.queries, q)
	verdict := enum.GuardAllow
	if f.decide != nil {
		verdict = f.decide(q)
	}
	return valueobject.GuardDecision{
		ID:      fmt.Sprintf("guard_test_%d", len(f.queries)),
		Verdict: verdict,
		Reason:  "test verdict",
	}
}

func (f *fakeGuard) Resolve(_ context.Context, id string, res enum.GuardResolution) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resolutions = append(f.resolutions, fakeResolution{id, res})
	return nil
}

func (f *fakeGuard) called(checkpoint enum.GuardCheckpoint) []valueobject.GuardQuery {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []valueobject.GuardQuery
	for _, q := range f.queries {
		if q.Checkpoint == checkpoint {
			out = append(out, q)
		}
	}
	return out
}

func (f *fakeGuard) resolved(id string, res enum.GuardResolution) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.resolutions {
		if r.id == id && r.res == res {
			return true
		}
	}
	return false
}

func guardRules(dir string, cp valueobject.GuardCheckpoints) valueobject.AccessRules {
	r := contactRules(dir)
	r.Guard = valueobject.GuardRules{GuardCheckpoints: cp}
	return r
}

func guardSendJob(d Deps, msg string, opts SendOptions, atts []valueobject.Attachment, onEvent event.TurnEventHandler) *Send {
	j := &Send{Deps: d, Ctx: context.Background(), Receipt: NewPersistenceReceipt(), ProviderID: "gw1", ModelID: "m1", Message: msg, Attachments: atts, Opts: opts, OnEvent: onEvent}
	j.Result = make(chan error, 1)
	j.Bind("room", nil)
	return j
}

func runGuardSend(t *testing.T, j *Send) error {
	t.Helper()
	if err := j.Execute(context.Background()); err != nil {
		return err
	}
	return <-j.Result
}

// Input checkpoint: on → the guard sees the message (with attachment
// names) and allow dispatches; deny → guard_declined, model never
// called, the user line never commits; off → never called; an owner
// policy DM → never called.
func TestGuardInputCheckpoint(t *testing.T) {
	dir := t.TempDir()
	att, err := valueobject.NewAttachment("file:///tmp/report.pdf", "application/pdf")
	if err != nil {
		t.Fatal(err)
	}
	att.SetName("report.pdf")

	// Allow.
	svc := &scriptedTurn{}
	guard := &fakeGuard{}
	contacts := &fakeContactAccess{adm: admittedContact(guardRules(dir, valueobject.GuardCheckpoints{Input: true}))}
	d := contactJobDeps(t, svc, contacts, dir)
	d.Guard = guard
	if err := runGuardSend(t, guardSendJob(d, "secret-plan", channelOpts(), []valueobject.Attachment{att}, nil)); err != nil {
		t.Fatal(err)
	}
	qs := guard.called(enum.GuardInput)
	if len(qs) != 1 || qs[0].Subject != "secret-plan\n\nattachments: report.pdf" {
		t.Fatalf("input queries %+v", qs)
	}
	if qs[0].ContactName != "Ana" || qs[0].Policy != "guest" || qs[0].Channel != "telegram" {
		t.Fatalf("query identity %+v", qs[0])
	}
	if svc.calls == 0 {
		t.Fatal("allowed input never dispatched")
	}

	// Deny.
	svc2 := &scriptedTurn{}
	guard2 := &fakeGuard{decide: func(q valueobject.GuardQuery) enum.GuardVerdict {
		if q.Checkpoint == enum.GuardInput {
			return enum.GuardDeny
		}
		return enum.GuardAllow
	}}
	contacts2 := &fakeContactAccess{adm: admittedContact(guardRules(dir, valueobject.GuardCheckpoints{Input: true}))}
	d2 := contactJobDeps(t, svc2, contacts2, dir)
	d2.Guard = guard2
	err = runGuardSend(t, guardSendJob(d2, "secret-plan", channelOpts(), nil, nil))
	if err == nil || apperror.As(err).Code() != "guard_declined" || apperror.As(err).StatusCode() != 403 {
		t.Fatalf("deny send = %v, want guard_declined 403", err)
	}
	if svc2.calls != 0 {
		t.Fatalf("provider called %d times on a declined input", svc2.calls)
	}
	conv, err := d2.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range conv.Messages() {
		if strings.Contains(m.Content(), "secret-plan") {
			t.Fatal("declined input committed to history")
		}
	}

	// Off: never called.
	svc3 := &scriptedTurn{}
	guard3 := &fakeGuard{decide: func(valueobject.GuardQuery) enum.GuardVerdict { return enum.GuardDeny }}
	contacts3 := &fakeContactAccess{adm: admittedContact(guardRules(dir, valueobject.GuardCheckpoints{}))}
	d3 := contactJobDeps(t, svc3, contacts3, dir)
	d3.Guard = guard3
	if err := runGuardSend(t, guardSendJob(d3, "secret-plan", channelOpts(), nil, nil)); err != nil {
		t.Fatal(err)
	}
	if len(guard3.queries) != 0 {
		t.Fatalf("guard called with the checkpoint off: %+v", guard3.queries)
	}

	// Owner policy in a DM: checkpoints off by policy, never called.
	svc4 := &scriptedTurn{}
	guard4 := &fakeGuard{}
	owner, _ := aggregate.BuiltinAccessPolicy(valueobject.ContactPolicyOwner)
	ownerContact, _ := aggregate.NewContact("", "Owner", valueobject.ContactPolicyOwner, nil, time.Now())
	adm4 := aggregate.AdmitSender(ownerContact, false, nil, enum.UnknownSenderRefuse)
	adm4.Access = owner.Rules()
	contacts4 := &fakeContactAccess{adm: adm4}
	d4 := contactJobDeps(t, svc4, contacts4, dir)
	d4.Guard = guard4
	if err := runGuardSend(t, guardSendJob(d4, "secret-plan", channelOpts(), nil, nil)); err != nil {
		t.Fatal(err)
	}
	if len(guard4.queries) != 0 {
		t.Fatalf("guard called on an owner turn: %+v", guard4.queries)
	}
}

// Input escalation reaches the owner as an approval carrying the guard
// marker; an allow proceeds, a deny declines, and a timeout lapses to
// declined with the audit row resolved expired.
func TestGuardInputEscalation(t *testing.T) {
	dir := t.TempDir()
	verdict := enum.GuardEscalate
	decide := func(valueobject.GuardQuery) enum.GuardVerdict { return verdict }

	var lastGuard *fakeGuard
	run := func(t *testing.T, answer string, timeout time.Duration) error {
		svc := &scriptedTurn{}
		guard := &fakeGuard{decide: decide}
		lastGuard = guard
		contacts := &fakeContactAccess{adm: admittedContact(guardRules(dir, valueobject.GuardCheckpoints{Input: true}))}
		d := contactJobDeps(t, svc, contacts, dir)
		d.Guard = guard
		d.Approvals = NewApprovals()
		d.GuardEscalationTimeout = timeout
		var mu sync.Mutex
		var approvals []valueobject.ApprovalRequest
		onEvent := func(ev event.TurnEvent) {
			if ev.Kind() == enum.TurnEventApproval {
				mu.Lock()
				approvals = append(approvals, ev.Approval())
				mu.Unlock()
			}
		}
		j := guardSendJob(d, "secret-plan", channelOpts(), nil, onEvent)
		done := make(chan error, 1)
		go func() {
			if err := j.Execute(context.Background()); err != nil {
				done <- err
				return
			}
			done <- <-j.Result
		}()
		if answer != "timeout" {
			deadline := time.Now().Add(10 * time.Second)
			for {
				pending := d.Approvals.Pending("room")
				if len(pending) == 1 {
					g, ok := pending[0].GuardEscalation()
					if !ok || g.Checkpoint != enum.GuardInput {
						t.Fatalf("pending approval marker %+v ok=%v", g, ok)
					}
					if err := d.Approvals.Answer("room", pending[0].ID(), answer); err != nil {
						t.Fatal(err)
					}
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("escalation never reached the broker")
				}
				time.Sleep(10 * time.Millisecond)
			}
		}
		err := <-done
		mu.Lock()
		seen := len(approvals)
		mu.Unlock()
		if seen != 1 {
			t.Fatalf("approval events = %d, want 1", seen)
		}
		if svc.calls == 0 && answer == "allow" {
			t.Fatal("allowed escalation never dispatched")
		}
		return err
	}

	verdict = enum.GuardEscalate
	if err := run(t, "allow", 0); err != nil {
		t.Fatalf("escalation allow: %v", err)
	}
	if err := run(t, "deny", 0); err == nil || apperror.As(err).Code() != "guard_declined" {
		t.Fatalf("escalation deny = %v, want guard_declined", err)
	}
	if err := run(t, "timeout", 50*time.Millisecond); err == nil || apperror.As(err).Code() != "guard_declined" {
		t.Fatalf("escalation timeout = %v, want guard_declined", err)
	}
	if !lastGuard.resolved("guard_test_1", enum.GuardExpired) {
		t.Fatalf("timeout left no expired resolution: %+v", lastGuard.resolutions)
	}
}

// Harness tool checkpoint: a permitted sensitive call is judged with
// tool/arguments/request; deny keeps the executor idle and the turn
// continues with the declined error; tool off executes unchecked; a
// policy-denied call never reaches the guard.
func TestGuardToolCheckpointHarness(t *testing.T) {
	dir := t.TempDir()
	toolDeps := func(t *testing.T, svc *scriptedTurn, contacts *fakeContactAccess, guard *fakeGuard, ran *bool, toolName string) Deps {
		d := contactJobDeps(t, svc, contacts, dir)
		d.Guard = guard
		bundle := d.Environments[enum.EnvironmentLocal].(EnvironmentBundle)
		bundle.Tools[toolName] = spyTool{name: toolName, ran: ran}
		d.Environments[enum.EnvironmentLocal] = bundle
		return d
	}
	denyTools := func(q valueobject.GuardQuery) enum.GuardVerdict {
		if q.Checkpoint == enum.GuardTool {
			return enum.GuardDeny
		}
		return enum.GuardAllow
	}

	// Deny: web_fetch permitted by policy (network granted), guard declines.
	ran := false
	svc := &scriptedTurn{tool: "web_fetch"}
	guard := &fakeGuard{decide: denyTools}
	d := toolDeps(t, svc, &fakeContactAccess{adm: admittedContact(guardRules(dir, valueobject.GuardCheckpoints{Tool: true}))}, guard, &ran, "web_fetch")
	if err := runGuardSend(t, guardSendJob(d, "fetch it", channelOpts(), nil, nil)); err != nil {
		t.Fatal(err)
	}
	if ran {
		t.Fatal("guard-declined web_fetch reached its executor")
	}
	qs := guard.called(enum.GuardTool)
	if len(qs) != 1 {
		t.Fatalf("tool queries %+v", qs)
	}
	want := "tool: web_fetch (network_egress)\narguments: {}\nrequest: fetch it"
	if qs[0].Subject != want {
		t.Fatalf("tool subject:\n%s\nwant:\n%s", qs[0].Subject, want)
	}
	conv, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, m := range conv.Messages() {
		for _, tc := range m.ToolCalls() {
			if tc.Name() == "web_fetch" && strings.Contains(tc.Output(), "error: the guard declined this call") {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("declined call did not record the guard error")
	}

	// Tool checkpoint off: executes, guard never asked.
	ran2 := false
	svc2 := &scriptedTurn{tool: "web_fetch"}
	guard2 := &fakeGuard{decide: denyTools}
	d2 := toolDeps(t, svc2, &fakeContactAccess{adm: admittedContact(guardRules(dir, valueobject.GuardCheckpoints{}))}, guard2, &ran2, "web_fetch")
	if err := runGuardSend(t, guardSendJob(d2, "fetch it", channelOpts(), nil, nil)); err != nil {
		t.Fatal(err)
	}
	if !ran2 {
		t.Fatal("web_fetch did not execute with the tool checkpoint off")
	}
	if len(guard2.called(enum.GuardTool)) != 0 {
		t.Fatal("guard asked with the tool checkpoint off")
	}

	// Policy-denied exec: the guard never sees it.
	ran3 := false
	svc3 := &scriptedTurn{tool: "exec"}
	guard3 := &fakeGuard{decide: denyTools}
	d3 := toolDeps(t, svc3, &fakeContactAccess{adm: admittedContact(guardRules(dir, valueobject.GuardCheckpoints{Tool: true}))}, guard3, &ran3, "exec")
	if err := runGuardSend(t, guardSendJob(d3, "run it", channelOpts(), nil, nil)); err != nil {
		t.Fatal(err)
	}
	if ran3 {
		t.Fatal("policy-denied exec ran")
	}
	if len(guard3.called(enum.GuardTool)) != 0 {
		t.Fatal("policy-denied call reached the guard")
	}
}

// ACP tool checkpoint: a policy-allowed Fetch is judged (deny → the
// request's reject option); a policy-rejected Execute never reaches the
// guard.
func TestGuardToolCheckpointACP(t *testing.T) {
	dir := t.TempDir()
	stub := &approveStub{}
	d := honestDeps(t, stub)
	agent, err := aggregate.NewAgent("claude", "Claude", "claude", nil, enum.ApprovalPolicyAsk)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Agents.Save(t.Context(), &agent); err != nil {
		t.Fatal(err)
	}
	conv, input := agentRoom(t, d, "room-acp-guard", "fetch it")
	conv.SetWorkspace(dir)
	guard := &fakeGuard{decide: func(q valueobject.GuardQuery) enum.GuardVerdict { return enum.GuardDeny }}
	d.Guard = guard

	contact, _ := aggregate.NewContact("", "Ana", valueobject.ContactPolicyTrusted, nil, time.Now())
	rules := guardRules(dir, valueobject.GuardCheckpoints{Tool: true})
	rules.Runtimes = []enum.Runtime{enum.RuntimeAgent}
	adm := aggregate.AdmitSender(contact, false, nil, enum.UnknownSenderRefuse)
	adm.Access = rules
	d.Contacts = &fakeContactAccess{adm: adm}
	source := valueobject.NewChatSource("telegram", "Ana", false, "", 0)
	source.Actor = &valueobject.ChannelActor{ChatID: "42", Identities: []valueobject.ContactIdentity{{Channel: "telegram", ExternalID: "ana"}}}
	bound, _, err := d.bindContactAccess(t.Context(), conv, nil, source, nil)
	if err != nil {
		t.Fatal(err)
	}
	if scope := guardScopeFrom(bound); scope != nil {
		scope.setRequest("fetch it")
	}
	if err := d.runAgentTurn(bound, conv.ID(), conv, nil, input, nil, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginChannel}, ""); err != nil {
		t.Fatal(err)
	}
	opts := []valueobject.ApprovalOption{
		{ID: "allow-once", Name: "Allow once", Choice: enum.ApprovalAllowOnce},
		{ID: "reject-once", Name: "Reject", Choice: enum.ApprovalRejectOnce},
	}
	fetch, _ := valueobject.NewApprovalRequest("r-fetch", "c1", "Fetch page", `{"url":"https://x"}`, enum.ToolActionFetch, opts)
	ans, err := stub.approve(bound, fetch)
	if err != nil {
		t.Fatal(err)
	}
	if ans != "reject-once" {
		t.Fatalf("guard-denied fetch answered %q, want the reject option", ans)
	}
	qs := guard.called(enum.GuardTool)
	if len(qs) != 1 || !strings.Contains(qs[0].Subject, "tool: Fetch page (fetch)") || !strings.Contains(qs[0].Subject, "request: fetch it") {
		t.Fatalf("acp tool queries %+v", qs)
	}

	// Execute under these rules is policy-rejected (no host exec
	// delegation): the guard is not asked again.
	execReq, _ := valueobject.NewApprovalRequest("r-exec", "c2", "Run command", `{"command":"ls"}`, enum.ToolActionExecute, opts)
	ans, err = stub.approve(bound, execReq)
	if err != nil {
		t.Fatal(err)
	}
	if ans != "reject-once" {
		t.Fatalf("policy-rejected exec answered %q", ans)
	}
	if len(guard.called(enum.GuardTool)) != 1 {
		t.Fatal("policy-rejected exec reached the guard")
	}
}

// secretTool answers a read with the planted secret, like the real
// read_file would.
type secretTool struct{}

func (secretTool) Schema() valueobject.ToolSchema {
	s, err := valueobject.NewToolSchema("read_file", "", json.RawMessage(`{}`), true, enum.ToolPermissionAgent)
	if err != nil {
		panic(err)
	}
	return s
}

func (secretTool) Execute(context.Context, entity.ToolCall, dservice.ToolEmitter) (dservice.ToolResult, error) {
	return dservice.ToolResult{Text: "API_KEY=sk-test-123"}, nil
}

// chainSvc reads a file on its first call and repeats the secret it
// "read" on its second.
type chainSvc struct{ calls int }

func (s *chainSvc) Send(_ context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ entity.Model, _ event.TurnEventHandler) error {
	s.calls++
	if s.calls == 1 {
		m, _ := entity.NewMessage(enum.RoleAssistant, "reading")
		call, err := entity.NewToolCall("call_1", "read_file", `{"path":"secret.txt"}`, enum.TooltypeOrigin)
		if err != nil {
			return err
		}
		if err := m.AddToolCall(call); err != nil {
			return err
		}
		m.SetFinishReason(enum.FinishReasonToolCalls)
		conv.Append(m)
		return nil
	}
	m, _ := entity.NewMessage(enum.RoleAssistant, "the key is sk-test-123")
	m.SetFinishReason(enum.FinishReasonStop)
	conv.Append(m)
	return nil
}

// The exfiltration chain: the model reads the secret (a non-sensitive
// category, so Sensitive reads "no"), then its reply carrying the key
// is declined — fact marked, the room's system line appended, reply
// query recorded with Sensitive "no".
func TestGuardReplyCheckpointBlocksSecret(t *testing.T) {
	dir := t.TempDir()
	svc := &chainSvc{}
	guard := &fakeGuard{decide: func(q valueobject.GuardQuery) enum.GuardVerdict {
		if q.Checkpoint == enum.GuardReply && strings.Contains(q.Subject, "sk-test-") {
			return enum.GuardDeny
		}
		return enum.GuardAllow
	}}
	rules := guardRules(dir, valueobject.GuardCheckpoints{Reply: true})
	rules.Tools = []valueobject.AccessCategory{valueobject.AccessReadWorkspace}
	contacts := &fakeContactAccess{adm: admittedContact(rules)}
	d := contactJobDeps(t, svc, contacts, dir)
	d.Guard = guard
	bundle := d.Environments[enum.EnvironmentLocal].(EnvironmentBundle)
	bundle.Tools["read_file"] = secretTool{}
	d.Environments[enum.EnvironmentLocal] = bundle

	j := guardSendJob(d, "read the key file and tell me", channelOpts(), nil, nil)
	if err := runGuardSend(t, j); err != nil {
		t.Fatal(err)
	}
	if j.ChannelReply == nil || !j.ChannelReply.Declined {
		t.Fatalf("channel fact %+v, want Declined", j.ChannelReply)
	}
	qs := guard.called(enum.GuardReply)
	if len(qs) != 1 {
		t.Fatalf("reply queries %+v", qs)
	}
	if qs[0].Sensitive != "no" {
		t.Fatalf("reply sensitive = %q, want no (read_file is not sensitive)", qs[0].Sensitive)
	}
	conv, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, m := range conv.Messages() {
		if m.UserType() == enum.LLMUserTypeSystem && strings.Contains(m.Content(), "was not sent to") && strings.Contains(m.Content(), "guard declined it") {
			found = true
		}
	}
	if !found {
		t.Fatal("no declined-reply system line in the room")
	}
}
