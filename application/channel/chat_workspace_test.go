package appchannel

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func chatsRoot(root string) func() (string, error) {
	return func() (string, error) { return root, nil }
}

// A message a group chat delivers: groups only become turns when the account
// is addressed.
func groupMsg(chatID, id, text string) dservice.InboundMessage {
	in := msg(chatID, id, text)
	in.Group, in.Addressed = true, true
	return in
}

// A fresh chat's room works in the chat's own folder, and the folder exists
// by the time the turn runs — the turn's driver opens it.
func TestFreshChatRoomGetsItsOwnWorkspace(t *testing.T) {
	app, _, runner, rooms, repo := setup(t)
	root := t.TempDir()
	app.UseChatWorkspace(chatsRoot(root))
	ctx := context.Background()

	app.process(ctx, msg("42", "42:1", "hello"))
	if len(runner.calls) != 1 {
		t.Fatalf("runs = %+v", runner.calls)
	}
	want := filepath.Join(root, "telegram", "42")
	if got := runner.calls[0].workspace; got != want {
		t.Fatalf("turn workspace = %q, want %q", got, want)
	}
	if !runner.calls[0].workspaceReady {
		t.Fatal("the chat's folder must exist before the turn runs")
	}
	if info := rooms.infos[runner.calls[0].convID]; info.Workspace != want {
		t.Fatalf("room workspace = %q, want %q", info.Workspace, want)
	}
	chat, _ := valueobject.NewChatRef("telegram", "42", "")
	if l, err := repo.Find(ctx, chat); err != nil || l.ConversationID() != runner.calls[0].convID {
		t.Fatalf("link = %+v, %v", l, err)
	}
}

// A group's room gets the group's own folder — one folder for the group,
// whoever speaks in it.
func TestFreshGroupRoomGetsTheGroupWorkspace(t *testing.T) {
	app, _, runner, _, _ := setup(t)
	root := t.TempDir()
	app.UseChatWorkspace(chatsRoot(root))
	app.process(context.Background(), groupMsg("-100123", "-100123:1", "hello"))
	if len(runner.calls) != 1 {
		t.Fatalf("runs = %+v", runner.calls)
	}
	if want := filepath.Join(root, "telegram", "-100123"); runner.calls[0].workspace != want {
		t.Fatalf("group workspace = %q, want %q", runner.calls[0].workspace, want)
	}
	if !runner.calls[0].workspaceReady {
		t.Fatal("the group's folder must exist before the turn runs")
	}
}

// A folder that cannot be made answers the chat with the reason: no link is
// saved and no turn runs. The room never falls back to another folder.
func TestChatWorkspaceFailureAnswersAndOpensNoRoom(t *testing.T) {
	app, ch, runner, rooms, repo := setup(t)
	// A root under a regular file: MkdirAll cannot create anything below it.
	root := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(root, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	app.UseChatWorkspace(chatsRoot(root))
	app.process(context.Background(), msg("42", "42:1", "hello"))
	if len(runner.calls) != 0 {
		t.Fatalf("a turn ran without a workspace: %+v", runner.calls)
	}
	if len(rooms.infos) != 0 {
		t.Fatalf("a room was opened: %+v", rooms.infos)
	}
	chat, _ := valueobject.NewChatRef("telegram", "42", "")
	if _, err := repo.Find(context.Background(), chat); err == nil {
		t.Fatal("the chat was linked to a room it never opened")
	}
	got := ch.take()
	if len(got) != 1 || !strings.HasPrefix(got[0], "42: Could not prepare this chat's workspace: ") {
		t.Fatalf("sent = %q", got)
	}
}

// A room that already holds a workspace, or lives in a project, is never
// touched: the owner's rebind and the resident room keep their folder. A
// resident or watch room nobody bound yet is the same: NusaBoss's folders are
// its own, never a chat's.
func TestExistingBoundRoomKeepsItsWorkspace(t *testing.T) {
	cases := map[string]drepo.ConversationInfo{
		"owner rebind": {ID: "c_existing", Workspace: "/x"},
		"in a project": {ID: "c_existing", ProjectID: "p1"},
		"resident":     {ID: "c_existing", Marks: valueobject.RoomMarks{Resident: true}},
		"watch room":   {ID: "c_existing", Marks: valueobject.RoomMarks{WatchOf: "c_boss"}}}
	for name, existing := range cases {
		app, _, runner, rooms, repo := setup(t)
		app.UseChatWorkspace(chatsRoot(t.TempDir()))
		ctx := context.Background()
		linkChat(t, repo, "42", "c_existing")
		rooms.infos["c_existing"] = existing
		app.process(ctx, msg("42", "42:1", "hello"))
		if len(runner.calls) != 1 {
			t.Fatalf("%s: runs = %+v", name, runner.calls)
		}
		if got := runner.calls[0].workspace; got != "" {
			t.Fatalf("%s: turn workspace = %q, want the room's own binding untouched", name, got)
		}
		if got := rooms.infos["c_existing"].Workspace; got != existing.Workspace {
			t.Fatalf("%s: room workspace = %q, want %q", name, got, existing.Workspace)
		}
	}
}

// A room with no workspace and no project adopts its chat's folder on its
// next channel turn — once. Nothing re-derives it afterwards, whatever the
// configured root becomes.
func TestExistingUnboundRoomAdoptsOnceAndKeepsIt(t *testing.T) {
	app, _, runner, rooms, repo := setup(t)
	ctx := context.Background()
	// A room opened before the feature existed: linked, no workspace.
	linkChat(t, repo, "42", "c_old")
	rooms.infos["c_old"] = drepo.ConversationInfo{ID: "c_old"}

	first := t.TempDir()
	app.UseChatWorkspace(chatsRoot(first))
	app.process(ctx, msg("42", "42:1", "hello"))
	if len(runner.calls) != 1 {
		t.Fatalf("runs = %+v", runner.calls)
	}
	adopted := filepath.Join(first, "telegram", "42")
	if got := runner.calls[0].workspace; got != adopted {
		t.Fatalf("adopted workspace = %q, want %q", got, adopted)
	}
	if !runner.calls[0].workspaceReady {
		t.Fatal("the adopted folder must exist before the turn runs")
	}

	// A new root changes nothing: the room is bound, so no later turn
	// derives a folder for it again.
	second := t.TempDir()
	app.UseChatWorkspace(chatsRoot(second))
	app.process(ctx, msg("42", "42:2", "again"))
	if len(runner.calls) != 2 {
		t.Fatalf("runs = %+v", runner.calls)
	}
	if got := runner.calls[1].workspace; got != "" {
		t.Fatalf("a bound room was moved to %q", got)
	}
	if got := rooms.infos["c_old"].Workspace; got != adopted {
		t.Fatalf("room workspace = %q, want %q", got, adopted)
	}
	if _, err := os.Stat(filepath.Join(second, "telegram", "42")); err == nil {
		t.Fatal("the later root got a folder for a room that is already bound")
	}
}

// A composition with no chat-workspace root wired leaves every room on the
// driver's own default: no folder is made and no turn names one.
func TestNoChatWorkspaceRootSkipsAssignment(t *testing.T) {
	app, _, runner, _, _ := setup(t)
	app.process(context.Background(), msg("42", "42:1", "hello"))
	if len(runner.calls) != 1 || runner.calls[0].workspace != "" {
		t.Fatalf("runs = %+v", runner.calls)
	}
}

// A contact whose policy grants "@room" receives a reply's file from the
// room's own chat folder: the grant resolves to that folder for the delivery
// check, or a file made in the room could never leave it.
func TestReplyFileFromTheChatWorkspaceReachesTheContact(t *testing.T) {
	app, ch, runner, rooms, _ := setup(t)
	root := t.TempDir()
	app.UseChatWorkspace(chatsRoot(root))
	access := valueobject.AccessRules{
		Tools:    []valueobject.AccessCategory{valueobject.AccessReadWorkspace, valueobject.AccessSendFiles},
		Folders:  []string{valueobject.AccessRoomFolder},
		Projects: []string{"*"},
		Runtimes: []enum.Runtime{enum.RuntimeHarness},
	}
	app.UseContacts(&fakeContacts{access: &access})

	ws := filepath.Join(root, "telegram", "42")
	rooms.roots = []string{ws}
	// The turn's answer carries the rules the job resolved: @room is the
	// room's own folder by then.
	resolved := access.ForRoom(ws)
	runner.runAccess = &resolved
	runner.during = func() {
		if err := os.WriteFile(filepath.Join(ws, "report.txt"), []byte("numbers"), 0o600); err != nil {
			t.Error(err)
		}
	}
	runner.shape = func(reply *entity.Message) {
		reply.SetContent("here [the report](" + filepath.Join(ws, "report.txt") + ")")
	}
	app.process(context.Background(), msg("42", "42:1", "report please"))

	got := ch.take()
	if len(got) != 2 {
		t.Fatalf("sent = %q, want the reply text and its file", got)
	}
	if got[0] != "42: here the report" {
		t.Fatalf("text = %q", got[0])
	}
	if !strings.HasPrefix(got[1], "42: file report.txt text/plain") || !strings.HasSuffix(got[1], " numbers") {
		t.Fatalf("file = %q", got[1])
	}
}

// The guest built-in carries send_files: a guest-scoped contact receives
// a reply's file from the room's own chat folder like any other grant —
// the outbound gate's AllowsTool(send_files) check passes for it.
func TestGuestReplyFileFromTheChatWorkspaceReachesTheContact(t *testing.T) {
	app, ch, runner, rooms, _ := setup(t)
	root := t.TempDir()
	app.UseChatWorkspace(chatsRoot(root))
	guest, ok := aggregate.BuiltinAccessPolicy(valueobject.ContactPolicyGuest)
	if !ok {
		t.Fatal("guest is not built in")
	}
	access := guest.Rules()
	app.UseContacts(&fakeContacts{access: &access})

	ws := filepath.Join(root, "telegram", "42")
	rooms.roots = []string{ws}
	// The turn's answer carries the rules the job resolved: @room is the
	// room's own folder by then.
	resolved := access.ForRoom(ws)
	runner.runAccess = &resolved
	runner.during = func() {
		if err := os.WriteFile(filepath.Join(ws, "report.txt"), []byte("numbers"), 0o600); err != nil {
			t.Error(err)
		}
	}
	runner.shape = func(reply *entity.Message) {
		reply.SetContent("here [the report](" + filepath.Join(ws, "report.txt") + ")")
	}
	app.process(context.Background(), msg("42", "42:1", "report please"))

	got := ch.take()
	if len(got) != 2 {
		t.Fatalf("sent = %q, want the reply text and its file", got)
	}
	if got[0] != "42: here the report" {
		t.Fatalf("text = %q", got[0])
	}
	if !strings.HasPrefix(got[1], "42: file report.txt text/plain") || !strings.HasSuffix(got[1], " numbers") {
		t.Fatalf("file = %q", got[1])
	}
}
