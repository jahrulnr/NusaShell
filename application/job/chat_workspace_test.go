package job

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// chatRoomDeps is contactJobDeps plus a chats.workspace root: the room lives
// in <root>/telegram/42 and the resolver answers <root>, as the composition
// does from live config.
func chatRoomDeps(t *testing.T, svc dservice.TextModelService, contacts *fakeContactAccess, root string) (Deps, *aggregate.Conversation) {
	t.Helper()
	d := contactJobDeps(t, svc, contacts, filepath.Join(root, "telegram", "42"))
	d.ChatWorkspaceRoot = func() (string, error) { return root, nil }
	conv, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	return d, conv
}

// builtinRules is a contact policy's rules as the store holds them.
func builtinRules(t *testing.T, id valueobject.PolicyID) valueobject.AccessRules {
	t.Helper()
	p, ok := aggregate.BuiltinAccessPolicy(id)
	if !ok {
		t.Fatalf("builtin policy %q missing", id)
	}
	return p.Rules()
}

// A trusted contact in a room that works in the chat's own folder is
// admitted, its built-in "@room" grant resolves to that folder, and the
// folder-bound tools are offered inside it — while exec, owner memory,
// and the browser stay closed.
func TestTrustedContactInItsChatWorkspaceIsAdmittedWithRoomTools(t *testing.T) {
	root := t.TempDir()
	ran := false
	svc := &scriptedTurn{tool: "read_file"}
	contacts := &fakeContactAccess{adm: admittedContact(builtinRules(t, valueobject.ContactPolicyTrusted))}
	d, conv := chatRoomDeps(t, svc, contacts, root)
	// The built-in trusted policy starts with every checkpoint off
	// (#127): the wired guard proves none is asked.
	guard := &fakeGuard{}
	d.Guard = guard
	bundle := d.Environments[enum.EnvironmentLocal].(EnvironmentBundle)
	bundle.Tools["read_file"] = spyTool{name: "read_file", ran: &ran}
	d.Environments[enum.EnvironmentLocal] = bundle

	source := valueobject.NewChatSource("telegram", "Ana", false, "", 0)
	source.Actor = &valueobject.ChannelActor{ChatID: "42", Identities: []valueobject.ContactIdentity{{Channel: "telegram", ExternalID: "ana"}}}
	bound, adm, err := d.bindContactAccess(t.Context(), conv, EnvironmentBundle{}, source, nil)
	if err != nil {
		t.Fatalf("a room in its own chat workspace was refused: %v", err)
	}
	// The built-in grant names "@room": resolved for this room it is the
	// room's own folder, never the literal token.
	if !adm.Access.AllowsFolder(conv.Workspace()) {
		t.Fatalf("the trusted grant did not resolve @room to %q: %v", conv.Workspace(), adm.Access.Folders)
	}
	for _, folder := range adm.Access.Folders {
		if folder == valueobject.AccessRoomFolder {
			t.Fatal("the admission kept the literal @room grant")
		}
	}
	// The gate classifies the workspace by the turn's rules: the room's
	// own folder hosts read and write; the categories the policy
	// withholds — exec, owner memory, the browser — stay closed.
	turnCtx := dservice.WithWorkspaceDir(bound, conv.Workspace())
	for _, name := range []string{"read_file", "write_file", "apply_patch", "search"} {
		if !restrictedToolAllowed(turnCtx, testSchema(t, name)) {
			t.Errorf("%s refused inside the trusted contact's own chat workspace", name)
		}
	}
	for _, name := range []string{"exec", "exec_session", "memory", "update_plan"} {
		if restrictedToolAllowed(turnCtx, testSchema(t, name)) {
			t.Errorf("%s offered to a trusted contact", name)
		}
	}
	if restrictedToolAllowed(turnCtx, testSchema(t, "browser_navigate").WithMCPServer("browser")) {
		t.Error("the browser server was offered to a trusted contact")
	}

	// The whole send path agrees: the granted call reaches its executor.
	if err := send(t, d, nil, channelOpts()); err != nil {
		t.Fatal(err)
	}
	if !ran {
		t.Fatal("the granted read_file never reached its executor")
	}
	loaded, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	ranTool := false
	for _, m := range loaded.Messages() {
		for _, tc := range m.ToolCalls() {
			if tc.Name() == "read_file" && strings.Contains(tc.Output(), "spy-ok") {
				ranTool = true
			}
		}
	}
	if !ranTool {
		t.Fatal("the admitted read_file did not record its result")
	}
	for _, c := range []enum.GuardCheckpoint{enum.GuardInput, enum.GuardTool, enum.GuardReply} {
		if qs := guard.called(c); len(qs) != 0 {
			t.Fatalf("guard %s queries = %+v, want none — trusted starts with every checkpoint off (#127)", c, qs)
		}
	}
}

// The opt-in default end to end (#127): a trusted contact is admitted
// with no guard model assigned at all — Deps.Guard stays nil, so any
// checkpoint still on would fail closed and withhold the reply.
func TestTrustedContactAdmittedWithNoGuardModel(t *testing.T) {
	root := t.TempDir()
	svc := &scriptedTurn{}
	contacts := &fakeContactAccess{adm: admittedContact(builtinRules(t, valueobject.ContactPolicyTrusted))}
	d, _ := chatRoomDeps(t, svc, contacts, root)
	// d.Guard is deliberately nil: "no guard model is assigned".
	j := guardSendJob(d, "hi", channelOpts(), nil, nil)
	if err := runGuardSend(t, j); err != nil {
		t.Fatalf("a trusted contact was refused with no guard model: %v", err)
	}
	if j.ChannelReply == nil || j.ChannelReply.ReplyText != "done" || j.ChannelReply.Declined {
		t.Fatalf("channel reply = %+v, want the turn's answer delivered", j.ChannelReply)
	}
	conv := guardMessages(t, d, "room")
	for _, m := range conv.Messages() {
		if _, guarded := m.GuardFeedback(); guarded {
			t.Fatal("a guard line landed for an all-off trusted turn")
		}
	}
}

// A custom policy that grants "@room" resolves to the room's own folder: the
// folder-bound tools are offered there and nowhere else.
func TestRoomFolderGrantResolvesToTheChatWorkspace(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	rules := valueobject.AccessRules{
		Tools:    []valueobject.AccessCategory{valueobject.AccessReadWorkspace, valueobject.AccessWriteWorkspace},
		Folders:  []string{valueobject.AccessRoomFolder},
		Projects: []string{"*"},
		Runtimes: []enum.Runtime{enum.RuntimeHarness},
	}
	svc := &scriptedTurn{}
	contacts := &fakeContactAccess{adm: admittedContact(rules)}
	d, conv := chatRoomDeps(t, svc, contacts, root)
	source := valueobject.NewChatSource("telegram", "Ana", false, "", 0)
	source.Actor = &valueobject.ChannelActor{ChatID: "42", Identities: []valueobject.ContactIdentity{{Channel: "telegram", ExternalID: "ana"}}}
	bound, adm, err := d.bindContactAccess(t.Context(), conv, EnvironmentBundle{}, source, nil)
	if err != nil {
		t.Fatal(err)
	}
	room := conv.Workspace()
	if !adm.Access.AllowsFolder(room) {
		t.Fatalf("the admission kept the literal %q: %v", valueobject.AccessRoomFolder, adm.Access.Folders)
	}
	boundRules, ok := dservice.ContactAccessFrom(bound)
	if !ok || !boundRules.AllowsFolder(room) || boundRules.AllowsFolder(outside) {
		t.Fatalf("bound rules = %+v, want the room's folder only", boundRules.Folders)
	}
	turnCtx := dservice.WithWorkspaceDir(bound, room)
	for _, name := range []string{"read_file", "write_file", "apply_patch"} {
		if !restrictedToolAllowed(turnCtx, testSchema(t, name)) {
			t.Errorf("%s refused inside the room's own chat workspace", name)
		}
	}
	inside := filepath.Join(room, "notes.txt")
	if !boundRules.AllowsPath(room, []string{room}, inside) {
		t.Fatal("a file in the room's own folder was refused")
	}
	if boundRules.AllowsPath(room, []string{room}, filepath.Join(outside, "notes.txt")) {
		t.Fatal("a file outside the room's own folder was allowed")
	}
	// The refusal of a turn still bound to another folder is unchanged.
	foreign := t.TempDir()
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	conv.SetWorkspace(foreign)
	if _, _, err := d.bindContactAccess(t.Context(), conv, EnvironmentBundle{}, source, nil); err == nil ||
		apperror.As(err).StatusCode() != 403 {
		t.Fatalf("a room bound outside the grant = %v, want a 403", err)
	}
}

// The owner's rebind is final: a room working in a folder that is not its
// chat's own stays out of reach of a policy that only grants "@room".
func TestRoomReboundOutsideItsChatWorkspaceNeedsAGrant(t *testing.T) {
	root := t.TempDir()
	rules := valueobject.AccessRules{
		Tools:    []valueobject.AccessCategory{valueobject.AccessReadWorkspace},
		Folders:  []string{valueobject.AccessRoomFolder},
		Projects: []string{"*"},
		Runtimes: []enum.Runtime{enum.RuntimeHarness},
	}
	svc := &scriptedTurn{}
	contacts := &fakeContactAccess{adm: admittedContact(rules)}
	d := contactJobDeps(t, svc, contacts, t.TempDir())
	d.ChatWorkspaceRoot = func() (string, error) { return root, nil }
	conv, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	source := valueobject.NewChatSource("telegram", "Ana", false, "", 0)
	source.Actor = &valueobject.ChannelActor{ChatID: "42", Identities: []valueobject.ContactIdentity{{Channel: "telegram", ExternalID: "ana"}}}
	if _, _, err := d.bindContactAccess(t.Context(), conv, EnvironmentBundle{}, source, nil); err == nil {
		t.Fatal("a room outside its chat workspace was admitted by @room alone")
	} else if apperror.As(err).StatusCode() != 403 {
		t.Fatalf("refusal = %v, want a 403", err)
	}
}

// A root that cannot be resolved is not a room-wide refusal: the @room grant
// resolves to nothing and the room's own workspace is judged as before.
func TestUnresolvableChatRootDropsRoomFolder(t *testing.T) {
	dir := t.TempDir()
	svc := &scriptedTurn{}
	contacts := &fakeContactAccess{adm: admittedContact(builtinRules(t, valueobject.ContactPolicyOwner))}
	d := contactJobDeps(t, svc, contacts, dir)
	d.ChatWorkspaceRoot = func() (string, error) { return "", context.Canceled }
	conv, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	source := valueobject.NewChatSource("telegram", "Ana", false, "", 0)
	source.Actor = &valueobject.ChannelActor{ChatID: "42", Identities: []valueobject.ContactIdentity{{Channel: "telegram", ExternalID: "ana"}}}
	if _, _, err := d.bindContactAccess(t.Context(), conv, EnvironmentBundle{}, source, nil); err != nil {
		t.Fatalf("the owner's wildcard grant was refused: %v", err)
	}
}

// A sender whose policy grants "@room" folds into its own room's turn: the
// running turn's rules are resolved, so the sender's grant is resolved the
// same way before the two are compared — otherwise every fold from such a
// policy would be refused and queue instead.
func TestFoldAdmitsRoomFolderGrant(t *testing.T) {
	root := t.TempDir()
	rules := valueobject.AccessRules{
		Tools:    []valueobject.AccessCategory{valueobject.AccessReadWorkspace, valueobject.AccessWriteWorkspace},
		Folders:  []string{valueobject.AccessRoomFolder},
		Projects: []string{"*"},
		Runtimes: []enum.Runtime{enum.RuntimeHarness},
	}
	svc := &scriptedTurn{}
	contacts := &fakeContactAccess{adm: admittedContact(rules)}
	d, conv := chatRoomDeps(t, svc, contacts, root)
	source := valueobject.NewChatSource("telegram", "Ana", false, "", 0)
	source.Actor = &valueobject.ChannelActor{ChatID: "42", Identities: []valueobject.ContactIdentity{{Channel: "telegram", ExternalID: "ana"}}}
	in := valueobject.UserInput{Text: "and one more thing", Chat: &source}

	resolved := rules.ForRoom(conv.Workspace())
	if !d.steerAdmits(t.Context(), "room", resolved, nil, in) {
		t.Fatal("an @room sender could not fold into its own room's turn")
	}
	// A turn reaching a folder the sender lacks still does not fold.
	wider := resolved.Clone()
	wider.Folders = append(wider.Folders, filepath.Join(root, "elsewhere"))
	if d.steerAdmits(t.Context(), "room", wider, nil, in) {
		t.Fatal("a turn with a folder the sender lacks folded")
	}
}
