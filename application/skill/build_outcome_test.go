package skill

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// outcomeStore is the builder outcome port double: it keeps the same
// upsert rule the SQL store applies — a refusal never replaces an install —
// and can fail reads or writes on demand.
type outcomeStore struct {
	byRoom     map[string]drepo.SkillBuildOutcome
	allErr     error
	recordErr  error
	recordCall []drepo.SkillBuildOutcome
}

func newOutcomeStore() *outcomeStore {
	return &outcomeStore{byRoom: map[string]drepo.SkillBuildOutcome{}}
}

func (f *outcomeStore) Record(_ context.Context, o drepo.SkillBuildOutcome) error {
	if f.recordErr != nil {
		return f.recordErr
	}
	f.recordCall = append(f.recordCall, o)
	if cur, ok := f.byRoom[o.RoomID]; ok && cur.Result == enum.SkillBuildInstalled && o.Result != enum.SkillBuildInstalled {
		return nil
	}
	f.byRoom[o.RoomID] = o
	return nil
}

func (f *outcomeStore) All(context.Context) (map[string]drepo.SkillBuildOutcome, error) {
	return f.byRoom, f.allErr
}

func (f *outcomeStore) Prune(context.Context, []string, time.Time) error { return nil }

// builderCreateInput is the create call the builder tests already prove
// applies: a method skill whose evidence quotes the build brief.
func builderCreateInput() ManageInput {
	return ManageInput{
		Action: ManageCreate, Kind: "method", Name: "md-to-csv",
		Description: "Use when converting markdown tables to CSV",
		Body:        manageBody,
		Evidence:    Citation{Kind: "quote", Quote: "convert markdown tables"},
		Reason:      "the build produced a working converter", Now: manageNow(),
	}
}

// An applied create records the room's outcome installed, with the skill's
// name and the change id the answer carried.
func TestManageRecordsInstalledOutcome(t *testing.T) {
	w, _ := decideSetup()
	conv, msgs := builderRoom(t)
	deps, ctx := builderDepsFor(t, w, conv, msgs)
	store := newOutcomeStore()
	deps.Builds = store

	res, err := Manage(ctx, deps, builderCreateInput())
	if err != nil {
		t.Fatalf("manage: %v", err)
	}
	if !res.Applied {
		t.Fatalf("result = %+v, want applied", res)
	}
	o, ok := store.byRoom[conv.ID()]
	if !ok {
		t.Fatal("no outcome recorded for the builder room")
	}
	if o.Result != enum.SkillBuildInstalled || o.Skill != "md-to-csv" ||
		o.ChangeID != res.ChangeID || o.Reason != "" {
		t.Fatalf("outcome = %+v, want installed md-to-csv change %s", o, res.ChangeID)
	}
}

// A refused create records refused, its reason every violation's message
// joined with "; ".
func TestManageRecordsRefusedOutcomeJoined(t *testing.T) {
	w, _ := decideSetup()
	conv, msgs := builderRoom(t)
	deps, ctx := builderDepsFor(t, w, conv, msgs)
	store := newOutcomeStore()
	deps.Builds = store

	in := builderCreateInput()
	in.Kind = "bogus"
	in.Evidence = Citation{}
	res, err := Manage(ctx, deps, in)
	if err != nil {
		t.Fatalf("manage: %v", err)
	}
	if res.Applied || len(res.Violations) < 2 {
		t.Fatalf("result = %+v, want at least two violations", res)
	}
	o, ok := store.byRoom[conv.ID()]
	if !ok {
		t.Fatal("no outcome recorded for the refused create")
	}
	if o.Result != enum.SkillBuildRefused || o.Skill != "md-to-csv" || o.ChangeID != "" {
		t.Fatalf("outcome = %+v, want refused md-to-csv", o)
	}
	want := make([]string, len(res.Violations))
	for i, v := range res.Violations {
		want[i] = v.Message
	}
	if o.Reason != strings.Join(want, "; ") {
		t.Fatalf("reason = %q, want the violations joined: %q", o.Reason, strings.Join(want, "; "))
	}
}

// An error from the store or apply records refused with the error's text —
// and the error is still the call's answer.
func TestManageRecordsApplyErrorOutcome(t *testing.T) {
	w, _ := decideSetup()
	conv, msgs := builderRoom(t)
	deps, ctx := builderDepsFor(t, w, conv, msgs)
	store := newOutcomeStore()
	deps.Builds = store
	w.commitFail = true

	_, err := Manage(ctx, deps, builderCreateInput())
	if err == nil {
		t.Fatal("manage must return the apply error")
	}
	o, ok := store.byRoom[conv.ID()]
	if !ok {
		t.Fatal("no outcome recorded for the failed create")
	}
	if o.Result != enum.SkillBuildRefused || o.Reason != err.Error() {
		t.Fatalf("outcome = %+v, want refused with %q", o, err.Error())
	}
}

// A builder room's non-create call records nothing, and neither does any
// call in a review room — the outcome belongs to creates alone.
func TestManageOutcomeOnlyForBuilderCreates(t *testing.T) {
	w, _ := decideSetup()
	conv, msgs := builderRoom(t)
	deps, ctx := builderDepsFor(t, w, conv, msgs)
	store := newOutcomeStore()
	deps.Builds = store

	res, err := Manage(ctx, deps, ManageInput{
		Action: ManagePatch, Name: "md-to-csv",
		OldString: "a", NewString: "b",
		Evidence: Citation{Kind: "quote", Quote: "convert markdown tables"},
		Reason:   "x", Now: manageNow(),
	})
	if err != nil {
		t.Fatalf("manage: %v", err)
	}
	if res.Applied {
		t.Fatal("a builder patch must be refused")
	}
	if len(store.recordCall) != 0 {
		t.Fatalf("a non-create recorded %d outcomes", len(store.recordCall))
	}

	// A review room's applied create records nothing either.
	rconv := manageRoom(t)
	rdeps, rctx := manageDepsFor(t, w, rconv)
	rdeps.Builds = store
	rres, err := Manage(rctx, rdeps, ManageInput{
		Action: ManageCreate, Kind: "method", Name: "deploy-checklist",
		Description: "Use when preparing a deploy",
		Body:        manageBody,
		Evidence:    quoteEvidence(), Reason: "the owner asked for it",
		Now: manageNow(),
	})
	if err != nil {
		t.Fatalf("review manage: %v", err)
	}
	if !rres.Applied {
		t.Fatalf("review result = %+v, want applied", rres)
	}
	if len(store.recordCall) != 0 {
		t.Fatalf("a review room's create recorded %d outcomes", len(store.recordCall))
	}
}

// A failed outcome write is logged and never changes the call's answer.
func TestManageOutcomeRecordFailureKeepsAnswer(t *testing.T) {
	w, _ := decideSetup()
	conv, msgs := builderRoom(t)
	deps, ctx := builderDepsFor(t, w, conv, msgs)
	store := newOutcomeStore()
	store.recordErr = errors.New("outcome store gone")
	deps.Builds = store

	res, err := Manage(ctx, deps, builderCreateInput())
	if err != nil {
		t.Fatalf("manage: %v", err)
	}
	if !res.Applied {
		t.Fatalf("result = %+v, want applied despite the record failure", res)
	}
}

// resubmitConvs answers Load with the room the test names and LoadAt with
// its stored history; an unknown id is the repository's not-found.
type resubmitConvs struct {
	drepo.Conversation
	conv *aggregate.Conversation
	msgs []entity.Message
}

func (f *resubmitConvs) Load(_ context.Context, id string) (*aggregate.Conversation, error) {
	if f.conv == nil || f.conv.ID() != id {
		return nil, errors.New("conversation not found")
	}
	return f.conv, nil
}

func (f *resubmitConvs) LoadAt(context.Context, string, int, int) ([]entity.Message, error) {
	return f.msgs, nil
}

// manageCallMsg is a history line carrying one skill_manage call with the
// given raw input — the shape a builder room's stored turn leaves.
func manageCallMsg(t *testing.T, id, input string) entity.Message {
	t.Helper()
	m := newMsg(t, id, enum.RoleAssistant, "")
	tc, err := entity.NewToolCall(id+"-call", "skill_manage", input, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.AddToolCall(tc); err != nil {
		t.Fatal(err)
	}
	return m
}

func resubmitDeps(convs *resubmitConvs, store *outcomeStore, running bool, submit func(context.Context, entity.ToolCall) error) ResubmitDeps {
	return ResubmitDeps{
		Convs:   convs,
		Builds:  store,
		Running: func(string) bool { return running },
		Submit:  submit,
	}
}

func refusedOutcome(roomID string) drepo.SkillBuildOutcome {
	return drepo.SkillBuildOutcome{
		RoomID: roomID, Result: enum.SkillBuildRefused, Skill: "md-to-csv",
		Reason: "the learned library is full", At: manageNow(),
	}
}

// Every rule in order: unknown room, non-builder room, busy room, no
// refused outcome, no stored create — each answers its coded refusal.
func TestResubmitBuildRefusals(t *testing.T) {
	conv, msgs := builderRoom(t)
	store := newOutcomeStore()
	store.byRoom[conv.ID()] = refusedOutcome(conv.ID())
	createJSON := `{"action":"create","kind":"method","name":"md-to-csv","description":"Use when converting markdown tables to CSV","body":"## Steps\n1. go","evidence":{"kind":"quote","quote":"convert markdown tables"},"reason":"the build produced a working converter"}`
	history := append(append([]entity.Message{}, msgs...), manageCallMsg(t, "sub1", createJSON))
	convs := &resubmitConvs{conv: conv, msgs: history}

	never := func(context.Context, entity.ToolCall) error {
		t.Fatal("Submit ran for a refused resubmit")
		return nil
	}

	// a. unknown room → the repository's not-found.
	if _, err := ResubmitBuild(t.Context(), resubmitDeps(&resubmitConvs{}, store, false, never), "c_missing"); err == nil {
		t.Fatal("an unknown room must fail")
	}
	// a. a room that is no builder room → 404 no such skill build.
	plain := room(t)
	if _, err := ResubmitBuild(t.Context(), resubmitDeps(&resubmitConvs{conv: plain}, store, false, never), plain.ID()); err == nil || !strings.Contains(err.Error(), "no such skill build") {
		t.Fatalf("non-builder room error = %v, want no such skill build", err)
	}
	// b. a running or queued turn → 409 busy.
	_, err := ResubmitBuild(t.Context(), resubmitDeps(convs, store, true, never), conv.ID())
	if err == nil || !strings.Contains(err.Error(), "still working") {
		t.Fatalf("busy error = %v, want the busy text", err)
	}
	// c. no stored outcome → nothing_to_submit.
	empty := newOutcomeStore()
	_, err = ResubmitBuild(t.Context(), resubmitDeps(convs, empty, false, never), conv.ID())
	if err == nil || !strings.Contains(err.Error(), "no refused skill") {
		t.Fatalf("no-outcome error = %v, want nothing_to_submit", err)
	}
	// c. an installed outcome → nothing_to_submit.
	installed := newOutcomeStore()
	installed.byRoom[conv.ID()] = drepo.SkillBuildOutcome{RoomID: conv.ID(), Result: enum.SkillBuildInstalled, Skill: "md-to-csv"}
	_, err = ResubmitBuild(t.Context(), resubmitDeps(convs, installed, false, never), conv.ID())
	if err == nil || !strings.Contains(err.Error(), "no refused skill") {
		t.Fatalf("installed-outcome error = %v, want nothing_to_submit", err)
	}
	// c. refused outcome but no create call in history → nothing_to_submit.
	noCreate := &resubmitConvs{conv: conv, msgs: msgs}
	_, err = ResubmitBuild(t.Context(), resubmitDeps(noCreate, store, false, never), conv.ID())
	if err == nil || !strings.Contains(err.Error(), "no refused skill") {
		t.Fatalf("no-create error = %v, want nothing_to_submit", err)
	}
}

// d+e. The last create call runs through Submit on a context carrying the
// room's id, and the answer is the outcome stored after the call.
func TestResubmitBuildRunsTheRecordedCall(t *testing.T) {
	conv, msgs := builderRoom(t)
	store := newOutcomeStore()
	store.byRoom[conv.ID()] = refusedOutcome(conv.ID())
	createJSON := `{"action":"create","kind":"method","name":"md-to-csv"}`
	otherJSON := `{"action":"patch","name":"md-to-csv"}`
	history := append(append([]entity.Message{}, msgs...),
		manageCallMsg(t, "sub1", createJSON),
		manageCallMsg(t, "sub2", otherJSON),
		manageCallMsg(t, "sub3", createJSON),
	)
	convs := &resubmitConvs{conv: conv, msgs: history}

	var gotCall entity.ToolCall
	var gotConvID string
	submit := func(ctx context.Context, call entity.ToolCall) error {
		gotCall = call
		gotConvID = dservice.ConversationID(ctx)
		// The resubmitted call records its new outcome, as the real tool
		// does through Manage.
		store.byRoom[conv.ID()] = drepo.SkillBuildOutcome{
			RoomID: conv.ID(), Result: enum.SkillBuildInstalled, Skill: "md-to-csv",
			ChangeID: "sprop_new", At: manageNow(),
		}
		return nil
	}
	outcome, err := ResubmitBuild(t.Context(), resubmitDeps(convs, store, false, submit), conv.ID())
	if err != nil {
		t.Fatalf("resubmit: %v", err)
	}
	if gotConvID != conv.ID() {
		t.Fatalf("submit context conversation = %q, want %q", gotConvID, conv.ID())
	}
	if gotCall.ID() != "sub3-call" {
		t.Fatalf("submitted call = %q, want the LAST create (sub3-call)", gotCall.ID())
	}
	if outcome.Result != enum.SkillBuildInstalled || outcome.ChangeID != "sprop_new" {
		t.Fatalf("outcome = %+v, want the installed row the call left", outcome)
	}

	// A Submit error is the resubmit's answer.
	store.byRoom[conv.ID()] = refusedOutcome(conv.ID())
	_, err = ResubmitBuild(t.Context(), resubmitDeps(convs, store, false,
		func(context.Context, entity.ToolCall) error { return errors.New("tool blew up") }), conv.ID())
	if err == nil || err.Error() != "tool blew up" {
		t.Fatalf("submit error = %v, want it returned", err)
	}
}

// The refused-then-installed path end to end at the use-case seam: the
// recorded call is refused while the budget has no room, and the same call
// installs the skill once the budget is raised — no model call either time.
func TestResubmitBuildRefusedThenInstalled(t *testing.T) {
	w, _ := decideSetup()
	conv, msgs := builderRoom(t)

	// A learned skill already holding most of a small budget: the new
	// create's bytes push the catalog over it.
	seedLearned(t, w, "existing-skill", "Use when doing existing work", enum.SkillLevelAgent)
	used := aggregate.LearnedCatalogBytes(enum.SkillRootNusashell, "existing-skill", "Use when doing existing work")
	budget := used + 50 // room for a name and description, not the whole skill

	store := newOutcomeStore()
	store.byRoom[conv.ID()] = refusedOutcome(conv.ID())
	inJSON, err := json.Marshal(map[string]any{
		"action": "create", "kind": "method", "name": "md-to-csv",
		"description": "Use when converting markdown tables to CSV",
		"body":        manageBody,
		"evidence":    map[string]string{"kind": "quote", "quote": "convert markdown tables"},
		"reason":      "the build produced a working converter",
	})
	if err != nil {
		t.Fatal(err)
	}
	history := append(append([]entity.Message{}, msgs...), manageCallMsg(t, "sub1", string(inJSON)))
	convs := &resubmitConvs{conv: conv, msgs: history}

	live := budget
	deps := ManageDeps{
		Convs:     convs,
		Passes:    NewReviewPasses(),
		Catalog:   decideCatalog{w},
		Proposals: decideProposals{w},
		Ownership: decideOwnership{w},
		Decisions: decideDecisions{w},
		Writer:    decideWriter{w},
		Budget:    0, // read through the closure below
		Builds:    store,
	}
	// Budget is an int on ManageDeps, so the raise swaps the whole deps —
	// the same trick the live config read plays in production.
	submit := func(ctx context.Context, call entity.ToolCall) error {
		var in struct {
			Action      string `json:"action"`
			Kind        string `json:"kind"`
			Name        string `json:"name"`
			Description string `json:"description"`
			Body        string `json:"body"`
			Evidence    struct {
				Kind  string `json:"kind"`
				Quote string `json:"quote"`
			} `json:"evidence"`
			Reason string `json:"reason"`
		}
		if err := json.Unmarshal([]byte(call.Input()), &in); err != nil {
			return err
		}
		deps.Budget = live
		_, err := Manage(ctx, deps, ManageInput{
			Action: in.Action, Kind: in.Kind, Name: in.Name,
			Description: in.Description, Body: in.Body,
			Evidence: Citation{Kind: in.Evidence.Kind, Quote: in.Evidence.Quote},
			Reason:   in.Reason, Now: manageNow(),
		})
		return err
	}

	// With the tight budget the same call is refused for room — and the
	// outcome stays refused.
	outcome, err := ResubmitBuild(t.Context(), resubmitDeps(convs, store, false, submit), conv.ID())
	if err != nil {
		t.Fatalf("first resubmit: %v", err)
	}
	if outcome.Result != enum.SkillBuildRefused {
		t.Fatalf("first outcome = %+v, want refused for the budget", outcome)
	}
	if !strings.Contains(outcome.Reason, "budget") {
		t.Fatalf("refusal reason = %q, want the budget rule", outcome.Reason)
	}

	// The budget raised: the identical call installs the skill.
	live = 1 << 20
	outcome, err = ResubmitBuild(t.Context(), resubmitDeps(convs, store, false, submit), conv.ID())
	if err != nil {
		t.Fatalf("second resubmit: %v", err)
	}
	if outcome.Result != enum.SkillBuildInstalled || outcome.Skill != "md-to-csv" || outcome.ChangeID == "" {
		t.Fatalf("second outcome = %+v, want installed md-to-csv", outcome)
	}
}
