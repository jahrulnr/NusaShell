package valueobject

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func mustChat(t *testing.T, channel, chatID, thread string) ChatRef {
	t.Helper()
	ref, err := NewChatRef(channel, chatID, thread)
	if err != nil {
		t.Fatal(err)
	}
	return ref
}

// The encoding is the contract: a directory name per chat, and the same
// chat always the same name.
func TestChatWorkspaceDirEncoding(t *testing.T) {
	root := "/srv/chats"
	cases := []struct {
		channel, chatID, thread string
		want                    string
	}{
		{"whatsapp", "6281234567890@s.whatsapp.net", "", "/srv/chats/whatsapp/6281234567890@s.whatsapp.net"},
		{"telegram", "-1001234567890", "", "/srv/chats/telegram/-1001234567890"},
		{"telegram", "-100123", "42", "/srv/chats/telegram/-100123~42"},
		{"whatsapp", "1234567890@g.us", "", "/srv/chats/whatsapp/1234567890@g.us"},
		// Uppercase, underscore, tilde, and everything else escape.
		{"telegram", "A", "", "/srv/chats/telegram/_41"},
		{"telegram", "_41", "", "/srv/chats/telegram/_5f41"},
		{"telegram", "a_b", "", "/srv/chats/telegram/a_5fb"},
		{"telegram", "a~b", "", "/srv/chats/telegram/a_7eb"},
		{"telegram", "a b", "", "/srv/chats/telegram/a_20b"},
		{"telegram", "a:b", "", "/srv/chats/telegram/a_3ab"},
		{"telegram", "a%b", "", "/srv/chats/telegram/a_25b"},
		{"telegram", "a/b", "", "/srv/chats/telegram/a_2fb"},
		{"telegram", `a\b`, "", `/srv/chats/telegram/a_5cb`},
		// A leading or trailing dot is encoded; a middle one stays.
		{"telegram", ".", "", "/srv/chats/telegram/_2e"},
		{"telegram", "..", "", "/srv/chats/telegram/_2e_2e"},
		{"telegram", ".hidden", "", "/srv/chats/telegram/_2ehidden"},
		{"telegram", "a.", "", "/srv/chats/telegram/a_2e"},
		{"telegram", "a.b", "", "/srv/chats/telegram/a.b"},
		// A non-ASCII id escapes byte by byte, so the name stays ASCII.
		{"telegram", "ñ", "", "/srv/chats/telegram/_c3_b1"},
		// The channel segment is encoded by the same rule.
		{"Telegram", "1", "", "/srv/chats/_54elegram/1"},
	}
	for _, tc := range cases {
		got, err := ChatWorkspaceDir(root, mustChat(t, tc.channel, tc.chatID, tc.thread))
		if err != nil {
			t.Fatalf("%s/%s/%s: %v", tc.channel, tc.chatID, tc.thread, err)
		}
		if got != tc.want {
			t.Errorf("ChatWorkspaceDir(%q, %q, %q) = %q, want %q", tc.channel, tc.chatID, tc.thread, got, tc.want)
		}
		if !IsChatWorkspace(root, got) {
			t.Errorf("%q is not inside %q", got, root)
		}
	}
}

// Every id stays inside the root, and two ids never share a folder — the
// escape is injective, and no id can name the root itself.
func TestChatWorkspaceDirStaysInsideRootAndStaysDistinct(t *testing.T) {
	root := t.TempDir()
	ids := []string{
		"a", "A", "_41", "a_b", "a~b", "a.b", ".", "..", "../..", "../../etc",
		"a/b", `a\b`, "a\x00b", "a b", "%2e", ":", "C:", "ñ", "🙂",
		strings.Repeat("../", 40) + "etc/passwd", "-100123", "-100123~42",
	}
	seen := map[string]string{}
	for _, id := range ids {
		ref, err := NewChatRef("telegram", id, "")
		if err != nil {
			t.Fatalf("NewChatRef(%q): %v", id, err)
		}
		dir, err := ChatWorkspaceDir(root, ref)
		if err != nil {
			t.Fatalf("%q: %v", id, err)
		}
		if !IsChatWorkspace(root, dir) {
			t.Fatalf("%q escaped the root: %q", id, dir)
		}
		rel, err := filepath.Rel(root, dir)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			t.Fatalf("%q is not below the root: %q (%v)", id, rel, err)
		}
		if other, ok := seen[filepath.Clean(dir)]; ok {
			t.Fatalf("%q and %q share a folder: %q", id, other, dir)
		}
		seen[filepath.Clean(dir)] = id
	}
}

func TestChatWorkspaceDirRefusesBadInput(t *testing.T) {
	for _, root := range []string{"", "relative/chats", "~/chats"} {
		if _, err := ChatWorkspaceDir(root, mustChat(t, "telegram", "42", "")); err == nil {
			t.Errorf("root %q accepted", root)
		}
	}
	if _, err := ChatWorkspaceDir(t.TempDir(), ChatRef{}); err == nil {
		t.Error("an empty chat made a folder")
	}
}

func TestIsChatWorkspace(t *testing.T) {
	root := "/srv/chats"
	cases := []struct {
		root, dir string
		want      bool
	}{
		{root, "/srv/chats/telegram/42", true},
		{root, "/srv/chats/telegram/42/", true},
		{"/srv/chats/", "/srv/chats/telegram/42", true},
		// Exactly two levels: the channel folder alone is not a chat's.
		{root, "/srv/chats/telegram", false},
		{root, "/srv/chats/whatsapp", false},
		{root, "/srv/chats/telegram/42/topic", false},
		{root, "/srv/chats", false},
		{"/srv/chats/", "/srv/chats", false},
		{root, "/srv/chatsan", false},
		{root, "/srv", false},
		{root, "/", false},
		{root, "", false},
		{"", "/srv/chats/telegram/42", false},
		{root, "telegram/42", false},
		{root, "/srv/chats/../etc/telegram/42", false},
		{root, "/srv/chats/telegram/../whatsapp/42", true},
	}
	for _, tc := range cases {
		if got := IsChatWorkspace(tc.root, tc.dir); got != tc.want {
			t.Errorf("IsChatWorkspace(%q, %q) = %v, want %v", tc.root, tc.dir, got, tc.want)
		}
	}
}

// ForRoom resolves the @room grant to the room's own folder and drops it
// when there is none; everything else on the rules is untouched.
func TestAccessRulesForRoom(t *testing.T) {
	rules := AccessRules{
		Tools:   []AccessCategory{AccessReadWorkspace},
		Folders: []string{"/work", AccessRoomFolder},
	}
	room := "/srv/chats/telegram/42"
	resolved := rules.ForRoom(room)
	if !slices.Equal(resolved.Folders, []string{"/work", room}) {
		t.Fatalf("folders = %v", resolved.Folders)
	}
	if !resolved.AllowsFolder(room) || resolved.AllowsFolder("/srv/chats/telegram/43") {
		t.Fatal("the resolved folder must admit only the room's own workspace")
	}
	if !resolved.AllowsTool(AccessReadWorkspace) {
		t.Fatal("resolving a folder dropped a tool grant")
	}
	// The receiver is untouched: ForRoom answers a copy.
	if !slices.Equal(rules.Folders, []string{"/work", AccessRoomFolder}) {
		t.Fatalf("ForRoom mutated its receiver: %v", rules.Folders)
	}
	// A room with no chat workspace gets nothing from @room.
	dropped := rules.ForRoom("")
	if !slices.Equal(dropped.Folders, []string{"/work"}) {
		t.Fatalf("folders without a room = %v", dropped.Folders)
	}
	if dropped.AllowsFolder(AccessRoomFolder) {
		t.Fatal("@room stayed a literal folder grant")
	}
	// Rules that never name @room are returned as they are.
	plain := AccessRules{Folders: []string{"*"}}
	if got := plain.ForRoom(room); !slices.Equal(got.Folders, []string{"*"}) {
		t.Fatalf("wildcard folders = %v", got.Folders)
	}
}

func TestAccessRulesAllowsRoomRoot(t *testing.T) {
	room := "/srv/chats/telegram/42"
	// The room's own workspace needs no grant at all.
	if !(AccessRules{}).AllowsRoomRoot(room, room) {
		t.Fatal("a room's own chat workspace needed a folder grant")
	}
	// Any other root is a folder question, answered as before.
	if (AccessRules{}).AllowsRoomRoot("/work", room) {
		t.Fatal("an ungranted workspace admitted the turn")
	}
	granted := AccessRules{Folders: []string{"/work"}}
	if !granted.AllowsRoomRoot("/work", room) {
		t.Fatal("a granted folder was refused")
	}
	if !granted.AllowsRoomRoot(room, room) {
		t.Fatal("the room's own workspace must be admitted even when another folder is granted")
	}
	if (AccessRules{}).AllowsRoomRoot("", room) {
		t.Fatal("an empty root admitted the turn")
	}
}

// Validate accepts @room beside the wildcard, and still refuses anything
// that is neither a wildcard, @room, nor a clean absolute path.
func TestAccessRulesValidateAcceptsRoomFolder(t *testing.T) {
	rules := AccessRules{Folders: []string{AccessRoomFolder, "*", "/work"}}
	if err := rules.Validate(ContactPolicyTrusted); err != nil {
		t.Fatalf("@room refused: %v", err)
	}
	for _, folder := range []string{"@Room", "@room/x", "room", " /work", "/work/"} {
		err := (AccessRules{Folders: []string{folder}}).Validate(ContactPolicyTrusted)
		if err == nil {
			t.Errorf("folder %q accepted", folder)
			continue
		}
		if !strings.Contains(err.Error(), `must be "*", "@room", or a clean absolute path`) {
			t.Errorf("folder %q: error %q does not name the allowed forms", folder, err)
		}
	}
}

// @room intersects like any other named folder: it survives only when both
// sides name it, and a ceiling keeps it through its own wildcard.
func TestAccessRulesRoomFolderIntersect(t *testing.T) {
	room := AccessRules{Folders: []string{AccessRoomFolder}}
	if got := (AccessRules{Folders: []string{AccessRoomFolder}}).Intersect(room); !slices.Equal(got.Folders, []string{AccessRoomFolder}) {
		t.Fatalf("@room ∩ @room = %v", got.Folders)
	}
	if got := (AccessRules{Folders: []string{"*"}}).Intersect(room); !slices.Equal(got.Folders, []string{AccessRoomFolder}) {
		t.Fatalf("* ∩ @room = %v", got.Folders)
	}
	if got := (AccessRules{Folders: []string{"/work"}}).Intersect(room); len(got.Folders) != 0 {
		t.Fatalf("/work ∩ @room = %v", got.Folders)
	}
	// A group ceiling without @room drops it, as any other grant is dropped.
	if got := room.Intersect(AccessRules{Folders: []string{"/work"}}); len(got.Folders) != 0 {
		t.Fatalf("@room ∩ /work = %v", got.Folders)
	}
}
