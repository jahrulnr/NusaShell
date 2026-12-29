package repoplugin

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repohook "github.com/jahrulnr/nusashell/infrastructure/repository/hook"
)

// maxHookDocumentBytes bounds one hook document a plugin ships: a larger file
// is reported as a problem instead of read.
const maxHookDocumentBytes = 1 << 20

// digestEntry is one cached package digest: the fingerprint of the walk it
// was computed from and the digest itself.
type digestEntry struct {
	fingerprint string
	digest      string
}

// digestWalkEntry is one leaf of a package walk: a regular file or a symlink.
type digestWalkEntry struct {
	rel     string // slash-relative path under the package root
	abs     string
	size    int64  // regular files only
	mtime   int64  // modification time in nanoseconds
	target  string // symlink target text
	symlink bool
}

// skipDigestDir reports whether a directory's name is left out of a package
// digest (ADR-0023 §9): .git and __pycache__ are the two folders tools write
// on their own, so an update that only touched them must not invalidate the
// owner's hooks answer. node_modules counts: it is code the package brings
// in, and an update could ship new code through it while the answer stays.
func skipDigestDir(name string) bool {
	switch name {
	case ".git", "__pycache__":
		return true
	}
	return false
}

// Digest is the content digest of the package at dir (ADR-0023 §9): sha256
// over the sorted slash-relative paths and contents of its regular files,
// length-prefixed so no two trees collide. A symlink contributes its target
// text, never what it points at; directories named .git and __pycache__ are
// skipped at any depth, while node_modules counts like any other code; file
// modes do not count. The answer is cached per directory until the walk's
// fingerprint — paths, sizes, and modification times — changes.
func (r *Repository) Digest(ctx context.Context, dir string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	entries, err := walkDigestTree(ctx, dir)
	if err != nil {
		return "", err
	}
	fingerprint := digestFingerprint(entries)
	r.digestMu.Lock()
	cached, ok := r.digests[dir]
	r.digestMu.Unlock()
	if ok && cached.fingerprint == fingerprint {
		return cached.digest, nil
	}
	sum := sha256.New()
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		writeDigestText(sum, entry.rel)
		if entry.symlink {
			sum.Write([]byte{'l'})
			writeDigestText(sum, entry.target)
			continue
		}
		sum.Write([]byte{'f'})
		if err := writeDigestFile(ctx, sum, entry.abs, entry.size); err != nil {
			return "", err
		}
	}
	digest := hex.EncodeToString(sum.Sum(nil))
	r.digestMu.Lock()
	if r.digests == nil {
		r.digests = map[string]digestEntry{}
	}
	r.digests[dir] = digestEntry{fingerprint: fingerprint, digest: digest}
	r.digestMu.Unlock()
	return digest, nil
}

// forgetDigests drops the cached digests for dir and everything under it: a
// package that was just written must be hashed again, even when its new files
// landed in the same clock tick with the same sizes as the old ones — the
// walk's fingerprint would not see that change.
func (r *Repository) forgetDigests(dir string) {
	prefix := dir + string(filepath.Separator)
	r.digestMu.Lock()
	for key := range r.digests {
		if key == dir || strings.HasPrefix(key, prefix) {
			delete(r.digests, key)
		}
	}
	r.digestMu.Unlock()
}

// walkDigestTree lists the package's leaves sorted by their relative path.
func walkDigestTree(ctx context.Context, dir string) ([]digestWalkEntry, error) {
	if _, err := os.Lstat(dir); err != nil {
		return nil, err
	}
	var out []digestWalkEntry
	var walk func(abs, rel string) error
	walk = func(abs, rel string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		entries, err := os.ReadDir(abs)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			name := entry.Name()
			childRel := name
			if rel != "" {
				childRel = rel + "/" + name
			}
			childAbs := filepath.Join(abs, name)
			info, err := os.Lstat(childAbs)
			if err != nil {
				return err
			}
			switch {
			case info.Mode()&os.ModeSymlink != 0:
				target, err := os.Readlink(childAbs)
				if err != nil {
					return err
				}
				out = append(out, digestWalkEntry{rel: childRel, abs: childAbs, mtime: info.ModTime().UnixNano(), target: target, symlink: true})
			case info.IsDir():
				if skipDigestDir(name) {
					continue
				}
				if err := walk(childAbs, childRel); err != nil {
					return err
				}
			case info.Mode().IsRegular():
				out = append(out, digestWalkEntry{rel: childRel, abs: childAbs, size: info.Size(), mtime: info.ModTime().UnixNano()})
			}
		}
		return nil
	}
	if err := walk(dir, ""); err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].rel < out[j].rel })
	return out, nil
}

// digestFingerprint is the walk's cheap identity: every leaf's path, kind,
// size, and modification time, and a symlink's target text. A tree whose
// fingerprint did not change answers the cached digest.
func digestFingerprint(entries []digestWalkEntry) string {
	var b strings.Builder
	for _, e := range entries {
		fmt.Fprintf(&b, "%s\x00%t\x00%d\x00%d\x00%d\x00%s\x00", e.rel, e.symlink, e.size, e.mtime, len(e.target), e.target)
	}
	return b.String()
}

// writeDigestText writes one length-prefixed string so two different trees
// cannot hash to the same byte stream.
func writeDigestText(h hash.Hash, text string) {
	var length [8]byte
	binary.BigEndian.PutUint64(length[:], uint64(len(text)))
	h.Write(length[:])
	h.Write([]byte(text))
}

// writeDigestFile writes a regular file's length-prefixed content.
func writeDigestFile(ctx context.Context, h hash.Hash, path string, size int64) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	var length [8]byte
	binary.BigEndian.PutUint64(length[:], uint64(size))
	h.Write(length[:])
	written, err := io.CopyN(h, readerWithContext{ctx: ctx, r: file}, size)
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	if written != size {
		return fmt.Errorf("%s changed size while its digest was read", filepath.Base(path))
	}
	return nil
}

// readerWithContext stops a long read when the caller's context ends.
type readerWithContext struct {
	ctx context.Context
	r   io.Reader
}

func (r readerWithContext) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

// ReadHooks parses every hook document a package ships (ADR-0023 §9): each
// file Components.Hooks names, in sorted order, then each inline document the
// manifest carried. A document in the plain shape — no top-level "hooks" key,
// a known event at the top — is read as the inside of "hooks" (see
// hooksDocumentText). Every Ignored.Where and problem message starts with the
// document's relative path — the word "manifest" for an inline one. A problem
// in any one document leaves the whole plugin with no hooks.
func (r *Repository) ReadHooks(ctx context.Context, dir string, c valueobject.PluginComponents) (drepo.PluginHooks, error) {
	empty := valueobject.HookSet{Events: map[enum.HookEvent][]valueobject.HookGroup{}}
	files := append([]string(nil), c.Hooks...)
	sort.Strings(files)
	documents := make([]hookDocument, 0, len(files)+len(c.HooksInline))
	for _, rel := range files {
		if err := ctx.Err(); err != nil {
			return drepo.PluginHooks{}, err
		}
		text, tooLarge, err := readHookDocumentFile(filepath.Join(dir, filepath.FromSlash(rel)))
		if err != nil {
			return drepo.PluginHooks{}, fmt.Errorf("%s: %w", rel, err)
		}
		if tooLarge {
			return drepo.PluginHooks{Set: empty, Problem: &drepo.HookProblem{Message: rel + ": the hook file is larger than 1 MiB"}}, nil
		}
		documents = append(documents, hookDocument{where: rel, text: hooksDocumentText(text)})
	}
	for _, raw := range c.HooksInline {
		documents = append(documents, hookDocument{where: "manifest", text: hooksDocumentText(string(raw))})
	}
	out := drepo.PluginHooks{Set: empty, Ignored: []drepo.HookIgnored{}}
	for _, doc := range documents {
		set, ignored, problem := repohook.ParseHooks(doc.text)
		if problem != nil {
			return drepo.PluginHooks{Set: empty, Problem: &drepo.HookProblem{Message: doc.where + ": " + problem.Message, Line: problem.Line, Column: problem.Column}}, nil
		}
		// With keeps a disabled document from contributing anything: a
		// document that turns hooks off runs none of its own commands.
		out.Set = out.Set.With(set)
		for _, ig := range ignored {
			out.Ignored = append(out.Ignored, drepo.HookIgnored{Where: doc.where + ": " + ig.Where, Why: ig.Why})
		}
	}
	return out, nil
}

// hookDocument is one hook document as ReadHooks read it: where it came from
// (a relative path, or "manifest" for an inline one) and its text.
type hookDocument struct {
	where string
	text  string
}

// readHookDocumentFile reads one hook file: over maxHookDocumentBytes answers
// tooLarge without reading it.
func readHookDocumentFile(path string) (text string, tooLarge bool, err error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", false, err
	}
	if !info.Mode().IsRegular() {
		return "", false, errors.New("is not a regular file")
	}
	if info.Size() > maxHookDocumentBytes {
		return "", true, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", false, err
	}
	if len(raw) > maxHookDocumentBytes {
		return "", true, nil
	}
	return string(raw), false, nil
}

// hooksDocumentText reads one hooks document of a plugin package (ADR-0023
// §9) — a hook file or an inline manifest document: a document with no
// top-level "hooks" key but with a known event name at the top is the inside
// of "hooks", and a disableAllHooks it declares stays at the top where the
// parser reads it. Text that does not parse is answered exactly as written,
// so the parser reports a JSON error with the document's own line and
// column.
func hooksDocumentText(text string) string {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal([]byte(text), &doc); err != nil {
		return text // ParseHooks reports the broken document, offset and all
	}
	if _, wrapped := doc["hooks"]; wrapped {
		return text
	}
	hasEvent := false
	for key := range doc {
		if _, known := enum.ParseHookEvent(key); known {
			hasEvent = true
			break
		}
	}
	if !hasEvent {
		return text
	}
	wrapper := map[string]json.RawMessage{}
	inner := map[string]json.RawMessage{}
	for key, value := range doc {
		if key == "disableAllHooks" || key == "description" {
			// Top-level metadata keeps its place at the top of the wrapper,
			// where the parser knows it.
			wrapper[key] = value
			continue
		}
		inner[key] = value
	}
	encoded, err := json.Marshal(inner)
	if err != nil {
		return text
	}
	wrapper["hooks"] = encoded
	wrapped, err := json.Marshal(wrapper)
	if err != nil {
		return text
	}
	return string(wrapped)
}
