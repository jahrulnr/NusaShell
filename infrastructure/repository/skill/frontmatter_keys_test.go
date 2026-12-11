package reposkill

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// foreignKeyFile is a SKILL.md whose frontmatter declares a key this build
// does not read. quick_validate.py refuses it; before the file boundary
// checked keys, ValidateFile dropped foo on parse and admitted the file.
const foreignKeyFile = "---\n" +
	"name: release-notes\n" +
	"description: Use when writing release notes\n" +
	"foo: bar\n" +
	"---\n" +
	"\n" +
	"## Steps\n" +
	"1. read `git log`\n" +
	"2. group by area\n" +
	"\n" +
	"## Verify\n" +
	"`git log --oneline` matches\n"

func TestValidateFileRefusesAForeignFrontmatterKey(t *testing.T) {
	store := NewLocal("", t.TempDir(), "", nil)
	_, _, err := store.ValidateFile(foreignKeyFile)
	if writeStatus(err) != 400 {
		t.Fatalf("ValidateFile with a foreign key = %v, want 400", err)
	}
	msg := err.Error()
	for _, want := range []string{"foo", "name", "metadata"} {
		if !strings.Contains(msg, want) {
			t.Errorf("the refusal %q does not mention %q", msg, want)
		}
	}
}

func TestValidateFileAcceptsTheAllowedFrontmatterKeys(t *testing.T) {
	store := NewLocal("", t.TempDir(), "", nil)
	file := "---\n" +
		"name: release-notes\n" +
		"description: Use when writing release notes\n" +
		"license: MIT\n" +
		"allowed-tools: [Read, Bash]\n" +
		"metadata:\n" +
		"  author: team\n" +
		"---\n" +
		"\n" +
		"## Steps\n" +
		"1. read `git log`\n" +
		"2. group by area\n" +
		"\n" +
		"## Verify\n" +
		"`git log --oneline` matches\n"
	doc, _, err := store.ValidateFile(file)
	if err != nil {
		t.Fatalf("ValidateFile with only allowed keys = %v", err)
	}
	want := "## Steps\n1. read `git log`\n2. group by area\n\n## Verify\n`git log --oneline` matches\n"
	if doc.Body != want {
		t.Errorf("Body = %q, want %q", doc.Body, want)
	}
}

func TestRenderedSkillFileStillValidates(t *testing.T) {
	store := NewLocal("", t.TempDir(), "", nil)
	rendered, _, err := store.Render(writeTestDoc())
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	if _, _, err := store.ValidateFile(rendered); err != nil {
		t.Fatalf("the file Write publishes does not validate: %v", err)
	}
}

func TestWriteFileRefusesAForeignFrontmatterKey(t *testing.T) {
	root := t.TempDir()
	store := NewLocal("", root, "", nil)
	if _, err := store.WriteFile(context.Background(), enum.SkillRootNusashell, foreignKeyFile, ""); writeStatus(err) != 400 {
		t.Fatalf("WriteFile with a foreign key = %v, want 400", err)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("a refused write left %d entries in the root: %v", len(entries), entries)
	}
}
