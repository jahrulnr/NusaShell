package job

import (
	"context"
	"maps"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/prompt"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	toolskill "github.com/jahrulnr/nusashell/infrastructure/service/tool/skill"
)

// headCall is one provider call's view: the system prompt it carried and
// the replayed message lines it could read, in order — ModelReplay, the
// same view the encoder sends, so turn-scoped replay filters apply.
type headCall struct {
	prompt string
	msgs   []string
}

// headRecordingSvc answers every call immediately while recording the
// prompt and the replayed history each call saw.
type headRecordingSvc struct{ calls []headCall }

func (s *headRecordingSvc) Send(_ context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ string, _ string, _ entity.Model, _ event.TurnEventHandler) (entity.TextReply, error) {
	var tr entity.TextReply
	call := headCall{prompt: conv.SystemPrompt()}
	for _, m := range conv.ModelReplay() {
		call.msgs = append(call.msgs, m.Role().String()+"|"+m.UserType().String()+"|"+m.Content())
	}
	s.calls = append(s.calls, call)
	m, _ := entity.NewMessage(enum.RoleAssistant, "done")
	m.SetFinishReason(enum.FinishReasonStop)
	tr.Message = &m
	return tr, nil
}

// headDeps wires the job surface a head turn needs: the conversation
// store, the skills catalog port, and the real skills tool so the
// catalog's audience gate resolves the way production does.
func headDeps(t *testing.T, store *scriptedSkillsStore) (Deps, EnvironmentBundle) {
	t.Helper()
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4},
	}
	tool, err := toolskill.NewSkillsTool(store)
	if err != nil {
		t.Fatal(err)
	}
	return d, EnvironmentBundle{
		DefaultRoot:  "/ws",
		SkillCatalog: store,
		Tools:        map[string]dservice.Tool{"skills": tool},
	}
}

// sendOn runs one turn on a freshly loaded room — what the worker does —
// with text as the input line, and answers the loaded conversation.
func sendOn(t *testing.T, ctx context.Context, d Deps, convID, text string, driver EnvironmentDriver, svc dservice.TextModelService) *aggregate.Conversation {
	t.Helper()
	conv, err := d.Convs.Load(ctx, convID)
	if err != nil {
		t.Fatal(err)
	}
	user, err := entity.NewMessage(enum.RoleUser, text)
	if err != nil {
		t.Fatal(err)
	}
	conv.Append(user)
	if _, err := d.Convs.AppendMessage(ctx, convID, user); err != nil {
		t.Fatal(err)
	}
	if err := d.runTurn(ctx, convID, conv, driver, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	return conv
}

// headReminders lists the harness user lines a room's history carries —
// the section-change announcements the committed head sends instead of
// re-injecting records.
func headReminders(conv *aggregate.Conversation) []string {
	var out []string
	for _, m := range conv.Messages() {
		if m.Role() == enum.RoleUser && m.UserType() == enum.LLMUserTypeHarness && strings.Contains(m.Content(), "<system-reminder>") {
			out = append(out, m.Content())
		}
	}
	return out
}

// headSectionReminders narrows headReminders to the committed head's own
// announcements — step-level context records share the envelope but carry
// a `Context record` header, so a full turn's reminder count splits cleanly.
func headSectionReminders(conv *aggregate.Conversation) []string {
	var out []string
	for _, body := range headReminders(conv) {
		if strings.Contains(body, "\nHead section \"") {
			out = append(out, body)
		}
	}
	return out
}

// requireAnnounced asserts the committed head carries section inside its
// announced baseline — the text the model was last told, which advances
// past the frozen head's own copy on every announced change.
func requireAnnounced(t *testing.T, conv *aggregate.Conversation, section, want string) {
	t.Helper()
	if !conv.HeadCommitted() {
		t.Fatal("head is not committed")
	}
	text, ok := conv.Announced()[section]
	if !ok {
		t.Fatalf("announced lacks %q: %v", section, conv.Announced())
	}
	if !strings.Contains(text, want) {
		t.Fatalf("announced[%q] lacks %q:\n%s", section, want, text)
	}
}

// The committed head carries the standing sections once; a catalog change
// between turns reaches the model as exactly one harness reminder while
// the system prompt stays byte-identical, and a quiet turn adds nothing.
func TestCommittedHeadDeliversSectionsAndStaysFrozen(t *testing.T) {
	store := &scriptedSkillsStore{catalog: deltaCatalog("alpha")}
	d, driver := headDeps(t, store)
	seedRoom(t, d.Convs, "head-room", "seed")
	svc := &headRecordingSvc{}

	// Turn 1 commits: prompt carries base + sections, announced = current.
	conv := sendOn(t, t.Context(), d, "head-room", "first", driver, svc)
	if !conv.HeadCommitted() {
		t.Fatal("turn 1 did not commit the head")
	}
	requireAnnounced(t, conv, headSkills, "- alpha [builtin]")
	requireAnnounced(t, conv, headWorkspace, "workspace changed to /ws")
	if len(svc.calls) != 1 {
		t.Fatalf("provider calls = %d, want 1", len(svc.calls))
	}
	prompt1 := svc.calls[0].prompt
	t.Logf("committed head prompt = %d bytes", len(prompt1))
	if prompt1 == "" || !strings.Contains(prompt1, "# Skills") || !strings.Contains(prompt1, "# Workspace") {
		t.Fatalf("turn 1 prompt lacks the head sections:\n%s", prompt1)
	}
	head1 := conv.Head()
	if got := len(headReminders(conv)); got != 0 {
		t.Fatalf("commit turn reminders = %d, want 0 — the head announces silently", got)
	}

	// A skill lands between turns: the prompt must not move, and exactly
	// one skills reminder reaches the model.
	store.catalog.Skills = append(store.catalog.Skills, deltaSkill("beta"))
	conv = sendOn(t, t.Context(), d, "head-room", "second", driver, svc)
	if len(svc.calls) != 2 {
		t.Fatalf("provider calls = %d, want 2", len(svc.calls))
	}
	if svc.calls[1].prompt != prompt1 {
		t.Fatalf("turn 2 prompt changed — the committed head must stay frozen:\n%s", svc.calls[1].prompt)
	}
	reminders := headReminders(conv)
	if len(reminders) != 1 {
		t.Fatalf("reminders = %d, want exactly 1:\n%v", len(reminders), reminders)
	}
	if !strings.Contains(reminders[0], "<system-reminder>") || !strings.Contains(reminders[0], `Head section "skills"`) || !strings.Contains(reminders[0], "- beta [builtin]") {
		t.Fatalf("skills reminder = %q", reminders[0])
	}
	// The baseline advanced to the announced text; the head string did not.
	requireAnnounced(t, conv, headSkills, "- beta [builtin]")
	if conv.Head() != head1 {
		t.Fatal("the committed head string was rewritten — it must never change")
	}
	// Turn 3 with no change: no reminder, prompt still identical.
	conv = sendOn(t, t.Context(), d, "head-room", "third", driver, svc)
	if len(svc.calls) != 3 {
		t.Fatalf("provider calls = %d, want 3", len(svc.calls))
	}
	if svc.calls[2].prompt != prompt1 {
		t.Fatal("turn 3 prompt changed with no section change")
	}
	if got := len(headReminders(conv)); got != 1 {
		t.Fatalf("reminders after quiet turn = %d, want still 1", got)
	}
}

// The workspace section announces under its own name only: the retired
// workspace tool's per-step record — keyed "workspace\x00{...}" beside
// the section — is gone, while a surviving system tool commits as its
// own named section. The compact catalog carries no digest and no JSON
// shape into the prompt.
func TestHeadAnnouncesWorkspaceSectionWithoutToolRecord(t *testing.T) {
	store := &scriptedSkillsStore{catalog: deltaCatalog("alpha")}
	d, driver := headDeps(t, store)
	schema, err := valueobject.NewToolSchema("project_context", "context", nil, true, enum.ToolPermissionSystem)
	if err != nil {
		t.Fatal(err)
	}
	driver.Tools["project_context"] = &skillDiscovery{schema: schema, text: "project text"}
	seedRoom(t, d.Convs, "announced-room", "seed")
	svc := &headRecordingSvc{}

	conv := sendOn(t, t.Context(), d, "announced-room", "first", driver, svc)
	if !conv.HeadCommitted() {
		t.Fatal("turn 1 did not commit the head")
	}
	announced := conv.Announced()
	if _, ok := announced[headWorkspace]; !ok {
		t.Fatalf("announced lacks the workspace section: %v", announced)
	}
	for key := range announced {
		if strings.Contains(key, "\x00") {
			t.Fatalf("announced carries a retired record key %q", key)
		}
	}
	if _, ok := announced["project_context"]; !ok {
		t.Fatal("the surviving system tool's section never announced — the check above proves nothing")
	}
	prompt := svc.calls[0].prompt
	for _, banned := range []string{"digest", `"skills": [`} {
		if strings.Contains(prompt, banned) {
			t.Fatalf("system prompt leaks %q", banned)
		}
	}
}

// A workspace rebind is a section change like any other: exactly one
// workspace reminder lands, the announced baseline advances, and the frozen
// head keeps citing the directory the room committed with.
func TestWorkspaceRebindAnnouncesOneReminder(t *testing.T) {
	store := &scriptedSkillsStore{}
	d, driver := headDeps(t, store)
	driver.SkillCatalog = nil // no catalog section — isolate the workspace diff
	platform := "linux"
	driver.System = func() string { return platform }
	seedRoom(t, d.Convs, "rebind-room", "seed")
	svc := &headRecordingSvc{}

	conv := sendOn(t, t.Context(), d, "rebind-room", "first", driver, svc)
	requireAnnounced(t, conv, headWorkspace, "workspace changed to /ws\nWorkspace OS: linux.")
	if got := len(headReminders(conv)); got != 0 {
		t.Fatalf("commit reminders = %d, want 0", got)
	}
	prompt1 := svc.calls[0].prompt

	// Same binding next turn: quiet.
	conv = sendOn(t, t.Context(), d, "rebind-room", "second", driver, svc)
	if got := len(headReminders(conv)); got != 0 {
		t.Fatalf("unchanged turn reminders = %d, want 0", got)
	}
	if svc.calls[1].prompt != prompt1 {
		t.Fatal("prompt moved with no section change")
	}

	// Rebind: one reminder naming the new directory and its OS.
	platform = "windows"
	loaded, err := d.Convs.Load(t.Context(), "rebind-room")
	if err != nil {
		t.Fatal(err)
	}
	loaded.SetWorkspace("/other/dir")
	if err := d.Convs.Save(t.Context(), loaded); err != nil {
		t.Fatal(err)
	}
	conv = sendOn(t, t.Context(), d, "rebind-room", "third", driver, svc)
	reminders := headReminders(conv)
	if len(reminders) != 1 {
		t.Fatalf("rebind reminders = %d, want exactly 1:\n%v", len(reminders), reminders)
	}
	if !strings.Contains(reminders[0], `Head section "workspace"`) || !strings.Contains(reminders[0], "/other/dir\nWorkspace OS: windows.") {
		t.Fatalf("workspace reminder = %q", reminders[0])
	}
	requireAnnounced(t, conv, headWorkspace, "workspace changed to /other/dir\nWorkspace OS: windows.")
	if svc.calls[2].prompt != prompt1 {
		t.Fatal("the wire prompt moved on a rebind — the committed head stays frozen until a fold")
	}
	if strings.Contains(conv.Head(), "/other/dir") {
		t.Fatal("the frozen head rewrote its workspace section")
	}
}

// A fold discards the committed head; the next turn rebuilds it from
// current state and announces nothing — the rebuilt head already covers
// what the model would have been told.
func TestFoldRebuildsHeadWithoutAnnouncements(t *testing.T) {
	store := &scriptedSkillsStore{catalog: deltaCatalog("alpha")}
	d, driver := headDeps(t, store)
	seedRoom(t, d.Convs, "fold-room", "seed")
	svc := &headRecordingSvc{}

	conv := sendOn(t, t.Context(), d, "fold-room", "first", driver, svc)
	head1 := conv.Head()

	// Fold the whole live tail: the aggregate drops head and announced.
	summary, err := entity.NewMessage(enum.RoleUser, "checkpoint")
	if err != nil {
		t.Fatal(err)
	}
	conv.Compact(summary, len(conv.Messages()), nil)
	if conv.HeadCommitted() {
		t.Fatal("fold kept the committed head")
	}
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}

	// Next turn rebuilds: committed again, announced = current, and not
	// one reminder — nothing the head already says gets announced twice.
	conv = sendOn(t, t.Context(), d, "fold-room", "second", driver, svc)
	if !conv.HeadCommitted() {
		t.Fatal("post-fold turn did not recommit the head")
	}
	requireAnnounced(t, conv, headSkills, "- alpha [builtin]")
	requireAnnounced(t, conv, headWorkspace, "workspace changed to /ws")
	if got := len(headReminders(conv)); got != 0 {
		t.Fatalf("post-fold reminders = %d, want 0 — the rebuilt head announces nothing", got)
	}
	if conv.Head() == head1 && len(conv.Messages()) > 2 {
		// Same sections → same head is expected; the check that matters
		// is that it recommitted, asserted above.
	}
	if !strings.Contains(svc.calls[1].prompt, "# Skills") {
		t.Fatal("post-fold prompt lost the skills section")
	}
}

// A confined contact's turn never touches the committed head: its prompt
// is a fresh render of only the sections its grant allows — no project
// instructions without owner memory, no catalog, no workspace binding —
// and it neither commits, announces, nor appends reminders. The head's
// reminders stay in stored history but out of the contact's replay.
func TestConfinedTurnBypassesTheCommittedHead(t *testing.T) {
	d, projects := projectDeps(t)
	store := &scriptedSkillsStore{catalog: deltaCatalog("alpha")}
	tool, err := toolskill.NewSkillsTool(store)
	if err != nil {
		t.Fatal(err)
	}
	driver := EnvironmentBundle{DefaultRoot: "/ws", SkillCatalog: store, Tools: map[string]dservice.Tool{"skills": tool}}
	p := projectWith(t, projects, "Owner-only project text.")
	roomInProject(t, d, "confined-room", p)
	svc := &headRecordingSvc{}

	// Two owner turns: commit, then a catalog change that lands one
	// skills reminder in the shared history.
	conv := sendOn(t, t.Context(), d, "confined-room", "one", driver, svc)
	requireAnnounced(t, conv, headProject, "Owner-only project text.")
	requireAnnounced(t, conv, headSkills, "- alpha [builtin]")
	requireAnnounced(t, conv, headWorkspace, "workspace changed to /ws")

	store.catalog.Skills = append(store.catalog.Skills, deltaSkill("beta"))
	conv = sendOn(t, t.Context(), d, "confined-room", "two", driver, svc)
	if got := len(headReminders(conv)); got != 1 {
		t.Fatalf("owner reminders = %d, want 1", got)
	}
	head1 := conv.Head()
	announced1 := conv.Announced()

	// The confined grant: workspace writes but no read grant, no owner
	// memory, no skills — every gated section hides.
	rules := valueobject.AccessRules{
		Tools:    []valueobject.AccessCategory{valueobject.AccessWriteWorkspace},
		Folders:  []string{"/ws"},
		Projects: []string{"*"},
		Runtimes: []enum.Runtime{enum.RuntimeHarness},
	}
	ctx := dservice.WithContactAccess(t.Context(), rules)
	conv = sendOn(t, ctx, d, "confined-room", "confined", driver, svc)
	prompt := svc.calls[2].prompt
	for _, banned := range []string{"Owner-only project text.", "# Skills", "# Workspace", "workspace changed to /ws", "- alpha [builtin]"} {
		if strings.Contains(prompt, banned) {
			t.Fatalf("confined prompt leaked %q:\n%s", banned, prompt)
		}
	}
	if kept := loadRoom(t, d, "confined-room"); kept.Head() != head1 || !maps.Equal(kept.Announced(), announced1) {
		t.Fatal("the confined turn moved the committed head or its baselines")
	}
	if got := len(headReminders(conv)); got != 1 {
		t.Fatalf("confined turn changed the reminder count to %d, want still 1", got)
	}
	// The stored reminder stays; the contact's replay hides it.
	for _, line := range svc.calls[2].msgs {
		if strings.Contains(line, "<system-reminder>") {
			t.Fatal("confined replay saw a head reminder")
		}
	}
}

// A GPT turn's head carries the lineage's notes ahead of the owner's own
// sections. Switching the room to another lineage announces the removal once
// and leaves the frozen head alone; switching back announces the notes again.
func TestHeadCarriesModelNotesAndFollowsTheSwitch(t *testing.T) {
	d, driver := headDeps(t, &scriptedSkillsStore{catalog: deltaCatalog("alpha")})
	seedRoom(t, d.Convs, "lineage-room", "seed")
	svc := &headRecordingSvc{}
	notes := prompt.ModelPrompt(enum.LineageGPT)
	turn := func(modelID string) *aggregate.Conversation {
		t.Helper()
		conv, err := d.Convs.Load(t.Context(), "lineage-room")
		if err != nil {
			t.Fatal(err)
		}
		model, err := entity.NewModel(modelID)
		if err != nil {
			t.Fatal(err)
		}
		if err := d.runTurn(t.Context(), "lineage-room", conv, driver, nil, model, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
			t.Fatal(err)
		}
		return conv
	}

	turn("gpt-6.2-sol")
	head := svc.calls[0].prompt
	at := strings.Index(head, notes)
	if at < 0 || at > strings.Index(head, "# Skills\n\n") {
		t.Fatalf("GPT head must carry the notes before the other sections; at %d", at)
	}
	for i, step := range []struct {
		model, want string
		reminders   int
	}{
		{"openai/gpt-6.1-terra", "", 0},
		{"deepseek-v4.1-flash", `Head section "model" was removed.`, 1},
		{"deepseek-v4.1-flash", "", 1},
		{"gpt-6.2-sol", notes, 2},
	} {
		conv := turn(step.model)
		if svc.calls[i+1].prompt != head {
			t.Fatalf("turn on %s moved the committed head", step.model)
		}
		got := headReminders(conv)
		if len(got) != step.reminders {
			t.Fatalf("turn on %s: reminders = %d, want %d", step.model, len(got), step.reminders)
		}
		if step.want != "" && !strings.Contains(got[len(got)-1], step.want) {
			t.Fatalf("turn on %s: reminder = %q", step.model, got[len(got)-1])
		}
	}
}

// A lineage without notes adds nothing: its head is the shared prompt alone.
func TestHeadOmitsModelNotesForOtherLineages(t *testing.T) {
	d, driver := headDeps(t, &scriptedSkillsStore{catalog: deltaCatalog("alpha")})
	conv, err := aggregate.NewConversation("other")
	if err != nil {
		t.Fatal(err)
	}
	ctx := dservice.WithModelID(t.Context(), "deepseek-v4.1-flash")
	head, err := d.HeadPrompt(ctx, conv, driver)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(head, prompt.ModelPrompt(enum.LineageGPT)) {
		t.Fatal("a DeepSeek head carries the GPT notes")
	}
}

// The resident role belongs to the room, not the runtime: the watch room's
// head opens with the same resident-bearing base as the resident room's,
// and an ordinary room's head carries no resident prompt.
func TestHeadPromptResidentRoleFollowsTheRoom(t *testing.T) {
	d, driver := headDeps(t, &scriptedSkillsStore{catalog: deltaCatalog("alpha")})
	base := prompt.ConversationPrompt(enum.RoomResident.HeadPrompt(), "", "")
	for _, tc := range []struct {
		name    string
		prepare func(*aggregate.Conversation) error
	}{
		{name: "resident room", prepare: func(c *aggregate.Conversation) error { c.SetResident(true); return nil }},
		{name: "watch room", prepare: func(c *aggregate.Conversation) error { return c.SetWatchOf("c_resident") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conv, err := aggregate.NewConversation("")
			if err != nil {
				t.Fatal(err)
			}
			if err := tc.prepare(conv); err != nil {
				t.Fatal(err)
			}
			head, err := d.HeadPrompt(t.Context(), conv, driver)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(head, base) {
				t.Fatalf("%s head does not start with the resident-bearing base", tc.name)
			}
		})
	}
	conv, err := aggregate.NewConversation("")
	if err != nil {
		t.Fatal(err)
	}
	head, err := d.HeadPrompt(t.Context(), conv, driver)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(head, prompt.SystemPrompt("resident")) {
		t.Fatal("an ordinary room's head carries the resident prompt")
	}
}
