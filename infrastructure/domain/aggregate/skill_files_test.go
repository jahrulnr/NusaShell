package aggregate

import (
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func evidenceRules(files []valueobject.SkillFile, previous map[string]string) map[SkillRule]bool {
	got := map[SkillRule]bool{}
	for _, v := range CheckSkillFileEvidence(files, previous) {
		got[v.Rule] = true
	}
	return got
}

func fileRules(files []valueobject.SkillFile) map[SkillRule]bool {
	got := map[SkillRule]bool{}
	for _, v := range CheckSkillFiles(files) {
		got[v.Rule] = true
	}
	return got
}

func TestSkillFilesThatFollowEveryRuleAreAdmitted(t *testing.T) {
	files := []valueobject.SkillFile{
		{Path: "references/api.md", Content: "# API\nGET /v1"},
		{Path: "templates/report.txt", Content: "weekly report"},
		{Path: "assets/style.css", Content: "body { margin: 0 }"},
		{Path: "scripts/run.sh", Content: "#!/bin/sh\necho hi\n"},
		{Path: "scripts/deep/nested/tool.py", Content: "print(1)"},
	}
	if vs := CheckSkillFiles(files); len(vs) != 0 {
		t.Fatalf("a valid manifest was refused: %+v", vs)
	}
	if vs := CheckSkillFiles(nil); len(vs) != 0 {
		t.Fatalf("no supporting files is not a violation: %+v", vs)
	}
}

func TestSkillRuleFilePathConfinesToTheManifestClasses(t *testing.T) {
	for _, c := range []struct {
		path string
		ok   bool
	}{
		{"references/note.md", true},
		{"templates/t", true},
		{"assets/style.css", true},
		{"assets/deep/logo.png", true},
		{"scripts/run.sh", true},
		{"references/deep/nested/file.txt", true},
		{"", false},
		{"references", false},
		{"assets", false},
		{"references/", false},
		{"/references/note.md", false},
		{"../escape", false},
		{"references/../SKILL.md", false},
		{"references/./note.md", false},
		{"references//note.md", false},
		{"assetsx/a.txt", false},
		{"notes.txt", false},
		{"SKILL.md", false},
		{".hidden/note", false},
		{"references/.env", false},
		{"references/note/.hidden", false},
		{"references/note\x00.md", false},
	} {
		got := !fileRules([]valueobject.SkillFile{{Path: c.path, Content: "x"}})[SkillRuleFilePath]
		if got != c.ok {
			t.Errorf("file-path(%q) passes = %v, want %v", c.path, got, c.ok)
		}
	}
}

func TestSkillRuleFilePathRefusesDuplicatePaths(t *testing.T) {
	files := []valueobject.SkillFile{
		{Path: "references/a.md", Content: "one"},
		{Path: "references/a.md", Content: "two"},
	}
	if !fileRules(files)[SkillRuleFilePath] {
		t.Fatal("two files claiming one path must break file-path")
	}
}

func TestSkillRuleFileSizeCapsPerFileAndInTotal(t *testing.T) {
	big := strings.Repeat("a", SkillFileMaxBytes+1)
	if !fileRules([]valueobject.SkillFile{{Path: "references/big.txt", Content: big}})[SkillRuleFileSize] {
		t.Fatal("a file over 128 KiB must break file-size")
	}
	atCap := strings.Repeat("a", SkillFileMaxBytes)
	if vs := CheckSkillFiles([]valueobject.SkillFile{{Path: "references/at.txt", Content: atCap}}); len(vs) != 0 {
		t.Fatalf("a file at exactly 128 KiB must pass: %+v", vs)
	}
	// Files each under the per-file cap can still break the total: three at
	// a third over still fit one file but not the manifest.
	part := strings.Repeat("a", SkillFilesMaxBytes/3+1)
	files := []valueobject.SkillFile{
		{Path: "references/one.txt", Content: part},
		{Path: "templates/two.txt", Content: part},
		{Path: "assets/three.txt", Content: part},
	}
	for _, f := range files {
		if len(f.Content) > SkillFileMaxBytes {
			t.Fatalf("%s is over the per-file cap; the total case must isolate file-size's sum", f.Path)
		}
	}
	if !fileRules(files)[SkillRuleFileSize] {
		t.Fatal("supporting files over 256 KiB in total must break file-size")
	}
	// And the boundary itself: files totalling exactly the cap pass — two at
	// the per-file cap is the only way to reach it without breaking one.
	if vs := CheckSkillFiles([]valueobject.SkillFile{
		{Path: "references/all.txt", Content: atCap},
		{Path: "assets/all.css", Content: atCap},
	}); len(vs) != 0 {
		t.Fatalf("files totalling exactly 256 KiB must pass: %+v", vs)
	}
}

func TestSkillRuleFileTextRequiresUTF8WithoutNUL(t *testing.T) {
	for _, c := range []struct {
		name    string
		content string
		ok      bool
	}{
		{"plain", "hello world", true},
		{"utf8", "héllo — ", true},
		{"invalid utf8", "bad \xff\xfe bytes", false},
		{"nul", "has\x00nul", false},
	} {
		got := !fileRules([]valueobject.SkillFile{{Path: "references/note.txt", Content: c.content}})[SkillRuleFileText]
		if got != c.ok {
			t.Errorf("file-text(%s) passes = %v, want %v", c.name, got, c.ok)
		}
	}
}

func TestSkillRuleFileCountCapsTheManifest(t *testing.T) {
	files := make([]valueobject.SkillFile, 0, SkillFilesMaxCount+1)
	for i := 0; i <= SkillFilesMaxCount; i++ {
		files = append(files, valueobject.SkillFile{Path: "scripts/f" + string(rune('a'+i%26)) + string(rune('a'+i/26)) + ".sh", Content: "x"})
	}
	if !fileRules(files)[SkillRuleFileCount] {
		t.Fatal("more than 64 supporting files must break file-count")
	}
	exact := files[:SkillFilesMaxCount]
	if vs := CheckSkillFiles(exact); fileRules(exact)[SkillRuleFileCount] {
		t.Fatalf("exactly 64 files must not break file-count: %+v", vs)
	}
}

// A file a change introduces or rewrites must carry a citation, and the
// citation's kind must fit its class: scripts/ rests on the call that ran
// it, references/, templates/, and assets/ on the owner's words or a cited
// source.
func TestSkillRuleFileEvidenceRequiresACitationOfTheRightKind(t *testing.T) {
	quote := &valueobject.SkillFileEvidence{Kind: "quote", Quote: "write it like the last one"}
	call := &valueobject.SkillFileEvidence{Kind: "call", Call: "call_1", Tool: "run_command"}
	for _, c := range []struct {
		name     string
		path     string
		evidence *valueobject.SkillFileEvidence
		ok       bool
	}{
		{"a reference citing the owner's words", "references/api.md", quote, true},
		{"a template citing the owner's words", "templates/report.txt", quote, true},
		{"an asset citing the owner's words", "assets/style.css", quote, true},
		{"a script citing the executed call", "scripts/run.sh", call, true},
		{"a reference with no citation", "references/api.md", nil, false},
		{"a script with no citation", "scripts/run.sh", nil, false},
		{"a script citing words, not a call", "scripts/run.sh", quote, false},
		{"a reference citing a call", "references/api.md", call, false},
		{"a template citing a call", "templates/report.txt", call, false},
		{"an asset citing a call", "assets/a.css", call, false},
		{"an unknown evidence kind", "references/api.md", &valueobject.SkillFileEvidence{Kind: "vibes"}, false},
	} {
		files := []valueobject.SkillFile{{Path: c.path, Content: "x", Evidence: c.evidence}}
		if got := !evidenceRules(files, nil)[SkillRuleFileEvidence]; got != c.ok {
			t.Errorf("%s passes = %v, want %v", c.name, got, c.ok)
		}
	}
}

// A patch carries forward the files it does not touch: only files the
// change introduces or rewrites answer to the evidence rule, so an
// unchanged file keeps the citation its own change recorded.
func TestSkillRuleFileEvidenceSpansOnlyWhatTheChangeWrites(t *testing.T) {
	quote := &valueobject.SkillFileEvidence{Kind: "quote", Quote: "write it like the last one"}
	previous := map[string]string{"references/api.md": "api v1", "scripts/run.sh": "echo hi"}
	files := []valueobject.SkillFile{
		{Path: "references/api.md", Content: "api v1"},                 // unchanged: exempt
		{Path: "references/new.md", Content: "added", Evidence: quote}, // introduced: cited
		{Path: "scripts/run.sh", Content: "echo bye"},                  // rewritten: needs call evidence
		{Path: "templates/t.txt", Content: "t"},                        // introduced: needs citation
	}
	rules := evidenceRules(files, previous)
	if !rules[SkillRuleFileEvidence] {
		t.Fatal("the rewritten script and uncited template must break file-evidence")
	}
	// The unchanged file is the one that must not be reported.
	for _, v := range CheckSkillFileEvidence(files, previous) {
		if strings.Contains(v.Message, "references/api.md carries no evidence") {
			t.Errorf("an unchanged file was asked for evidence it already recorded: %s", v.Message)
		}
	}
	// Give the two new files their citations and the patch is clean.
	files[2].Evidence = &valueobject.SkillFileEvidence{Kind: "call", Call: "call_9", Tool: "run_command"}
	files[3].Evidence = quote
	if vs := CheckSkillFileEvidence(files, previous); len(vs) != 0 {
		t.Fatalf("a fully cited patch was refused: %+v", vs)
	}
}

// A non-script file may cite a call only when the call read a source:
// web_fetch, web_search, or read_file. Any other tool's call is raw tool
// output and cannot carry a reference, template, or asset.
func TestSkillRuleFileEvidenceCallMustNameASourceTool(t *testing.T) {
	call := func(tool string) *valueobject.SkillFileEvidence {
		return &valueobject.SkillFileEvidence{Kind: "call", Call: "call_1", Tool: tool}
	}
	for _, c := range []struct {
		name     string
		path     string
		tool     string
		ok       bool
		message  string
	}{
		{"a reference citing web_fetch", "references/a.md", "web_fetch", true, ""},
		{"a reference citing web_search", "references/a.md", "web_search", true, ""},
		{"an asset citing read_file", "assets/x.css", "read_file", true, ""},
		{"a reference citing exec", "references/a.md", "exec", false, `cites a "exec" call`},
		{"a template citing write_file", "templates/t.txt", "write_file", false, `cites a "write_file" call`},
		{"a reference citing a call with no tool", "references/a.md", "", false, `cites a "" call`},
	} {
		files := []valueobject.SkillFile{{Path: c.path, Content: "x", Evidence: call(c.tool)}}
		vs := CheckSkillFileEvidence(files, nil)
		broken := len(vs) != 0
		if broken != !c.ok {
			t.Errorf("%s: violations = %+v, want ok=%v", c.name, vs, c.ok)
			continue
		}
		if c.message != "" && !strings.Contains(vs[0].Message, c.message) {
			t.Errorf("%s: message = %q, want it to contain %q", c.name, vs[0].Message, c.message)
		}
	}
	// A script still rests on any executed call, source tool or not.
	files := []valueobject.SkillFile{{Path: "scripts/run.sh", Content: "x", Evidence: call("exec")}}
	if vs := CheckSkillFileEvidence(files, nil); len(vs) != 0 {
		t.Fatalf("a script citing exec was refused: %+v", vs)
	}
	// And a script citing words still gets the script message.
	files[0].Evidence = &valueobject.SkillFileEvidence{Kind: "quote", Quote: "write it like the last one"}
	vs := CheckSkillFileEvidence(files, nil)
	if len(vs) != 1 || !strings.Contains(vs[0].Message, "is a script and cites quote evidence") {
		t.Fatalf("a script citing quote = %+v, want the script evidence message", vs)
	}
}

func TestSkillFilesRequiringEvidenceListsIntroducedAndRewritten(t *testing.T) {
	previous := map[string]string{"references/same.md": "v1", "references/old.md": "gone"}
	files := []valueobject.SkillFile{
		{Path: "references/same.md", Content: "v1"},
		{Path: "references/same.md", Content: "v2"},
		{Path: "references/new.md", Content: "new"},
	}
	var got []valueobject.SkillFile
	for _, f := range SkillFilesRequiringEvidence(files, previous) {
		got = append(got, f)
	}
	// The unchanged same.md entry is exempt; the rewritten one and the new
	// file each ask for a citation.
	if len(got) != 2 || got[0].Content != "v2" || got[1].Path != "references/new.md" {
		t.Fatalf("requiring evidence = %+v, want the rewritten same.md and new.md", got)
	}
}
