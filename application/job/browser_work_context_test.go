package job

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/prompt"
	repopersona "github.com/jahrulnr/nusashell/infrastructure/repository/persona"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

// browserWorkDeps is headDeps plus the persona repository, so a room can
// run a named persona and the section order test sees every neighbor.
func browserWorkDeps(t *testing.T) (Deps, EnvironmentBundle) {
	t.Helper()
	d, driver := headDeps(t, &scriptedSkillsStore{catalog: deltaCatalog("alpha")})
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	d.Personas = repopersona.New(db)
	return d, driver
}

// browserWorklessHead rebuilds what the room's committed head and announced
// baselines looked like before the browser_work section existed: the same
// canonical join minus that one section, with its baseline dropped.
func browserWorklessHead(t *testing.T, d Deps, conv *aggregate.Conversation, driver EnvironmentDriver) (string, map[string]string) {
	t.Helper()
	sections, _, err := d.headSections(d.headCanonCtx(t.Context(), conv, driver), conv, driver)
	if err != nil {
		t.Fatal(err)
	}
	base := prompt.ConversationPrompt(conv.Role().HeadPrompt(), "", "")
	var kept []headSection
	for _, s := range sections {
		if s.name != headBrowserWork {
			kept = append(kept, s)
		}
	}
	announced := conv.Announced()
	delete(announced, headBrowserWork)
	return joinHead(base, kept), announced
}

// harnessAppendFailConvs fails only harness reminder writes — the owner
// lines and every other record pass through to the real repository.
type harnessAppendFailConvs struct{ drepo.Conversation }

func (r *harnessAppendFailConvs) AppendMessage(ctx context.Context, convID string, msg entity.Message) (bool, error) {
	if msg.UserType() == enum.LLMUserTypeHarness {
		return false, errors.New("harness append failed")
	}
	return r.Conversation.AppendMessage(ctx, convID, msg)
}

// The browser-work guidance is a standing head section: a fresh room's
// committed head carries it once, its announced baseline records it, and
// ordinary turns neither move the frozen head nor repeat it.
func TestBrowserWorkGuidanceCommitsWithHead(t *testing.T) {
	store := &scriptedSkillsStore{catalog: deltaCatalog("alpha")}
	d, driver := headDeps(t, store)
	seedRoom(t, d.Convs, "browser-work-room", "seed")
	svc := &headRecordingSvc{}

	conv := sendOn(t, t.Context(), d, "browser-work-room", "first", driver, svc)
	if !conv.HeadCommitted() {
		t.Fatal("turn 1 did not commit the head")
	}
	prompt1 := svc.calls[0].prompt
	guidance := prompt.SystemPrompt("browser-work")
	if !strings.Contains(prompt1, "# Context: browser_work\n\n"+guidance) {
		t.Fatalf("committed head lacks the browser-work section:\n%s", prompt1)
	}
	if strings.Index(prompt1, "# Context: browser_work") > strings.Index(prompt1, "# Skills") {
		t.Fatal("browser-work section must sit ahead of the skills section")
	}
	if n := strings.Count(prompt1, "rather than a separate headless browser"); n != 1 {
		t.Fatalf("guidance appears %d times in the head, want exactly 1", n)
	}
	requireAnnounced(t, conv, headBrowserWork, "rather than a separate headless browser")
	if got := len(headReminders(conv)); got != 0 {
		t.Fatalf("commit turn reminders = %d, want 0 — the head announces silently", got)
	}

	conv = sendOn(t, t.Context(), d, "browser-work-room", "second", driver, svc)
	if svc.calls[1].prompt != prompt1 {
		t.Fatal("turn 2 moved the committed head")
	}
	if got := len(headSectionReminders(conv)); got != 0 {
		t.Fatalf("quiet turn reminders = %d, want 0 — the guidance must not repeat", got)
	}
}

// A room whose head committed before the section existed keeps that head
// byte-identical: the guidance reaches the model once as an appended
// section-change reminder, the baseline advances, and the next turn is
// quiet. The provider's message view proves history only grows — every
// pre-upgrade message is an identical prefix of the upgraded input, the
// reminder lands after that prefix, and no second reminder is added.
func TestBrowserWorkReachesOldHeadAsOneReminder(t *testing.T) {
	store := &scriptedSkillsStore{catalog: deltaCatalog("alpha")}
	d, driver := headDeps(t, store)
	seedRoom(t, d.Convs, "old-head-room", "seed")
	svc := &headRecordingSvc{}

	conv := sendOn(t, t.Context(), d, "old-head-room", "first", driver, svc)
	oldHead, oldAnnounced := browserWorklessHead(t, d, conv, driver)
	conv.CommitHead(oldHead, oldAnnounced)
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}

	conv = sendOn(t, t.Context(), d, "old-head-room", "second", driver, svc)
	if svc.calls[1].prompt != oldHead {
		t.Fatal("the pre-existing head was rewritten — it must stay frozen")
	}
	if conv.Head() != oldHead {
		t.Fatal("the committed head string moved on an ordinary turn")
	}
	reminders := headSectionReminders(conv)
	if len(reminders) != 1 {
		t.Fatalf("reminders = %d, want exactly 1:\n%v", len(reminders), reminders)
	}
	if !strings.Contains(reminders[0], `Head section "browser_work"`) ||
		!strings.Contains(reminders[0], "rather than a separate headless browser") {
		t.Fatalf("browser-work reminder = %q", reminders[0])
	}
	requireAnnounced(t, conv, headBrowserWork, "rather than a separate headless browser")

	// The upgrade turn's provider input begins with exactly the messages
	// the previous call sent — the frozen prefix the prompt cache needs —
	// and the guidance arrives after it as one harness reminder.
	pre, upgraded := svc.calls[0].msgs, svc.calls[1].msgs
	if len(upgraded) < len(pre) || !slices.Equal(upgraded[:len(pre)], pre) {
		t.Fatalf("pre-upgrade messages are not an identical prefix of the upgraded input:\npre=%q\nupgraded=%q", pre, upgraded)
	}
	reminderAt := -1
	for i := len(pre); i < len(upgraded); i++ {
		if strings.Contains(upgraded[i], `Head section "browser_work"`) {
			if reminderAt >= 0 {
				t.Fatalf("upgraded input carries the reminder twice: %q", upgraded)
			}
			reminderAt = i
			if !strings.HasPrefix(upgraded[i], "user|harness|") ||
				!strings.Contains(upgraded[i], "rather than a separate headless browser") {
				t.Fatalf("guidance reminder = %q", upgraded[i])
			}
		}
	}
	if reminderAt < 0 {
		t.Fatalf("no browser_work reminder after the pre-upgrade prefix: %q", upgraded[len(pre):])
	}

	conv = sendOn(t, t.Context(), d, "old-head-room", "third", driver, svc)
	if svc.calls[2].prompt != oldHead {
		t.Fatal("turn 3 moved the frozen head")
	}
	if got := len(headSectionReminders(conv)); got != 1 {
		t.Fatalf("reminders after the baseline advanced = %d, want still 1", got)
	}
	// The next turn's input extends the upgraded one and still carries the
	// reminder exactly once — replayed history, never a second announcement.
	if next := svc.calls[2].msgs; len(next) < len(upgraded) || !slices.Equal(next[:len(upgraded)], upgraded) {
		t.Fatalf("turn 3 input does not extend the upgraded prefix:\nupgraded=%q\nnext=%q", upgraded, next)
	}
	count := 0
	for _, m := range svc.calls[2].msgs {
		if strings.Contains(m, `Head section "browser_work"`) {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("turn 3 provider input carries %d browser_work reminders, want 1", count)
	}
}

// When the reminder write fails, the announcement stays owed: the baseline
// does not advance and no partial reminder lands, so the next healthy turn
// delivers it once. This covers the AppendMessage seam only — a crash
// between a successful write and the baseline save can still repeat it.
func TestBrowserWorkReminderStaysOwedWhenAppendFails(t *testing.T) {
	store := &scriptedSkillsStore{catalog: deltaCatalog("alpha")}
	d, driver := headDeps(t, store)
	seedRoom(t, d.Convs, "owed-room", "seed")
	svc := &headRecordingSvc{}

	conv := sendOn(t, t.Context(), d, "owed-room", "first", driver, svc)
	oldHead, oldAnnounced := browserWorklessHead(t, d, conv, driver)
	conv.CommitHead(oldHead, oldAnnounced)
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}

	real := d.Convs
	d.Convs = &harnessAppendFailConvs{Conversation: real}

	conv, err := d.Convs.Load(t.Context(), "owed-room")
	if err != nil {
		t.Fatal(err)
	}
	user, err := entity.NewMessage(enum.RoleUser, "second")
	if err != nil {
		t.Fatal(err)
	}
	conv.Append(user)
	if _, err := d.Convs.AppendMessage(t.Context(), "owed-room", user); err != nil {
		t.Fatal(err)
	}
	if err := d.runTurn(t.Context(), "owed-room", conv, driver, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err == nil {
		t.Fatal("the turn succeeded over a failing reminder write")
	}
	if len(svc.calls) != 1 {
		t.Fatalf("provider calls = %d, want still 1 — the failed write precedes the model call", len(svc.calls))
	}

	stored, err := real.Load(t.Context(), "owed-room")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := stored.Announced()[headBrowserWork]; ok {
		t.Fatal("the announced baseline advanced despite the failed reminder write")
	}
	if got := len(headSectionReminders(stored)); got != 0 {
		t.Fatalf("the failed write still left %d reminders", got)
	}

	d.Convs = real
	conv = sendOn(t, t.Context(), d, "owed-room", "third", driver, svc)
	reminders := headSectionReminders(conv)
	if len(reminders) != 1 || !strings.Contains(reminders[0], `Head section "browser_work"`) {
		t.Fatalf("owed reminder = %v, want exactly one browser_work announcement", reminders)
	}
	requireAnnounced(t, conv, headBrowserWork, "rather than a separate headless browser")
}

// The section sits where the contract puts it: after the model notes and
// before the persona, on a room that has both neighbors.
func TestBrowserWorkSectionOrder(t *testing.T) {
	d, driver := browserWorkDeps(t)
	conv, err := aggregate.NewConversation("order-room")
	if err != nil {
		t.Fatal(err)
	}
	if err := conv.SetPersona("researcher"); err != nil {
		t.Fatal(err)
	}
	sections, _, err := d.headSections(dservice.WithModelID(t.Context(), "gpt-6.2-sol"), conv, driver)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, s := range sections {
		names = append(names, s.name)
	}
	modelAt := slices.Index(names, headModel)
	workAt := slices.Index(names, headBrowserWork)
	personaAt := slices.Index(names, headPersona)
	if modelAt < 0 || workAt < 0 || personaAt < 0 {
		t.Fatalf("sections = %v, want model, browser_work, and persona all present", names)
	}
	if modelAt > workAt || workAt > personaAt {
		t.Fatalf("section order = %v, want model < browser_work < persona", names)
	}
}
