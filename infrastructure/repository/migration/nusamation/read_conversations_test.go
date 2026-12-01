package nusamation

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	domain "github.com/jahrulnr/nusashell/infrastructure/domain/migration"
	"github.com/jahrulnr/nusashell/infrastructure/repository/migration/nusamation/nusamationtest"
)

func conversationFixture(t *testing.T) (string, *sql.DB) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "source")
	if err := nusamationtest.Write(root, nil); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(root, "nusamation.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return root, db
}

func TestConversationsReaderPortableFieldsAndIssues(t *testing.T) {
	ctx := context.Background()
	root, db := conversationFixture(t)
	if _, err := db.Exec(`INSERT INTO conversations(id,title,agent_id,cwd,model,pinned,label,project_id,created_at,updated_at,last_message_at)
		VALUES('cv1','Room','ag1','/tmp','model-x',1,'fox','prj1',100,200,300)`); err != nil {
		t.Fatal(err)
	}
	records, issues, err := (Reader{}).Conversations(ctx, root)
	if err != nil {
		t.Fatalf("Conversations: %v", err)
	}
	if len(records) != 1 {
		t.Fatalf("records = %d", len(records))
	}
	rec := records[0]
	if rec.Title != "Room" || rec.Label != "fox" || rec.Project != "prj1" || !rec.Pinned || rec.CreatedAtMs != 100 {
		t.Fatalf("record = %+v", rec)
	}
	if len(issues) != 1 || issues[0].Code != "FIELD_NOT_PORTABLE" {
		t.Fatalf("issues = %+v", issues)
	}
}

func TestMessagesReaderOrderAndUnknownRole(t *testing.T) {
	ctx := context.Background()
	root, db := conversationFixture(t)
	if _, err := db.Exec(`INSERT INTO conversations(id,agent_id) VALUES('cv1','ag1')`); err != nil {
		t.Fatal(err)
	}
	insert := func(id string, seq int, role, kind, text string) {
		t.Helper()
		if _, err := db.Exec(`INSERT INTO messages(id,conversation_id,seq,role,kind,text,created_at,updated_at) VALUES(?,?,?,?,?,?,1,2)`, id, "cv1", seq, role, kind, text); err != nil {
			t.Fatal(err)
		}
	}
	insert("mm2", 2, "assistant", "text", "second")
	insert("mm1", 1, "user", "text", "first")
	insert("mm3", 3, "tool-result", "text", "bad role")
	conv := domain.SourceRef{Kind: "conversation", IDParts: []string{"cv1"}}
	records, issues, err := (Reader{}).ConversationMessages(ctx, root, conv)
	if err != nil {
		t.Fatalf("Messages: %v", err)
	}
	if len(records) != 2 || records[0].Seq != 1 || records[1].Seq != 2 {
		t.Fatalf("records order = %+v", records)
	}
	if len(issues) != 1 || issues[0].Field != "role" {
		t.Fatalf("issues = %+v", issues)
	}
}

func TestUploadsReaderMissingFileIsIssue(t *testing.T) {
	ctx := context.Background()
	root, db := conversationFixture(t)
	// One present file, one missing.
	if err := os.MkdirAll(filepath.Join(root, "files"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "files", "present.bin"), []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	insert := func(id, path string, size int) {
		t.Helper()
		if _, err := db.Exec(`INSERT INTO uploads(id,conversation_id,message_id,name,mime,size,path,created_at) VALUES(?,?,?,?,?,?,?,1)`,
			id, "cv1", "mm1", id+".bin", "application/octet-stream", size, path); err != nil {
			t.Fatal(err)
		}
	}
	insert("up1", "files/present.bin", 4)
	insert("up2", "files/missing.bin", 4)
	records, issues, err := (Reader{}).Uploads(ctx, root)
	if err != nil {
		t.Fatalf("Uploads: %v", err)
	}
	if len(records) != 1 || records[0].SHA256 == "" {
		t.Fatalf("records = %+v", records)
	}
	if len(issues) != 1 || issues[0].Code != "SOURCE_FILE_MISSING" {
		t.Fatalf("issues = %+v", issues)
	}
}

func TestWorkspaceReaderHashesAndExcludes(t *testing.T) {
	ctx := context.Background()
	root, _ := conversationFixture(t)
	write := func(rel, content string) {
		t.Helper()
		path := filepath.Join(root, "workspace", rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("notes.txt", "notes")
	write("node_modules/dep/index.js", "excluded")
	records, issues, err := (Reader{}).WorkspaceFiles(ctx, root)
	if err != nil {
		t.Fatalf("WorkspaceFiles: %v", err)
	}
	if len(records) != 1 || records[0].RelativePath != "notes.txt" || len(records[0].SHA256) != 64 {
		t.Fatalf("records = %+v", records)
	}
	if len(issues) != 0 {
		t.Fatalf("issues = %+v", issues)
	}
}
