package appbrowser

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
)

// docFilesLive gives docFiles a real confined anchor — the workspace
// session the listener's writes and HTML assets ride.
type docFilesLive struct {
	*docFiles
	ws drepo.Workspace
}

func (f *docFilesLive) Anchor(ctx context.Context, _, abs string) (drepo.WorkspaceSession, string, error) {
	return f.ws.OpenAnchor(ctx, abs)
}

// docFileFixture wires an App whose document files anchor through the
// real local workspace — confinement included.
func docFileFixture(t *testing.T) (*App, string) {
	t.Helper()
	dir := t.TempDir()
	b := &docBrowser{}
	files := &docFilesLive{docFiles: &docFiles{dir: dir}, ws: repoworkspace.NewLocal()}
	app := New(b, nil, nil, nil)
	app.UseDocuments(files, &docStore{}, 8399)
	return app, dir
}

// openDocFile opens path and resolves its listener handle.
func openDocFile(t *testing.T, app *App, path string) (string, DocumentOps) {
	t.Helper()
	res, err := app.OpenDocument(context.Background(), "c1", path)
	if err != nil {
		t.Fatal(err)
	}
	label := docLabelOf(t, res.Page.URL)
	f, err := app.DocumentFile(context.Background(), label)
	if err != nil {
		t.Fatal(err)
	}
	return label, f
}

func requireCode(t *testing.T, err error, status int, code string) {
	t.Helper()
	ae := apperror.As(err)
	if ae == nil || ae.StatusCode() != status || ae.Code() != code {
		t.Fatalf("err = %v, want %d %s", err, status, code)
	}
}

func TestDocumentFileReadWrite(t *testing.T) {
	app, dir := docFileFixture(t)
	abs := docWrite(t, dir, "a.txt", "hello")
	_, f := openDocFile(t, app, abs)
	ctx := context.Background()

	if f.Name() != "a.txt" {
		t.Fatalf("Name = %q", f.Name())
	}
	size, _, err := f.Stat(ctx)
	if err != nil || size != 5 {
		t.Fatalf("Stat = %d, %v", size, err)
	}
	txt, err := f.ReadText(ctx)
	if err != nil || txt.Text != "hello" {
		t.Fatalf("ReadText = %q, %v", txt.Text, err)
	}
	if txt.Revision != dservice.Revision([]byte("hello")) {
		t.Fatalf("revision = %q", txt.Revision)
	}

	out, err := f.WriteText(ctx, "world", txt.Revision, false)
	if err != nil {
		t.Fatal(err)
	}
	if out.Revision != dservice.Revision([]byte("world")) || out.Path != "" {
		t.Fatalf("WriteText = %+v", out)
	}
	data, err := os.ReadFile(abs)
	if err != nil || string(data) != "world" {
		t.Fatalf("file = %q, %v", data, err)
	}
}

func TestDocumentFileRevisionConflict(t *testing.T) {
	app, dir := docFileFixture(t)
	abs := docWrite(t, dir, "a.txt", "hello")
	_, f := openDocFile(t, app, abs)
	ctx := context.Background()

	_, err := f.WriteText(ctx, "world", "not-the-revision", false)
	requireCode(t, err, 409, "file_changed")
	if ae := apperror.As(err); ae == nil || !strings.Contains(ae.Error(), "a.txt") {
		t.Fatalf("err = %v, want the file's name in the message", err)
	}
	data, _ := os.ReadFile(abs)
	if string(data) != "hello" {
		t.Fatalf("file changed despite the conflict: %q", data)
	}
}

func TestDocumentFileCopySave(t *testing.T) {
	app, dir := docFileFixture(t)
	abs := docWrite(t, dir, "report.csv", "a,b\n")
	_, f := openDocFile(t, app, abs)
	ctx := context.Background()

	out, err := f.WriteText(ctx, "x,y\n", "", true)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(dir, "report copy.csv")
	if out.Path != want {
		t.Fatalf("copy path = %q, want %q", out.Path, want)
	}
	data, err := os.ReadFile(want)
	if err != nil || string(data) != "x,y\n" {
		t.Fatalf("copy = %q, %v", data, err)
	}
	// The original is untouched.
	data, _ = os.ReadFile(abs)
	if string(data) != "a,b\n" {
		t.Fatalf("original changed: %q", data)
	}

	out, err = f.WriteText(ctx, "p,q\n", "", true)
	if err != nil {
		t.Fatal(err)
	}
	want2 := filepath.Join(dir, "report copy 2.csv")
	if out.Path != want2 {
		t.Fatalf("second copy path = %q, want %q", out.Path, want2)
	}
}

func TestDocumentFileNotEditable(t *testing.T) {
	app, dir := docFileFixture(t)
	abs := docWrite(t, dir, "a.png", "\x89PNG fake")
	_, f := openDocFile(t, app, abs)

	_, err := f.WriteText(context.Background(), "x", "", false)
	requireCode(t, err, 403, "not_editable")
}

// A file that is a link leaving its folder reads fine — OpenFile's
// rules — but the confined session refuses the save.
func TestDocumentFileLinkLeavesFolder(t *testing.T) {
	app, dir := docFileFixture(t)
	outside := docWrite(t, dir, "outside.txt", "outside body")
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(sub, "link.txt")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	_, f := openDocFile(t, app, link)
	ctx := context.Background()

	// The read follows the link.
	txt, err := f.ReadText(ctx)
	if err != nil || txt.Text != "outside body" {
		t.Fatalf("ReadText through the link = %q, %v", txt.Text, err)
	}

	// The write is refused: the link leaves the anchored folder.
	_, err = f.WriteText(ctx, "new body", txt.Revision, false)
	requireCode(t, err, 403, "link_leaves_folder")
	data, _ := os.ReadFile(outside)
	if string(data) != "outside body" {
		t.Fatalf("the link target changed: %q", data)
	}
}

func TestDocumentFileAssets(t *testing.T) {
	app, dir := docFileFixture(t)
	docWrite(t, dir, "site.html", "<html>hi</html>")
	if err := os.MkdirAll(filepath.Join(dir, "css"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "css", "site.css"), []byte("body{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	abs := filepath.Join(dir, "site.html")
	_, f := openDocFile(t, app, abs)
	ctx := context.Background()

	a, err := f.OpenAsset(ctx, "css/site.css")
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(a)
	_ = a.Close()
	if err != nil || string(data) != "body{}" {
		t.Fatalf("asset = %q, %v", data, err)
	}
	if a.Info.Name() != "site.css" || a.Info.Size() != 6 {
		t.Fatalf("asset info = %+v", a.Info)
	}

	// A path climbing out of the folder is refused by the session.
	if _, err := f.OpenAsset(ctx, "../outside.txt"); err == nil {
		t.Fatal("../ asset answered")
	} else if !errors.Is(err, fs.ErrNotExist) && apperror.As(err) == nil {
		t.Fatalf("asset escape err = %v", err)
	}
}
