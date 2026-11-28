package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// Report is one pass over a store copy. Counts are rows, except the
// agentOptions counts, which are conversation meta files.
type Report struct {
	Store                  string `json:"store"`
	Mode                   string `json:"mode"`
	RelayWithoutUserType   int    `json:"relayWithoutUserType"`
	ParseableHead          int    `json:"parseableHead"`
	UnparsedHead           int    `json:"unparsedHead"`
	AgentOptionsLegacy     int    `json:"agentOptionsLegacy"`
	AgentOptionsUnreadable int    `json:"agentOptionsUnreadable"`
	FilesSelected          int    `json:"filesSelected"`
	FilesRewritten         int    `json:"filesRewritten"`
	Backup                 string `json:"backup,omitempty"`
}

func (r Report) String() string {
	backup := r.Backup
	if backup == "" {
		backup = "(none)"
	}
	return fmt.Sprintf(`mode: %s
store: %s
relayWithoutUserType: %d
parseableHead: %d
unparsedHead: %d
agentOptionsLegacy: %d
agentOptionsUnreadable: %d
filesSelected: %d
filesRewritten: %d
backup: %s
`, r.Mode, r.Store, r.RelayWithoutUserType, r.ParseableHead, r.UnparsedHead,
		r.AgentOptionsLegacy, r.AgentOptionsUnreadable, r.FilesSelected, r.FilesRewritten, backup)
}

// Options selects a pass. Apply takes a backup and writes; a dry run only
// counts. BackupDir is where originals of rewritten files are copied.
// Empty means <store>/.relay-repair-backup/<utc>, created only when a file
// actually changes.
type Options struct {
	Apply     bool
	BackupDir string
}

type lineCounts struct {
	untyped   int
	parseable int
	unparsed  int
}

// Repair walks <store>/conversations. It rewrites two historical shapes
// and nothing else: a user line whose text still starts with a relay head,
// and a meta.json whose agentOptions is still a {id: value} object.
// A second pass selects nothing, because both shapes are gone — an
// unparseable head is counted and left in the text, with userType set when
// it was missing, so the line is not selected again.
func Repair(store string, opt Options) (Report, error) {
	store = filepath.Clean(store)
	rep := Report{Store: store, Mode: "dry-run"}
	if opt.Apply {
		rep.Mode = "apply"
	}
	conv := filepath.Join(store, "conversations")
	info, err := os.Stat(conv)
	if err != nil {
		return rep, fmt.Errorf("conversations: %w", err)
	}
	if !info.IsDir() {
		return rep, fmt.Errorf("conversations: %s is not a directory", conv)
	}
	entries, err := os.ReadDir(conv)
	if err != nil {
		return rep, err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })

	var manifest *os.File
	defer func() {
		if manifest != nil {
			_ = manifest.Close()
		}
	}()
	ensure := func() error {
		if manifest != nil {
			return nil
		}
		dir := opt.BackupDir
		if dir == "" {
			stamp := time.Now().UTC().Format("20060102T150405Z")
			dir = filepath.Join(store, ".relay-repair-backup", stamp)
			if _, statErr := os.Stat(dir); statErr == nil {
				dir = fmt.Sprintf("%s-%d", dir, time.Now().UnixNano())
			}
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		f, err := os.OpenFile(filepath.Join(dir, "manifest.txt"), os.O_CREATE|os.O_WRONLY|os.O_EXCL|os.O_APPEND, 0o644)
		if err != nil {
			return fmt.Errorf("backup manifest: %w", err)
		}
		manifest = f
		rep.Backup = dir
		return nil
	}

	commit := func(path string, before, after []byte, perm os.FileMode) error {
		rep.FilesSelected++
		if !opt.Apply {
			return nil
		}
		if err := ensure(); err != nil {
			return err
		}
		if err := backupFile(rep.Backup, store, path, before, perm); err != nil {
			return err
		}
		if err := writeAtomic(path, after, perm); err != nil {
			return err
		}
		rel, err := filepath.Rel(store, path)
		if err != nil {
			return err
		}
		beforeSum := sha256.Sum256(before)
		afterSum := sha256.Sum256(after)
		if _, err := fmt.Fprintf(manifest, "%s\t%s\t%s\n", rel, hex.EncodeToString(beforeSum[:]), hex.EncodeToString(afterSum[:])); err != nil {
			return err
		}
		if err := manifest.Sync(); err != nil {
			return err
		}
		rep.FilesRewritten++
		return nil
	}

	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || strings.HasPrefix(name, ".") {
			continue
		}
		if err := valueobject.ValidID(name); err != nil {
			continue
		}
		dir := filepath.Join(conv, name)
		metaPath := filepath.Join(dir, "meta.json")
		if raw, perm, err := readFile(metaPath); err == nil {
			next, class, err := rewriteAgentOptions(raw)
			if err != nil {
				return rep, fmt.Errorf("%s: %w", metaPath, err)
			}
			switch class {
			case optionsLegacy:
				rep.AgentOptionsLegacy++
				if err := commit(metaPath, raw, next, perm); err != nil {
					return rep, err
				}
			case optionsUnreadable:
				rep.AgentOptionsUnreadable++
			}
		} else if !os.IsNotExist(err) {
			return rep, err
		}

		names, err := jsonlFiles(dir)
		if err != nil {
			return rep, err
		}
		for _, jsonlName := range names {
			path := filepath.Join(dir, jsonlName)
			raw, perm, err := readFile(path)
			if err != nil {
				return rep, err
			}
			next, counts, changed, err := repairJSONL(raw)
			if err != nil {
				return rep, fmt.Errorf("%s: %w", path, err)
			}
			rep.RelayWithoutUserType += counts.untyped
			rep.ParseableHead += counts.parseable
			rep.UnparsedHead += counts.unparsed
			if !changed {
				continue
			}
			if err := commit(path, raw, next, perm); err != nil {
				return rep, err
			}
		}
	}
	return rep, nil
}

func readFile(path string) ([]byte, os.FileMode, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, 0, err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, 0, err
	}
	perm := info.Mode().Perm()
	if perm == 0 {
		perm = 0o644
	}
	return raw, perm, nil
}

func jsonlFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if name == "active.jsonl" || numberedJSONL(name) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names, nil
}

func numberedJSONL(name string) bool {
	base, ok := strings.CutSuffix(name, ".jsonl")
	if !ok || base == "" {
		return false
	}
	for _, r := range base {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// repairJSONL rewrites message lines that still carry a relay head. Lines
// that do not change keep their original bytes, including a torn tail that
// has no newline yet. The file is unchanged when no line is selected.
func repairJSONL(raw []byte) ([]byte, lineCounts, bool, error) {
	var counts lineCounts
	var b bytes.Buffer
	rest := raw
	changed := false
	for len(rest) > 0 {
		i := bytes.IndexByte(rest, '\n')
		if i < 0 {
			b.Write(rest)
			break
		}
		line := rest[:i]
		rest = rest[i+1:]
		out, one, lineChanged, err := repairLine(line)
		if err != nil {
			return nil, counts, false, err
		}
		counts.untyped += one.untyped
		counts.parseable += one.parseable
		counts.unparsed += one.unparsed
		if !lineChanged {
			b.Write(line)
		} else {
			b.Write(out)
			changed = true
		}
		b.WriteByte('\n')
	}
	if !changed {
		return raw, counts, false, nil
	}
	return b.Bytes(), counts, true, nil
}

type relayJSON struct {
	ID    string `json:"id"`
	Label string `json:"label,omitempty"`
	Title string `json:"title,omitempty"`
}

func repairLine(line []byte) ([]byte, lineCounts, bool, error) {
	var counts lineCounts
	if len(bytes.TrimSpace(line)) == 0 {
		return line, counts, false, nil
	}
	var env map[string]json.RawMessage
	if err := json.Unmarshal(line, &env); err != nil {
		return line, counts, false, nil
	}
	if jsonString(env["type"]) != "message" {
		return line, counts, false, nil
	}
	var data map[string]json.RawMessage
	if err := json.Unmarshal(env["data"], &data); err != nil || data == nil {
		return line, counts, false, nil
	}
	if jsonString(data["role"]) != "user" {
		return line, counts, false, nil
	}
	content, ok := jsonStringOK(data["content"])
	if !ok {
		return line, counts, false, nil
	}
	userType, ok := jsonStringOK(data["userType"])
	if !ok {
		return line, counts, false, nil
	}
	// An owner message that happens to start with the marker keeps its
	// userType. Only an absent type, or one already relay, is in scope.
	if userType != "" && userType != "relay" {
		return line, counts, false, nil
	}
	head := parseHead(content)
	if !head.headLike {
		return line, counts, false, nil
	}
	if userType == "" {
		counts.untyped = 1
	}
	if !head.ok {
		counts.unparsed = 1
		if userType != "" {
			return line, counts, false, nil
		}
		data["userType"] = []byte(`"relay"`)
		out, err := finishLine(env, data)
		return out, counts, err == nil, err
	}
	if field, exists := data["relay"]; exists && !bytes.Equal(bytes.TrimSpace(field), []byte("null")) {
		if !sameRelay(field, head.relay) {
			counts.unparsed = 1
			if userType != "" {
				return line, counts, false, nil
			}
			data["userType"] = []byte(`"relay"`)
			out, err := finishLine(env, data)
			return out, counts, err == nil, err
		}
	}
	shifted, ok := shiftReferences(data["references"], head.body, head.prefix)
	if !ok {
		counts.unparsed = 1
		if userType != "" {
			return line, counts, false, nil
		}
		data["userType"] = []byte(`"relay"`)
		out, err := finishLine(env, data)
		return out, counts, err == nil, err
	}
	counts.parseable = 1
	body, err := json.Marshal(head.body)
	if err != nil {
		return line, counts, false, err
	}
	data["content"] = body
	if userType == "" {
		data["userType"] = []byte(`"relay"`)
	}
	if head.relay.ID != "" {
		encoded, err := json.Marshal(relayJSON{ID: head.relay.ID, Label: head.relay.Label, Title: head.relay.Title})
		if err != nil {
			return line, counts, false, err
		}
		data["relay"] = encoded
	}
	if shifted != nil {
		data["references"] = shifted
	}
	out, err := finishLine(env, data)
	return out, counts, err == nil, err
}

func finishLine(env, data map[string]json.RawMessage) ([]byte, error) {
	encoded, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	env["data"] = encoded
	return json.Marshal(env)
}

func jsonString(raw json.RawMessage) string {
	s, _ := jsonStringOK(raw)
	return s
}

func jsonStringOK(raw json.RawMessage) (string, bool) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return "", true
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", false
	}
	return s, true
}

func sameRelay(raw json.RawMessage, want valueobject.Relay) bool {
	var got relayJSON
	if err := json.Unmarshal(raw, &got); err != nil {
		return false
	}
	return valueobject.NewRelay(got.ID, got.Label, got.Title) == want
}

// shiftReferences moves selections by the stripped prefix. ok is false when
// a span would no longer name its label, in which case the line is not stripped.
// A line with no selections returns nil, true.
func shiftReferences(raw json.RawMessage, body string, prefix int) (json.RawMessage, bool) {
	if len(bytes.TrimSpace(raw)) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, true
	}
	var refs []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &refs); err != nil {
		return nil, false
	}
	if len(refs) == 0 {
		return nil, true
	}
	for _, ref := range refs {
		var label string
		var start, end int
		if json.Unmarshal(ref["label"], &label) != nil || json.Unmarshal(ref["start"], &start) != nil || json.Unmarshal(ref["end"], &end) != nil {
			return nil, false
		}
		start -= prefix
		end -= prefix
		if start < 0 || end > len(body) || end < start || !utf8.ValidString(body[:start]) || body[start:end] != label {
			return nil, false
		}
		startRaw, err := json.Marshal(start)
		if err != nil {
			return nil, false
		}
		endRaw, err := json.Marshal(end)
		if err != nil {
			return nil, false
		}
		ref["start"] = startRaw
		ref["end"] = endRaw
	}
	out, err := json.Marshal(refs)
	if err != nil {
		return nil, false
	}
	return out, true
}

func backupFile(backupRoot, store, path string, before []byte, perm os.FileMode) error {
	rel, err := filepath.Rel(store, path)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return fmt.Errorf("backup path %s is outside %s", path, store)
	}
	dst := filepath.Join(backupRoot, rel)
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	return writeAtomic(dst, before, perm)
}

// writeAtomic publishes path by rename. A crash leaves the old file or a
// temp name, never a torn target. The directory is synced after the rename
// so the name itself survives a power loss.
func writeAtomic(path string, data []byte, perm os.FileMode) error {
	if perm == 0 {
		perm = 0o644
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(perm); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return nil
	}
	_ = dir.Sync()
	_ = dir.Close()
	return nil
}
