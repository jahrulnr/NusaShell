package toolfile

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// confinedCtx binds the access rules a restricted contact's turn carries:
// read-only inside the one granted folder.
func confinedCtx(t *testing.T, root string) context.Context {
	t.Helper()
	rules := valueobject.AccessRules{
		Tools:   []valueobject.AccessCategory{valueobject.AccessReadWorkspace},
		Folders: []string{root},
	}
	ctx := service.WithContactAccess(context.Background(), rules)
	return service.WithWorkspaceDir(ctx, root)
}

func runReadCtx(t *testing.T, ctx context.Context, tool service.Tool, input string) (string, error) {
	t.Helper()
	tc, err := entity.NewToolCall("call_1", tool.Schema().Name(), input, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	res, err := tool.Execute(ctx, tc, nil)
	return res.Text, err
}

// A confined contact reads inside its granted folder — relative and
// absolute spellings alike — and nothing outside it: an absolute path
// beyond the roots, a `..` climb, and a symlink planted inside the root
// that points out all fail. The configured fallback root is never
// consulted for a confined call.
func TestConfinedReadStaysInsideGrantedRoot(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("inside"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(root, "link.txt")); err != nil {
		t.Fatal(err)
	}
	tool := mustReadTool(t, root)
	ctx := confinedCtx(t, root)

	for name, input := range map[string]string{
		"relative":        `{"path":"a.txt"}`,
		"absolute inside": `{"path":"` + filepath.Join(root, "a.txt") + `"}`,
	} {
		if got, err := runReadCtx(t, ctx, tool, input); err != nil || got != "inside" {
			t.Fatalf("%s: read = %q, %v", name, got, err)
		}
	}
	for name, input := range map[string]string{
		"absolute outside": `{"path":"` + filepath.Join(outside, "secret.txt") + `"}`,
		"dotdot":           `{"path":"../secret.txt"}`,
		"symlink escape":   `{"path":"link.txt"}`,
	} {
		got, err := runReadCtx(t, ctx, tool, input)
		if err == nil {
			t.Fatalf("%s: confined read returned %q", name, got)
		}
		if strings.Contains(got, "secret") {
			t.Fatalf("%s: confined read leaked %q", name, got)
		}
	}
}

// The same absolute path outside every folder stays reachable for an
// unscoped turn — confinement is the contact's grant, not a new rule for
// the owner's own tools.
func TestUnscopedReadStillReachesOutside(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "note.txt"), []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	tool := mustReadTool(t, root)
	got, err := runRead(t, tool, `{"path":"`+filepath.Join(outside, "note.txt")+`"}`)
	if err != nil || got != "outside" {
		t.Fatalf("unscoped read = %q, %v", got, err)
	}
}
