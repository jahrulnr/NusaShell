// Package codeworkspace owns the .code-workspace storage format: VS Code's
// JSONC document, its folder path and local file: URI spellings, and the
// preservation of unrelated top-level fields when NusaShell replaces only
// folders and nusashell. It performs no file I/O; callers hand it text and
// receive canonical paths or bytes.
package codeworkspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/tailscale/hujson"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// ErrMalformed reports JSONC that is not a workspace object.
var ErrMalformed = errors.New("code workspace is malformed")

type projectWire struct {
	Name                 *string `json:"name,omitempty"`
	Instructions         *string `json:"instructions,omitempty"`
	Pinned               *bool   `json:"pinned,omitempty"`
	MemoryGlobalEnabled  *bool   `json:"memoryGlobalEnabled,omitempty"`
	MemoryProjectEnabled *bool   `json:"memoryProjectEnabled,omitempty"`
	LocalModelsOnly      *bool   `json:"localModelsOnly,omitempty"`
}

func projectFromWire(w projectWire) valueobject.WorkspaceProject {
	return valueobject.WorkspaceProject{
		Name: w.Name, Instructions: w.Instructions, Pinned: w.Pinned,
		MemoryGlobalEnabled: w.MemoryGlobalEnabled, MemoryProjectEnabled: w.MemoryProjectEnabled,
		LocalModelsOnly: w.LocalModelsOnly,
	}
}

func projectToWire(p valueobject.WorkspaceProject) projectWire {
	return projectWire{
		Name: p.Name, Instructions: p.Instructions, Pinned: p.Pinned,
		MemoryGlobalEnabled: p.MemoryGlobalEnabled, MemoryProjectEnabled: p.MemoryProjectEnabled,
		LocalModelsOnly: p.LocalModelsOnly,
	}
}

func standardized(text string) ([]byte, error) {
	std, err := hujson.Standardize([]byte(text))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrMalformed, err)
	}
	return std, nil
}

func object(text string) (map[string]json.RawMessage, error) {
	std, err := standardized(text)
	if err != nil {
		return nil, err
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(std, &top); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrMalformed, err)
	}
	if top == nil {
		return nil, fmt.Errorf("%w: top level must be an object", ErrMalformed)
	}
	return top, nil
}

// Codec adapts the package codec to the application-facing narrow interface.
type Codec struct{}

// Parse implements filemanager.CodeWorkspaceCodec.
func (Codec) Parse(text, workspacePath string) (valueobject.CodeWorkspace, []valueobject.WorkspaceFolder, error) {
	return Parse(text, workspacePath)
}

// Serialize implements filemanager.CodeWorkspaceCodec.
func (Codec) Serialize(existingText *string, targetPath string, folders []string, project valueobject.WorkspaceProject) ([]byte, error) {
	return Serialize(existingText, targetPath, folders, project)
}

// Parse reads text as the workspace file at path. Local usable entries are
// resolved against the file's directory and canonical duplicates collapse.
// The second return is the ordered entry list — a syntactically unusable
// entry has an empty Path — so the caller can report skipped spellings in
// file order while it checks the usable ones.
func Parse(text, path string) (valueobject.CodeWorkspace, []valueobject.WorkspaceFolder, error) {
	top, err := object(text)
	if err != nil {
		return valueobject.CodeWorkspace{}, nil, err
	}
	rawFolders, ok := top["folders"]
	if !ok {
		return valueobject.CodeWorkspace{}, nil, fmt.Errorf("%w: folders is required", ErrMalformed)
	}
	var entries []json.RawMessage
	if err := json.Unmarshal(rawFolders, &entries); err != nil {
		return valueobject.CodeWorkspace{}, nil, fmt.Errorf("%w: folders must be an array", ErrMalformed)
	}
	var project valueobject.WorkspaceProject
	if raw, ok := top["nusashell"]; ok && string(raw) != "null" {
		var wire projectWire
		if err := json.Unmarshal(raw, &wire); err != nil {
			return valueobject.CodeWorkspace{}, nil, fmt.Errorf("%w: nusashell must be an object with scalar project fields", ErrMalformed)
		}
		project = projectFromWire(wire)
	}

	base := filepath.Dir(filepath.Clean(path))
	seen := map[string]bool{}
	out := valueobject.CodeWorkspace{Folders: []valueobject.WorkspaceFolder{}, Project: project}
	ordered := make([]valueobject.WorkspaceFolder, 0, len(entries))
	for _, raw := range entries {
		entry := parseFolderEntry(raw)
		resolved, ok := "", false
		if entry.valid {
			resolved, ok = resolveFolder(entry.spelling, base, entry.uri)
		}
		if !ok {
			ordered = append(ordered, valueobject.WorkspaceFolder{Original: entry.original})
			continue
		}
		if seen[resolved] {
			continue
		}
		seen[resolved] = true
		folder := valueobject.WorkspaceFolder{Original: entry.original, Path: resolved}
		ordered = append(ordered, folder)
		out.Folders = append(out.Folders, folder)
	}
	return out, ordered, nil
}

type folderEntryWire struct {
	Path *string `json:"path"`
	URI  *string `json:"uri"`
}

type folderEntry struct {
	original string
	spelling string
	uri      bool
	valid    bool
}

func parseFolderEntry(raw json.RawMessage) folderEntry {
	trimmed := strings.TrimSpace(string(raw))
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(raw, &keys); err != nil {
		return folderEntry{original: trimmed}
	}
	var wire folderEntryWire
	if err := json.Unmarshal(raw, &wire); err != nil {
		return folderEntry{original: trimmed}
	}
	_, hasPath := keys["path"]
	_, hasURI := keys["uri"]
	if hasPath == hasURI {
		return folderEntry{original: trimmed}
	}
	if hasPath {
		if wire.Path == nil || *wire.Path == "" {
			return folderEntry{original: trimmed}
		}
		return folderEntry{original: *wire.Path, spelling: *wire.Path, valid: true}
	}
	if wire.URI == nil || *wire.URI == "" {
		return folderEntry{original: trimmed}
	}
	return folderEntry{original: *wire.URI, spelling: *wire.URI, uri: true, valid: true}
}

// resolveFolder resolves VS Code's local forms: a path relative to the
// workspace file, an absolute path, and a local file: URI. uri=true is the
// stored {"uri": ...} form, where only a file: URI is meaningful; a path
// entry keeps the older local file: URI spelling as well.
func resolveFolder(spelling, base string, uri bool) (string, bool) {
	if spelling == "" {
		return "", false
	}
	if uri {
		return resolveFileURI(spelling)
	}
	if filepath.IsAbs(spelling) {
		return filepath.Clean(spelling), true
	}
	lower := strings.ToLower(spelling)
	if strings.HasPrefix(lower, "file:") {
		return resolveFileURI(spelling)
	}
	if u, err := url.Parse(spelling); err == nil && u.Scheme != "" {
		return "", false
	}
	return filepath.Clean(filepath.Join(base, filepath.FromSlash(spelling))), true
}

func resolveFileURI(spelling string) (string, bool) {
	u, err := url.Parse(spelling)
	if err != nil || !strings.EqualFold(u.Scheme, "file") || u.RawQuery != "" || u.Fragment != "" {
		return "", false
	}
	if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
		return "", false
	}
	p := u.Path
	if p == "" {
		return "", false
	}
	// A Windows drive URI arrives as /C:/dir. That spelling is native only
	// on Windows; elsewhere it must not become the relative drive path
	// C:/dir against the daemon's working directory.
	if len(p) >= 3 && p[0] == '/' && p[2] == ':' && ((p[1] >= 'A' && p[1] <= 'Z') || (p[1] >= 'a' && p[1] <= 'z')) {
		if runtime.GOOS != "windows" {
			return "", false
		}
		p = strings.ToUpper(p[1:2]) + ":" + p[3:]
	}
	p = filepath.Clean(filepath.FromSlash(p))
	if !filepath.IsAbs(p) {
		return "", false
	}
	return p, true
}

// Serialize replaces only folders and nusashell in existingText, preserving
// every unrelated top-level field. nil existingText is a fresh document; a
// non-nil existing text — even an empty one — must parse as a workspace
// object. folders are written relative to the workspace file's directory
// when filepath.Rel can express them there.
func Serialize(existingText *string, targetPath string, folders []string, project valueobject.WorkspaceProject) ([]byte, error) {
	top := map[string]json.RawMessage{}
	if existingText != nil {
		var err error
		top, err = object(*existingText)
		if err != nil {
			return nil, err
		}
	}
	type folderWire struct {
		Path string `json:"path"`
	}
	dir := filepath.Dir(filepath.Clean(targetPath))
	wireFolders := make([]folderWire, 0, len(folders))
	for _, folder := range folders {
		p := filepath.ToSlash(folder)
		if rel, err := filepath.Rel(dir, folder); err == nil {
			p = filepath.ToSlash(rel)
		}
		wireFolders = append(wireFolders, folderWire{Path: p})
	}
	foldersJSON, err := json.Marshal(wireFolders)
	if err != nil {
		return nil, err
	}
	projectJSON, err := json.Marshal(projectToWire(project))
	if err != nil {
		return nil, err
	}
	top["folders"] = foldersJSON
	top["nusashell"] = projectJSON
	out, err := json.MarshalIndent(top, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}
