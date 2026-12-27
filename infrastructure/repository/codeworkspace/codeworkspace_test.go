package codeworkspace

import (
	"encoding/json"
	"errors"
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func localFileURI(path string) string {
	p := filepath.ToSlash(path)
	if runtime.GOOS == "windows" && len(p) >= 2 && p[1] == ':' {
		p = "/" + p
	}
	return (&url.URL{Scheme: "file", Path: p}).String()
}

func TestParseJSONCAndLocalFileURI(t *testing.T) {
	root := t.TempDir()
	one := filepath.Join(root, "one")
	two := filepath.Join(root, "two")
	ws := filepath.Join(root, "team.code-workspace")
	text := `{
  // VS Code accepts comments here.
  "folders": [
    {"path": "one"},
    {"path": "` + filepath.ToSlash(two) + `"},
    {"path": "file://localhost` + filepath.ToSlash(one) + `"},
    {"path": "https://example.test/remote"},
    {"path": "one"},
  ],
  "nusashell": {
    "name": "",
    "instructions": "",
    "pinned": false,
    "memoryGlobalEnabled": false,
    "memoryProjectEnabled": true,
    "localModelsOnly": false
  }
}`
	parsed, entries, err := Parse(text, ws)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{one, two, one}
	if len(parsed.Folders) != 2 {
		t.Fatalf("folders = %+v, want canonical duplicates collapsed", parsed.Folders)
	}
	if parsed.Folders[0].Path != one || parsed.Folders[1].Path != two {
		t.Fatalf("folders = %+v, want %v", parsed.Folders, want[:2])
	}
	if len(entries) != 3 || entries[2].Path != "" || entries[2].Original != "https://example.test/remote" {
		t.Fatalf("ordered entries = %+v, want remote skipped in file order", entries)
	}
	p := parsed.Project
	if p.Name == nil || *p.Name != "" || p.Pinned == nil || *p.Pinned != false || p.MemoryGlobalEnabled == nil || *p.MemoryGlobalEnabled != false || p.LocalModelsOnly == nil || *p.LocalModelsOnly != false {
		t.Fatalf("scalar absence/false/empty not preserved: %+v", p)
	}
}

func TestParseURIForm(t *testing.T) {
	root := t.TempDir()
	space := filepath.Join(root, "space dir")
	ws := filepath.Join(root, "team.code-workspace")
	uri := localFileURI(space)
	if !strings.Contains(uri, "%20") {
		t.Fatalf("test URI %q does not exercise percent encoding", uri)
	}
	remote := "https://example.test/remote"
	both := `{"path":"space dir","uri":"` + uri + `"}`
	neither := `{"name":"space dir"}`
	wrongType := `{"path":3}`
	text := `{"folders":[
  {"uri":"` + uri + `"},
  {"uri":"` + remote + `"},
  {"uri":"relative/path"},
  ` + both + `,
  ` + neither + `,
  ` + wrongType + `
]}`
	parsed, entries, err := Parse(text, ws)
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.Folders) != 1 || parsed.Folders[0].Path != filepath.Clean(space) || parsed.Folders[0].Original != uri {
		t.Fatalf("uri folders = %+v, want %q", parsed.Folders, space)
	}
	if len(entries) != 6 {
		t.Fatalf("entries = %+v", entries)
	}
	wantSkipped := []string{remote, "relative/path", both, neither, wrongType}
	gotSkipped := []string{entries[1].Original, entries[2].Original, entries[3].Original, entries[4].Original, entries[5].Original}
	if strings.Join(gotSkipped, "\x00") != strings.Join(wantSkipped, "\x00") {
		t.Fatalf("skipped originals = %#v, want %#v", gotSkipped, wantSkipped)
	}
	for _, entry := range entries[1:] {
		if entry.Path != "" {
			t.Fatalf("unusable entry resolved as a filesystem path: %+v", entry)
		}
	}
}

func TestParseWindowsDriveFileURIOnlyNative(t *testing.T) {
	const spelling = "file:///C:/work/site"
	parsed, entries, err := Parse(`{"folders":[{"uri":"`+spelling+`"}]}`, `/tmp/ws.code-workspace`)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		if len(entries) != 1 || entries[0].Path == "" || len(parsed.Folders) != 1 || !filepath.IsAbs(parsed.Folders[0].Path) {
			t.Fatalf("native windows drive URI not resolved: entries=%+v parsed=%+v", entries, parsed.Folders)
		}
		return
	}
	if len(entries) != 1 || entries[0].Path != "" || entries[0].Original != spelling || len(parsed.Folders) != 0 {
		t.Fatalf("non-native windows drive URI was not skipped: entries=%+v parsed=%+v", entries, parsed.Folders)
	}
}

func TestParseMalformedAndMissingFolders(t *testing.T) {
	for _, text := range []string{`{`, `[]`, `{"folders":{}}`, `{"folders":[],"nusashell":{"pinned":"no"}}`} {
		if _, _, err := Parse(text, "/tmp/w.code-workspace"); !errors.Is(err, ErrMalformed) {
			t.Fatalf("Parse(%q) err = %v, want ErrMalformed", text, err)
		}
	}
}

func TestSerializePreservesSettingsAndRoundTripsScalars(t *testing.T) {
	dir := t.TempDir()
	one := filepath.Join(dir, "one")
	two := filepath.Join(dir, "two")
	target := filepath.Join(dir, "team.code-workspace")
	existing := `{
  "folders": [{"path":"old"}],
  "settings": {"editor.tabSize": 2, "files.exclude": {"**/.git": true}},
  "extensions": {"recommendations": ["golang.go"]},
  "nusashell": {"name":"old"}
}`
	name := "Team"
	instructions := ""
	pinned := false
	global := false
	vo := projectFromWire(projectWire{Name: &name, Instructions: &instructions, Pinned: &pinned, MemoryGlobalEnabled: &global})
	data, err := Serialize(&existing, target, []string{one, two}, vo)
	if err != nil {
		t.Fatal(err)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil {
		t.Fatal(err)
	}
	var settings map[string]any
	if err := json.Unmarshal(top["settings"], &settings); err != nil {
		t.Fatalf("settings did not survive: %v", err)
	}
	if settings["editor.tabSize"] != float64(2) {
		t.Fatalf("settings = %+v", settings)
	}
	if _, ok := top["extensions"]; !ok {
		t.Fatal("unrelated extensions field was dropped")
	}
	var folders []struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(top["folders"], &folders); err != nil {
		t.Fatal(err)
	}
	if len(folders) != 2 || folders[0].Path != "one" || folders[1].Path != "two" {
		t.Fatalf("folders = %+v, want relative one/two", folders)
	}
	parsed, _, err := Parse(string(data), target)
	if err != nil {
		t.Fatal(err)
	}
	p := parsed.Project
	if p.Name == nil || *p.Name != "Team" || p.Instructions == nil || *p.Instructions != "" || p.Pinned == nil || *p.Pinned != false || p.MemoryGlobalEnabled == nil || *p.MemoryGlobalEnabled != false {
		t.Fatalf("round trip project = %+v", p)
	}
	if strings.Contains(string(data), `"memoryProjectEnabled"`) {
		t.Fatal("absent optional scalar was invented")
	}
}

func TestSerializeRefusesMalformedExisting(t *testing.T) {
	malformed := `{"settings":`
	if _, err := Serialize(&malformed, "/tmp/w.code-workspace", []string{"/tmp"}, projectFromWire(projectWire{})); !errors.Is(err, ErrMalformed) {
		t.Fatalf("err = %v, want ErrMalformed", err)
	}
	empty := ""
	if _, err := Serialize(&empty, "/tmp/w.code-workspace", []string{"/tmp"}, projectFromWire(projectWire{})); !errors.Is(err, ErrMalformed) {
		t.Fatalf("empty existing err = %v, want ErrMalformed", err)
	}
	if _, err := Serialize(nil, "/tmp/w.code-workspace", []string{"/tmp"}, projectFromWire(projectWire{})); err != nil {
		t.Fatalf("nil fresh document err = %v", err)
	}
}
