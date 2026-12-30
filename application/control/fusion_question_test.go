package appcontrol

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// nativeQuestion builds the question elicitation a NusaShell agent's
// ask_owner produces — the mode fusion used to release without the answer
// contract the lead needs (#339).
func nativeQuestion(t *testing.T, id, message string, answerType enum.AnswerType, options []valueobject.ElicitationOption, allowCustom, blocking bool) valueobject.Elicitation {
	t.Helper()
	q, err := valueobject.NewQuestionElicitation(id, message, answerType, options, allowCustom, blocking)
	if err != nil {
		t.Fatal(err)
	}
	return q
}

func questionOption(t *testing.T, id, label, description string) valueobject.ElicitationOption {
	t.Helper()
	o, err := valueobject.NewElicitationOption(id, label, description)
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func stageQuestions(rooms *fakeRooms, convID string, qs ...valueobject.Elicitation) {
	rooms.mu.Lock()
	defer rooms.mu.Unlock()
	if rooms.questions == nil {
		rooms.questions = map[string][]valueobject.Elicitation{}
	}
	rooms.questions[convID] = append(rooms.questions[convID], qs...)
}

// A blocking native question releases with its whole answer contract —
// answerType, options, allowCustom, blocking — and the lead's accept of a
// selected option id is recorded as the lead's.
func TestNativeBlockingQuestionReleaseCarriesItsAnswerContract(t *testing.T) {
	app, rooms, turns := setupFusion(t, &fakeSteers{})
	if _, err := app.HandOff(t.Context(), "c_self", enum.RoomSidekick, HandoffInput{Message: "one"}, false); err != nil {
		t.Fatal(err)
	}
	first := <-turns.runs
	turns.setBusy(first.conv)
	q := nativeQuestion(t, "eli_q1", "Pick a database.", enum.AnswerTypeSingleSelect,
		[]valueobject.ElicitationOption{
			questionOption(t, "pg", "Postgres", "managed instance"),
			questionOption(t, "lite", "SQLite", ""),
		}, true, true).WithDeadline(time.Now().Add(10 * time.Minute))
	stageQuestions(rooms, first.conv, q)

	out, err := app.AwaitHandoff(t.Context(), "c_self", enum.RoomSidekick, false)
	if err != nil {
		t.Fatal(err)
	}
	view, _ := out["question"].(map[string]any)
	if out["released"] != "waiting_on_question" || out["status"] != "running" || view == nil {
		t.Fatalf("out = %v", out)
	}
	if view["id"] != "eli_q1" || view["mode"] != "question" || view["message"] != "Pick a database." {
		t.Fatalf("question view = %v", view)
	}
	if view["answerType"] != "single_select" || view["allowCustom"] != true || view["blocking"] != true {
		t.Fatalf("answer contract = %v", view)
	}
	if view["expiresAt"] == nil {
		t.Fatalf("expiresAt missing: %v", view)
	}
	options, _ := view["options"].([]any)
	if len(options) != 2 {
		t.Fatalf("options = %v", view["options"])
	}
	pg, _ := options[0].(map[string]any)
	lite, _ := options[1].(map[string]any)
	if pg["id"] != "pg" || pg["label"] != "Postgres" || pg["description"] != "managed instance" {
		t.Fatalf("option pg = %v", pg)
	}
	if lite["id"] != "lite" || lite["label"] != "SQLite" {
		t.Fatalf("option lite = %v", lite)
	}
	if _, ok := lite["description"]; ok {
		t.Fatalf("empty description must be omitted: %v", lite)
	}
	wantNext := `The sidekick asked a question: "Pick a database.". Answer with sidekick_answer using question.id. For accept, content is {"selected":["option-id"],"custom":"text"}: use the selected option IDs and custom text as allowed by question.answerType and question.allowCustom. If the answer needs the owner's decision, ask the owner first, or let them answer in the sidekick's thread. A completion will report how the sidekick finishes. Call sidekick_wait only if you choose to wait.`
	if out["next"] != wantNext {
		t.Fatalf("next = %q, want %q", out["next"], wantNext)
	}

	res, err := app.AnswerSide(t.Context(), "c_self", enum.RoomSidekick, AnswerInput{ID: "eli_q1", Action: "accept", Content: []byte(`{"selected":["pg"]}`)})
	if err != nil {
		t.Fatal(err)
	}
	if res["answered"] != true {
		t.Fatalf("answer result = %v", res)
	}
	rooms.mu.Lock()
	got := rooms.answers["eli_q1"]
	rooms.mu.Unlock()
	if got.ResolvedBy != "lead" || string(got.Content) != `{"selected":["pg"]}` {
		t.Fatalf("recorded answer = %+v, want the lead's selection", got)
	}
}

// Non-blocking native questions release the same contract: free_text offers
// an empty options array and takes {"custom": ...}; multi_select offers its
// options and takes {"selected": [ids]}.
func TestNativeNonBlockingQuestionsCarryFreeTextAndMultiSelectContracts(t *testing.T) {
	app, rooms, turns := setupFusion(t, &fakeSteers{})
	if _, err := app.HandOff(t.Context(), "c_self", enum.RoomSidekick, HandoffInput{Message: "one"}, false); err != nil {
		t.Fatal(err)
	}
	first := <-turns.runs
	turns.setBusy(first.conv)

	free := nativeQuestion(t, "eli_free", "Any constraints?", enum.AnswerTypeFreeText, nil, false, false)
	stageQuestions(rooms, first.conv, free)
	out, err := app.AwaitHandoff(t.Context(), "c_self", enum.RoomSidekick, false)
	if err != nil {
		t.Fatal(err)
	}
	view, _ := out["question"].(map[string]any)
	if view["answerType"] != "free_text" || view["allowCustom"] != false || view["blocking"] != false {
		t.Fatalf("free-text contract = %v", view)
	}
	options, ok := view["options"].([]any)
	if !ok || len(options) != 0 {
		t.Fatalf("free-text options = %#v, want an empty array", view["options"])
	}
	if _, err := app.AnswerSide(t.Context(), "c_self", enum.RoomSidekick, AnswerInput{ID: "eli_free", Action: "accept", Content: []byte(`{"custom":"keep it short"}`)}); err != nil {
		t.Fatal(err)
	}
	rooms.mu.Lock()
	freeAnswer := rooms.answers["eli_free"]
	rooms.mu.Unlock()
	if freeAnswer.ResolvedBy != "lead" || string(freeAnswer.Content) != `{"custom":"keep it short"}` {
		t.Fatalf("free-text answer = %+v", freeAnswer)
	}

	multi := nativeQuestion(t, "eli_multi", "Which lanes?", enum.AnswerTypeMultiSelect,
		[]valueobject.ElicitationOption{
			questionOption(t, "a", "Alpha", ""),
			questionOption(t, "b", "Beta", ""),
			questionOption(t, "c", "Gamma", "third lane"),
		}, true, false)
	stageQuestions(rooms, first.conv, multi)
	out, err = app.AwaitHandoff(t.Context(), "c_self", enum.RoomSidekick, false)
	if err != nil {
		t.Fatal(err)
	}
	view, _ = out["question"].(map[string]any)
	if view["answerType"] != "multi_select" || view["allowCustom"] != true || view["blocking"] != false {
		t.Fatalf("multi-select contract = %v", view)
	}
	options, _ = view["options"].([]any)
	if len(options) != 3 {
		t.Fatalf("multi-select options = %v", view["options"])
	}
	gamma, _ := options[2].(map[string]any)
	if gamma["id"] != "c" || gamma["description"] != "third lane" {
		t.Fatalf("option c = %v", gamma)
	}
	if _, err := app.AnswerSide(t.Context(), "c_self", enum.RoomSidekick, AnswerInput{ID: "eli_multi", Action: "accept", Content: []byte(`{"selected":["a","b"]}`)}); err != nil {
		t.Fatal(err)
	}
	rooms.mu.Lock()
	multiAnswer := rooms.answers["eli_multi"]
	rooms.mu.Unlock()
	if multiAnswer.ResolvedBy != "lead" || string(multiAnswer.Content) != `{"selected":["a","b"]}` {
		t.Fatalf("multi-select answer = %+v", multiAnswer)
	}
}

// A non-blocking question that lands while an idle sidekick's wait is
// settling still releases as waiting_on_question — the settled report must
// not swallow a question that is still open.
func TestIdleSidekickReleasesALateNonBlockingQuestion(t *testing.T) {
	app, rooms, turns := setupFusion(t, &fakeSteers{})
	if _, err := app.HandOff(t.Context(), "c_self", enum.RoomSidekick, HandoffInput{Message: "one"}, false); err != nil {
		t.Fatal(err)
	}
	<-turns.runs
	side := sidekickRoom(t, rooms)
	q := nativeQuestion(t, "eli_late", "Still want the cache?", enum.AnswerTypeFreeText, nil, false, false)
	// The wait's first idle tick has already passed; the question lands
	// inside the settle window, where the settled report used to win.
	time.AfterFunc(250*time.Millisecond, func() { stageQuestions(rooms, side, q) })
	out, err := app.AwaitHandoff(t.Context(), "c_self", enum.RoomSidekick, false)
	if err != nil {
		t.Fatal(err)
	}
	view, _ := out["question"].(map[string]any)
	if out["released"] != "waiting_on_question" || out["status"] != "running" || view["id"] != "eli_late" {
		t.Fatalf("out = %v, want the open question released, not the settled report", out)
	}
}

// A failed side answer — missing id, invalid action, invalid content —
// leaves the told question untold, so the next wait releases it again; a
// successful answer closes it for good, and a question the owner answered
// first is never re-released for a second answer. #547: both side roles
// take this path.
func TestFailedSideAnswerLetsTheNextWaitRetellTheQuestion(t *testing.T) {
	for _, role := range enum.SideRoles() {
		t.Run(role.String(), func(t *testing.T) {
			app, rooms, turns, _, _ := setupSidesFusion(t, &fakeSteers{})
			if _, err := sideHandoff(app, role, "one"); err != nil {
				t.Fatal(err)
			}
			first := <-turns.runs
			turns.setBusy(first.conv)
			ctx := t.Context()

			q := nativeQuestion(t, "eli_r1", "Pick one.", enum.AnswerTypeSingleSelect,
				[]valueobject.ElicitationOption{
					questionOption(t, "a", "A", ""),
					questionOption(t, "b", "B", ""),
				}, true, false)
			stageQuestions(rooms, first.conv, q)
			out, err := app.AwaitHandoff(ctx, "c_self", role, false)
			if err != nil || out["released"] != "waiting_on_question" {
				t.Fatalf("first release = %v %v", out, err)
			}

			// Each failure must let the next wait tell the still-open question again.
			for _, in := range []AnswerInput{
				{Action: "accept", Content: []byte(`{"selected":["a"]}`)},                 // missing id
				{ID: "eli_r1", Action: "maybe"},                                           // invalid action
				{ID: "eli_r1", Action: "accept", Content: []byte(`{"selected":["zzz"]}`)}, // content the question refuses
			} {
				if _, err := app.AnswerSide(ctx, "c_self", role, in); apperror.As(err).StatusCode() != 400 {
					t.Fatalf("answer %+v = %v, want 400", in, err)
				}
				out, err = app.AwaitHandoff(ctx, "c_self", role, false)
				if view, _ := out["question"].(map[string]any); err != nil || out["released"] != "waiting_on_question" || view["id"] != "eli_r1" {
					t.Fatalf("re-release after %+v = %v %v", in, out, err)
				}
			}

			res, err := app.AnswerSide(ctx, "c_self", role, AnswerInput{ID: "eli_r1", Action: "accept", Content: []byte(`{"selected":["a"]}`)})
			if err != nil || res["answered"] != true {
				t.Fatalf("answer = %v %v", res, err)
			}
			rooms.mu.Lock()
			answered := rooms.answers["eli_r1"]
			rooms.mu.Unlock()
			if answered.ResolvedBy != "lead" {
				t.Fatalf("recorded answer = %+v", answered)
			}
			// The answered question is closed: a later wait must not release it again.
			short, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
			defer cancel()
			if _, err := app.AwaitHandoff(short, "c_self", role, false); err != context.DeadlineExceeded {
				t.Fatalf("wait after the answer = %v, want it to keep waiting", err)
			}

			// The owner answering first wins: the lead's late answer is 409, the
			// question stays closed, and no wait re-releases it for a second answer.
			q2 := nativeQuestion(t, "eli_r2", "Pick another.", enum.AnswerTypeSingleSelect,
				[]valueobject.ElicitationOption{
					questionOption(t, "x", "X", ""),
					questionOption(t, "y", "Y", ""),
				}, false, true)
			stageQuestions(rooms, first.conv, q2)
			out, err = app.AwaitHandoff(ctx, "c_self", role, false)
			if view, _ := out["question"].(map[string]any); err != nil || out["released"] != "waiting_on_question" || view["id"] != "eli_r2" {
				t.Fatalf("second question release = %v %v", out, err)
			}
			if err := rooms.AnswerElicitation(first.conv, "eli_r2", valueobject.ElicitationAnswer{Action: "decline", ResolvedBy: "owner"}); err != nil {
				t.Fatal(err)
			}
			if _, err := app.AnswerSide(ctx, "c_self", role, AnswerInput{ID: "eli_r2", Action: "accept", Content: []byte(`{"selected":["x"]}`)}); apperror.As(err).StatusCode() != 409 {
				t.Fatalf("lead answer after the owner = %v, want 409", err)
			}
			short2, cancel2 := context.WithTimeout(ctx, 1500*time.Millisecond)
			defer cancel2()
			if _, err := app.AwaitHandoff(short2, "c_self", role, false); err != context.DeadlineExceeded {
				t.Fatalf("wait after the owner answered = %v, want no re-release", err)
			}
			rooms.mu.Lock()
			ownerAnswer := rooms.answers["eli_r2"]
			rooms.mu.Unlock()
			if ownerAnswer.Action != "decline" || ownerAnswer.ResolvedBy != "owner" {
				t.Fatalf("owner's answer was overwritten: %+v", ownerAnswer)
			}
		})
	}
}

// The ACP projections are untouched: a form question still releases its
// schema and the form next text, a URL request its url and url text.
func TestAcpeQuestionReleasesKeepTheirProjection(t *testing.T) {
	app, rooms, turns := setupFusion(t, &fakeSteers{})
	if _, err := app.HandOff(t.Context(), "c_self", enum.RoomSidekick, HandoffInput{Message: "one"}, false); err != nil {
		t.Fatal(err)
	}
	first := <-turns.runs
	turns.setBusy(first.conv)
	form := sidekickQuestion(t, "eli_form")
	stageQuestions(rooms, first.conv, form)
	out, err := app.AwaitHandoff(t.Context(), "c_self", enum.RoomSidekick, false)
	if err != nil {
		t.Fatal(err)
	}
	view, _ := out["question"].(map[string]any)
	if view["mode"] != "form" || view["schema"] == nil || view["answerType"] != nil || view["options"] != nil {
		t.Fatalf("form view = %v", view)
	}
	if next, _ := out["next"].(string); !strings.Contains(next, "content must match question.schema") {
		t.Fatalf("form next = %q", next)
	}

	url, err := valueobject.NewElicitation("eli_url", "url", "Sign in to continue.", nil, "https://example.com/login")
	if err != nil {
		t.Fatal(err)
	}
	stageQuestions(rooms, first.conv, url)
	out, err = app.AwaitHandoff(t.Context(), "c_self", enum.RoomSidekick, false)
	if err != nil {
		t.Fatal(err)
	}
	view, _ = out["question"].(map[string]any)
	if view["mode"] != "url" || view["url"] != "https://example.com/login" || view["answerType"] != nil {
		t.Fatalf("url view = %v", view)
	}
	if next, _ := out["next"].(string); !strings.Contains(next, "open a page") {
		t.Fatalf("url next = %q", next)
	}
}

// #547: the critic's question rides the same release-and-answer path —
// critic_wait carries the whole answer contract naming critic_answer, and
// the lead's critic_answer records the answer as the lead's and answers
// with the critic's thread, runtime, and the critic_wait pointer.
func TestCriticQuestionReleaseCarriesItsAnswerContract(t *testing.T) {
	app, rooms, turns, _, _ := setupSidesFusion(t, &fakeSteers{})
	if _, err := sideHandoff(app, enum.RoomCritic, "review the plan"); err != nil {
		t.Fatal(err)
	}
	first := <-turns.runs
	turns.setBusy(first.conv)
	q := nativeQuestion(t, "eli_c1", "Pick a database.", enum.AnswerTypeSingleSelect,
		[]valueobject.ElicitationOption{
			questionOption(t, "pg", "Postgres", "managed instance"),
			questionOption(t, "lite", "SQLite", ""),
		}, true, true).WithDeadline(time.Now().Add(10 * time.Minute))
	stageQuestions(rooms, first.conv, q)

	out, err := app.AwaitHandoff(t.Context(), "c_self", enum.RoomCritic, false)
	if err != nil {
		t.Fatal(err)
	}
	view, _ := out["question"].(map[string]any)
	if out["released"] != "waiting_on_question" || out["status"] != "running" || view == nil {
		t.Fatalf("out = %v", out)
	}
	if view["id"] != "eli_c1" || view["mode"] != "question" || view["message"] != "Pick a database." {
		t.Fatalf("question view = %v", view)
	}
	if view["answerType"] != "single_select" || view["allowCustom"] != true || view["blocking"] != true {
		t.Fatalf("answer contract = %v", view)
	}
	if view["expiresAt"] == nil {
		t.Fatalf("expiresAt missing: %v", view)
	}
	options, _ := view["options"].([]any)
	if len(options) != 2 {
		t.Fatalf("options = %v", view["options"])
	}
	pg, _ := options[0].(map[string]any)
	lite, _ := options[1].(map[string]any)
	if pg["id"] != "pg" || pg["label"] != "Postgres" || pg["description"] != "managed instance" {
		t.Fatalf("option pg = %v", pg)
	}
	if lite["id"] != "lite" || lite["label"] != "SQLite" {
		t.Fatalf("option lite = %v", lite)
	}
	if _, ok := lite["description"]; ok {
		t.Fatalf("empty description must be omitted: %v", lite)
	}
	wantNext := `The critic asked a question: "Pick a database.". Answer with critic_answer using question.id. For accept, content is {"selected":["option-id"],"custom":"text"}: use the selected option IDs and custom text as allowed by question.answerType and question.allowCustom. If the answer needs the owner's decision, ask the owner first, or let them answer in the critic's thread. A completion will report how the critic finishes. Call critic_wait only if you choose to wait.`
	if out["next"] != wantNext {
		t.Fatalf("next = %q, want %q", out["next"], wantNext)
	}
	if out["runtime"] != wantSideRuntime(enum.RoomCritic) {
		t.Fatalf("runtime = %v, want %q", out["runtime"], wantSideRuntime(enum.RoomCritic))
	}

	res, err := app.AnswerSide(t.Context(), "c_self", enum.RoomCritic, AnswerInput{ID: "eli_c1", Action: "accept", Content: []byte(`{"selected":["pg"]}`)})
	if err != nil {
		t.Fatal(err)
	}
	if res["answered"] != true || res["action"] != "accept" {
		t.Fatalf("answer result = %v", res)
	}
	critic, _ := res["critic"].(Thread)
	if critic.ID != first.conv {
		t.Fatalf("answer's critic thread = %+v, want the critic room %s", res["critic"], first.conv)
	}
	if res["runtime"] != wantSideRuntime(enum.RoomCritic) {
		t.Fatalf("answer runtime = %v, want %q", res["runtime"], wantSideRuntime(enum.RoomCritic))
	}
	wantAnswerNext := "The critic continues with your answer. You can end this turn and receive a completion, or call critic_wait to keep waiting."
	if res["next"] != wantAnswerNext {
		t.Fatalf("answer next = %q, want %q", res["next"], wantAnswerNext)
	}
	rooms.mu.Lock()
	got := rooms.answers["eli_c1"]
	rooms.mu.Unlock()
	if got.ResolvedBy != "lead" || string(got.Content) != `{"selected":["pg"]}` {
		t.Fatalf("recorded answer = %+v, want the lead's selection", got)
	}
}
