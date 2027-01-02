package job

import (
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/prompt"
)

// restarted is the same server after a start: the store stays, the heads go.
func restarted(d Deps) Deps {
	d.Heads = NewRoomHeads()
	return d
}

func rebuiltNotes(msgs []entity.Message) int {
	n := 0
	for _, m := range msgs {
		n += strings.Count(m.Content(), headRebuiltNote)
	}
	return n
}

// A new version's base prompt reaches a thread of the old version on its first
// turn after the start. While the server runs, the head stands as it was built.
func TestNewBasePromptReachesAnOldThreadAfterAStart(t *testing.T) {
	d, driver := headDeps(t, &scriptedSkillsStore{catalog: deltaCatalog("alpha")})
	seedRoom(t, d.Convs, "room", "seed")
	svc := &headRecordingSvc{}
	conv := sendOn(t, t.Context(), d, "room", "one", driver, svc)

	// The server that ran until now shipped other rules.
	base := prompt.ConversationPrompt(conv.Role().HeadPrompt(), "", "")
	old := strings.Replace(conv.Head(), base, "RULES OF THE OLD VERSION", 1)
	conv.CommitHead(old, conv.Announced())
	d.Heads.keep(conv)
	sendOn(t, t.Context(), d, "room", "two", driver, svc)
	if svc.calls[1].prompt != old {
		t.Fatal("the head moved while the server ran")
	}

	sendOn(t, t.Context(), restarted(d), "room", "three", driver, svc)
	if got := svc.calls[2].prompt; !strings.HasPrefix(got, base) || strings.Contains(got, "RULES OF THE OLD VERSION") {
		t.Fatalf("the turn after the start still sends the old rules:\n%.200s", got)
	}
}

// With nothing changed, a start leaves the request as it was, byte for byte:
// the same prompt, the same messages, and nothing said twice.
func TestAStartWithoutChangesKeepsTheRequest(t *testing.T) {
	d, driver := headDeps(t, &scriptedSkillsStore{catalog: deltaCatalog("alpha")})
	seedRoom(t, d.Convs, "room", "seed")
	svc := &headRecordingSvc{}
	web := valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}
	turn := func(d Deps, text string) {
		t.Helper()
		conv := loadRoom(t, d, "room")
		user, err := entity.NewMessage(enum.RoleUser, text)
		if err != nil {
			t.Fatal(err)
		}
		conv.Append(user)
		if _, err := d.Convs.AppendMessage(t.Context(), "room", user); err != nil {
			t.Fatal(err)
		}
		if err := d.runTurn(t.Context(), "room", conv, driver, nil, entity.Model{}, svc, nil, nil, web); err != nil {
			t.Fatal(err)
		}
	}
	turn(d, "one")
	for i, text := range []string{"two", "three"} {
		turn(restarted(d), text)
		before, after := svc.calls[i], svc.calls[i+1]
		if before.prompt != after.prompt {
			t.Fatal("the head changed over a start")
		}
		if len(after.msgs) <= len(before.msgs) || strings.Join(after.msgs[:len(before.msgs)], "\n") != strings.Join(before.msgs, "\n") {
			t.Fatalf("the request no longer begins with the previous one:\n%q\n%q", before.msgs, after.msgs)
		}
	}
	conv := loadRoom(t, d, "room")
	if got := len(recordReminders(conv, "origin")); got != 1 {
		t.Fatalf("origin notes = %d, want 1: a start must not repeat it", got)
	}
	if got := rebuiltNotes(conv.Messages()); got != 0 {
		t.Fatalf("rebuilt notes = %d, want 0: no older note stands against the head", got)
	}
}

// A change that happened while the server was down leaves an older section note
// in the history that says something else. The rebuilt head says once that it
// replaces such notes, and again only after a new one.
func TestARebuiltHeadReplacesOlderSectionNotes(t *testing.T) {
	store := &scriptedSkillsStore{catalog: deltaCatalog("alpha")}
	d, driver := headDeps(t, store)
	seedRoom(t, d.Convs, "room", "seed")
	svc := &headRecordingSvc{}
	sendOn(t, t.Context(), d, "room", "one", driver, svc)
	store.catalog = deltaCatalog("alpha", "beta")
	conv := sendOn(t, t.Context(), d, "room", "two", driver, svc)
	if len(headSectionReminders(conv)) != 1 {
		t.Fatal("fixture: the change was not announced")
	}

	store.catalog = deltaCatalog("alpha") // beta removed while the server was down
	for i, want := range []int{1, 1} {
		d = restarted(d)
		conv = sendOn(t, t.Context(), d, "room", "after a start", driver, svc)
		if strings.Contains(svc.calls[len(svc.calls)-1].prompt, "- beta [builtin]") {
			t.Fatal("the rebuilt head lists a skill that is gone")
		}
		if got := rebuiltNotes(conv.Messages()); got != want {
			t.Fatalf("start %d: rebuilt notes = %d, want %d", i+1, got, want)
		}
	}
	// The note is the last word on the sections, ahead of the answer.
	msgs := svc.calls[2].msgs
	if last := msgs[len(msgs)-1]; !strings.Contains(last, headRebuiltNote) {
		t.Fatalf("the model reads %q last, want the rebuilt note", last)
	}

	store.catalog = deltaCatalog("alpha", "gamma")
	sendOn(t, t.Context(), d, "room", "announced again", driver, svc)
	conv = sendOn(t, t.Context(), restarted(d), "room", "after another start", driver, svc)
	if got := rebuiltNotes(conv.Messages()); got != 2 {
		t.Fatalf("rebuilt notes = %d, want 2: a newer section note needs its own", got)
	}
}

// A released worker room was told its limits in its history, and nothing else
// remembers that now. The first turn withdraws them, once.
func TestAReleasedWorkerNoteIsWithdrawnOnce(t *testing.T) {
	d, driver := headDeps(t, &scriptedSkillsStore{catalog: deltaCatalog("alpha")})
	seedRoom(t, d.Convs, "room", "seed")
	note, err := entity.NewMessage(enum.RoleUser, entity.ReminderText(entity.RecordReminder("worker", "this room is a read-only worker of thread c_parent.")))
	if err != nil {
		t.Fatal(err)
	}
	note.SetUserType(enum.LLMUserTypeHarness)
	if _, err := d.Convs.AppendMessage(t.Context(), "room", note); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		d = restarted(d)
		sendOn(t, t.Context(), d, "room", "go on", driver, &headRecordingSvc{})
	}
	got := 0
	for _, m := range loadRoom(t, d, "room").Messages() {
		got += strings.Count(m.Content(), `Head section "worker" was removed.`)
	}
	if got != 1 {
		t.Fatalf("withdrawals = %d, want 1", got)
	}
}

// An edit that takes a section note away makes the turn build the head again:
// the note is gone, so the head must say what it said. An edit that takes none
// keeps the head, whatever changed meanwhile.
func TestAnEditThatDropsANoteRebuildsTheHead(t *testing.T) {
	svc := &captureSvc{}
	d := hydrationDeps(t, svc)
	conv := seedRoom(t, d.Convs, "room", "original")
	conv.SetProviderID("gw1")
	conv.SetModelID("m1")
	conv.SetWorkspace("/ws/one")
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	driver := d.Environments[enum.EnvironmentLocal]
	model, _ := mustProviderModel(t, d, "gw1", "m1")
	run := func(text string) {
		t.Helper()
		conv := loadRoom(t, d, "room")
		if text != "" {
			conv.SetWorkspace("/ws/two")
			if err := d.Convs.Save(t.Context(), conv); err != nil {
				t.Fatal(err)
			}
			user, err := entity.NewMessage(enum.RoleUser, text)
			if err != nil {
				t.Fatal(err)
			}
			conv.Append(user)
			if _, err := d.Convs.AppendMessage(t.Context(), "room", user); err != nil {
				t.Fatal(err)
			}
		}
		if err := d.runTurn(t.Context(), "room", conv, driver, nil, model, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
			t.Fatal(err)
		}
	}
	edit := func(msgID string) {
		t.Helper()
		j := &Edit{Deps: d, MsgID: msgID, Input: valueobject.UserInput{Text: "edited"}}
		j.Bind("room", nil)
		if err := j.Execute(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	run("")
	run("second")
	run("third")
	conv = loadRoom(t, d, "room")
	if len(headReminders(conv)) != 1 {
		t.Fatalf("fixture: workspace notes = %d, want 1", len(headReminders(conv)))
	}
	var owner []string
	for _, m := range conv.Messages() {
		if m.Role() == enum.RoleUser && !m.Reminder() {
			owner = append(owner, m.ID())
		}
	}

	edit(owner[2]) // after the note
	if !strings.Contains(svc.sawPrompt, "/ws/one") {
		t.Fatal("an edit after the note moved the head")
	}
	edit(owner[1]) // before the note
	if strings.Contains(svc.sawPrompt, "/ws/one") || !strings.Contains(svc.sawPrompt, "/ws/two") {
		t.Fatal("the edit dropped the note, and the head still names the old workspace")
	}
}

// What a room's head survives, and what ends it.
func TestRoomHeadsLifetime(t *testing.T) {
	d, driver := headDeps(t, &scriptedSkillsStore{catalog: deltaCatalog("alpha")})
	now := time.Now()
	d.Heads.now = func() time.Time { return now }
	seedRoom(t, d.Convs, "room", "seed")
	conv := sendOn(t, t.Context(), d, "room", "one", driver, &headRecordingSvc{})
	kept := func(id string) bool {
		d.Heads.mu.Lock()
		defer d.Heads.mu.Unlock()
		_, ok := d.Heads.rooms[id]
		return ok
	}

	dst, err := conv.Fork()
	if err != nil {
		t.Fatal(err)
	}
	fork := &Fork{Deps: d, Ctx: t.Context(), Dst: dst}
	fork.Bind("room", nil)
	if err := fork.Execute(t.Context()); err != nil {
		t.Fatal(err)
	}
	if loadRoom(t, d, dst.ID()).Head() != conv.Head() {
		t.Fatal("the copy does not go on under the head its history was sent with")
	}

	clearJob := &Clear{Deps: d, Ctx: t.Context()}
	clearJob.Bind(dst.ID(), nil)
	if err := clearJob.Execute(t.Context()); err != nil {
		t.Fatal(err)
	}
	if kept(dst.ID()) || !kept("room") {
		t.Fatal("a clear must end that room's head and no other")
	}

	// A day without a turn: another room's turn drops it.
	seedRoom(t, d.Convs, "other", "seed")
	now = now.Add(roomHeadIdle)
	sendOn(t, t.Context(), d, "other", "one", driver, &headRecordingSvc{})
	if !kept("room") {
		t.Fatal("the head went before its time")
	}
	now = now.Add(time.Second)
	seedRoom(t, d.Convs, "third", "seed")
	sendOn(t, t.Context(), d, "third", "one", driver, &headRecordingSvc{})
	if kept("room") || !kept("other") {
		t.Fatal("an idle room's head must go, a used one must stay")
	}
}
