package job

import (
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// resumeJob binds a Resume the way the socket path does: web origin, the
// scripted provider, and a fact surface that records what the turn
// publishes.
func resumeJob(t *testing.T, d Deps) (*Resume, *factSurface) {
	t.Helper()
	surface := &factSurface{turnID: "t_1"}
	d.TurnSurface = surface
	j := &Resume{Deps: d, Ctx: t.Context(), ProviderID: "gw1", ModelID: "m1",
		Opts: SendOptions{Origin: valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}}}
	j.Bind("room", nil)
	return j, surface
}

// setOutcome records the room's last-turn outcome the way a finished turn
// leaves it: the terminal word plus, for a failure, its record.
func setOutcome(t *testing.T, d Deps, terminal string, fail bool) {
	t.Helper()
	conv, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	if fail {
		conv.Fail(valueobject.TurnFailure{Message: "provider down", At: time.Now()})
	} else {
		conv.SetTerminal(terminal)
	}
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
}

// appendLine adds a message to the room the way the store does: the
// aggregate append, the meta save, then the JSONL record.
func appendLine(t *testing.T, d Deps, m entity.Message) {
	t.Helper()
	conv, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	conv.Append(m)
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Convs.AppendMessage(t.Context(), "room", m); err != nil {
		t.Fatal(err)
	}
}

// appendAssistant adds an assistant line to the room — the partial reply a
// failed attempt can leave, or the answer a completed one produced.
func appendAssistant(t *testing.T, d Deps, text string) {
	t.Helper()
	m, err := entity.NewMessage(enum.RoleAssistant, text)
	if err != nil {
		t.Fatal(err)
	}
	m.SetFinishReason(enum.FinishReasonStop)
	appendLine(t, d, m)
}

// A failed turn with no partial reply resumes and its answer is captured
// for delivery exactly once — the receipt dedupe lives downstream.
func TestResumeFailedTurnWithoutPartialAccepted(t *testing.T) {
	dir := t.TempDir()
	svc := &scriptedTurn{}
	contacts := &fakeContactAccess{adm: admittedContact(contactRules(dir))}
	d := contactJobDeps(t, svc, contacts, dir)
	setOutcome(t, d, "", true)

	line, err := entity.NewUserMessage(valueobject.UserInput{Text: "contact asks", Chat: channelSource()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Convs.AppendMessage(t.Context(), "room", line); err != nil {
		t.Fatal(err)
	}

	j, surface := resumeJob(t, d)
	if err := j.Execute(t.Context()); err != nil {
		t.Fatal(err)
	}
	fact := surface.last(t)
	if fact.Channel == nil || fact.Channel.ReplyText != "done" {
		t.Fatalf("channel reply = %+v, want the resumed answer", fact.Channel)
	}
	if svc.calls == 0 {
		t.Fatal("the failed turn's resume never reached the provider")
	}
}

// A failed attempt that left partial text is still resumable: the gate
// reads the recorded outcome, not the presence of assistant text.
func TestResumeFailedTurnWithPartialTextAccepted(t *testing.T) {
	dir := t.TempDir()
	svc := &scriptedTurn{}
	contacts := &fakeContactAccess{adm: admittedContact(contactRules(dir))}
	d := contactJobDeps(t, svc, contacts, dir)
	appendAssistant(t, d, "partial answer")
	setOutcome(t, d, "", true)

	j, _ := resumeJob(t, d)
	if err := j.Execute(t.Context()); err != nil {
		t.Fatalf("resume of a failed turn with partial text = %v", err)
	}
	if svc.calls == 0 {
		t.Fatal("the resume never reached the provider")
	}
}

// A turn that completed already has its answer: resume is refused with a
// conflict before any state change — no provider call, no new line, no
// channel fact for delivery.
func TestResumeAnsweredTurnRefused(t *testing.T) {
	dir := t.TempDir()
	svc := &scriptedTurn{}
	contacts := &fakeContactAccess{adm: admittedContact(contactRules(dir))}
	d := contactJobDeps(t, svc, contacts, dir)
	appendAssistant(t, d, "the answer")
	setOutcome(t, d, "completed", false)

	before, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	want := len(before.Messages())

	j, surface := resumeJob(t, d)
	err = j.Execute(t.Context())
	if err == nil {
		t.Fatal("resume of an answered turn was accepted")
	}
	if ae := apperror.As(err); ae.StatusCode() != 409 || ae.Error() != "this turn already has an answer; only a failed turn can be retried" {
		t.Fatalf("resume error = %v, want 409 with the contract message", err)
	}
	if svc.calls != 0 {
		t.Fatalf("provider called %d times on a refused resume", svc.calls)
	}
	if contacts.authorized != 0 || contacts.claims != 0 {
		t.Fatalf("contact access ran on a refused resume: authorized=%d claims=%d", contacts.authorized, contacts.claims)
	}
	after, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	if got := len(after.Messages()); got != want {
		t.Fatalf("messages = %d, want %d — a refused resume wrote history", got, want)
	}
	fact := surface.last(t)
	if fact.Channel != nil {
		t.Fatalf("refused resume published a channel fact: %+v", fact.Channel)
	}
	if fact.Resolution != enum.TurnFactNoneBeforeLoad {
		t.Fatalf("refused resume published resolution %q, want none-before-load — hooks must not read it as a runtime failure", fact.Resolution)
	}
}

// A completed turn refuses only when its input was answered. Input that
// landed after it — a queued send, a line whose turn never ran — has no
// reply yet, and resume is the path that delivers it.
func TestResumeCompletedTurnWithPendingInputAccepted(t *testing.T) {
	dir := t.TempDir()
	svc := &scriptedTurn{}
	contacts := &fakeContactAccess{adm: admittedContact(contactRules(dir))}
	d := contactJobDeps(t, svc, contacts, dir)
	appendAssistant(t, d, "the answer")
	setOutcome(t, d, "completed", false)

	pending, err := entity.NewUserMessage(valueobject.UserInput{Text: "queued follow-up"})
	if err != nil {
		t.Fatal(err)
	}
	appendLine(t, d, pending)

	j, _ := resumeJob(t, d)
	if err := j.Execute(t.Context()); err != nil {
		t.Fatalf("resume with a pending input = %v", err)
	}
	if svc.calls == 0 {
		t.Fatal("the pending input's resume never reached the provider")
	}
}

// The same refusal on a channel-origin turn: nothing is re-authorized,
// no channel fact is published, so no chat can receive a second answer.
func TestResumeAnsweredChannelTurnRefused(t *testing.T) {
	dir := t.TempDir()
	svc := &scriptedTurn{}
	contacts := &fakeContactAccess{adm: admittedContact(contactRules(dir))}
	d := contactJobDeps(t, svc, contacts, dir)

	line, err := entity.NewUserMessage(valueobject.UserInput{Text: "contact asks", Chat: channelSource()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Convs.AppendMessage(t.Context(), "room", line); err != nil {
		t.Fatal(err)
	}
	appendAssistant(t, d, "the answer")
	setOutcome(t, d, "completed", false)

	j, surface := resumeJob(t, d)
	err = j.Execute(t.Context())
	if err == nil {
		t.Fatal("resume of an answered channel turn was accepted")
	}
	if ae := apperror.As(err); ae.StatusCode() != 409 {
		t.Fatalf("resume error = %v, want 409", err)
	}
	if contacts.authorized != 0 || contacts.claims != 0 {
		t.Fatalf("contact access ran on a refused resume: authorized=%d claims=%d", contacts.authorized, contacts.claims)
	}
	fact := surface.last(t)
	if fact.Channel != nil {
		t.Fatalf("refused resume published a channel fact: %+v", fact.Channel)
	}
	if fact.Resolution != enum.TurnFactNoneBeforeLoad {
		t.Fatalf("refused resume published resolution %q, want none-before-load", fact.Resolution)
	}
}
