package toolfile

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/service"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
	"github.com/jahrulnr/nusashell/infrastructure/service/wire"
)

// Inside a conversation both readers attach the conversation's copy, so what
// a request already sent stays the same after the original is overwritten and
// deleted. Replaying the original turned it into a placeholder and broke the
// prompt cache from that message on.
func TestReadersAttachTheConversationsCopy(t *testing.T) {
	image, err := os.ReadFile("../../../../test/media/image.png")
	if err != nil {
		t.Fatal(err)
	}
	store, root := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(store, "c1"), 0o755); err != nil {
		t.Fatal(err)
	}
	outputs, err := repoconversation.NewToolOutputRepository(store)
	if err != nil {
		t.Fatal(err)
	}
	deps := MediaDeps{Outputs: outputs}
	media, err := NewReadMediaTool(repoworkspace.NewLocal(), root, deps)
	if err != nil {
		t.Fatal(err)
	}
	file, err := NewFileReadTool(repoworkspace.NewLocal(), root, deps)
	if err != nil {
		t.Fatal(err)
	}
	ctx := service.WithConversationID(t.Context(), "c1")
	outside := filepath.Join(t.TempDir(), "shot.png")
	for _, tc := range []struct {
		tool       service.Tool
		name, path string
		original   string
	}{
		{media, "read_media", outside, outside},
		{media, "read_media", "shot.png", filepath.Join(root, "shot.png")},
		{file, "read_file", "page.png", filepath.Join(root, "page.png")},
	} {
		if err := os.WriteFile(tc.original, image, 0o600); err != nil {
			t.Fatal(err)
		}
		call, err := entity.NewToolCall("call_1", tc.name, `{"path":"`+filepath.ToSlash(tc.path)+`"}`, enum.TooltypeOrigin)
		if err != nil {
			t.Fatal(err)
		}
		res, err := tc.tool.Execute(ctx, call, nil)
		if err != nil {
			t.Fatalf("%s %s: %v", tc.name, tc.path, err)
		}
		if len(res.Attachments) != 1 {
			t.Fatalf("%s: attachments = %d", tc.name, len(res.Attachments))
		}
		att := res.Attachments[0]
		if !strings.HasPrefix(att.URI(), "file://"+filepath.Join(store, "c1")) || att.Name() != filepath.Base(tc.original) {
			t.Fatalf("%s attached %q as %q, want the conversation's copy", tc.name, att.URI(), att.Name())
		}
		where := wire.MediaRoot{Dir: root, Store: repoworkspace.NewLocal()}
		_, before, err := wire.ResolveBase64(att, where)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(tc.original, []byte("something else"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(tc.original); err != nil {
			t.Fatal(err)
		}
		if _, after, err := wire.ResolveBase64(att, where); err != nil || after != before {
			t.Fatalf("%s: the sent image changed with its original: %v", tc.name, err)
		}
	}
}
