package reporestore

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// JournalName is the extend apply's write-ahead log inside the staging
// dir. Every filesystem operation is journaled BEFORE it runs, so a
// crash at any point leaves enough facts to undo exactly what ran.
const JournalName = "journal.jsonl"

// Journal operations.
const (
	// JournalDisplace moved a live item into the pre-restore dir.
	JournalDisplace = "displace"
	// JournalPlace moved a staged item into the live root.
	JournalPlace = "place"
)

// JournalOp is one journal.jsonl line. Rel is storage-root-relative
// ("conversations/c_x", "nusashell.db"), never staging-relative. Staged
// is the place op's source path relative to <staging>/extend —
// "storage/conversations/c_x" for an ordinary payload item,
// "storage/logs" for the whole logs tree that lands under
// logs/restored-<ts>, or an exact "work/…" path for a merged database
// the preparation phase produced. Undo renames the live path back to
// exactly this staged path, so the journal must record where the bytes
// actually came from.
type JournalOp struct {
	Op     string `json:"op"`
	Rel    string `json:"rel"`
	Staged string `json:"staged,omitempty"`
}

// JournalPath locates the journal inside a staging dir.
func JournalPath(stagingDir string) string {
	return filepath.Join(stagingDir, JournalName)
}

// JournalAppend writes one op line and fsyncs before returning — the
// write-ahead guarantee the apply depends on. The op is validated like
// a read would: a bug that would journal an unusable path fails the
// step instead of poisoning the undo record.
func JournalAppend(fs drepo.RestoreFS, stagingDir string, op JournalOp) error {
	if err := validateJournalOp(op); err != nil {
		return err
	}
	line, err := json.Marshal(op)
	if err != nil {
		return err
	}
	return fs.AppendFile(JournalPath(stagingDir), append(line, '\n'))
}

// JournalRead loads every op in order. A missing journal is an empty
// list — an apply that crashed before its first item left nothing to
// undo. A final line without its newline is a torn append whose
// operation never ran and is dropped; any other corruption — a bad
// line, an unknown op, a path outside the extend roots — fails the read
// so the caller preserves the journal instead of guessing at undo.
func JournalRead(fs drepo.RestoreFS, stagingDir string) ([]JournalOp, error) {
	data, err := fs.ReadFile(JournalPath(stagingDir))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	// A write-ahead line is durable only once its newline lands: a tail
	// without one is a partial write — no operation it could describe
	// ever ran.
	if len(data) > 0 && data[len(data)-1] != '\n' {
		if i := bytes.LastIndexByte(data, '\n'); i >= 0 {
			data = data[:i+1]
		} else {
			data = nil
		}
	}
	var ops []JournalOp
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var op JournalOp
		if err := json.Unmarshal(line, &op); err != nil {
			return nil, fmt.Errorf("journal.jsonl has a corrupt line: %w", err)
		}
		if err := validateJournalOp(op); err != nil {
			return nil, err
		}
		ops = append(ops, op)
	}
	return ops, sc.Err()
}

// journalDBNames are the live SQLite database files an extend may
// publish — each can carry -wal/-shm/-journal sidecars that are
// displaced (never placed) when the main file is replaced.
// secrets.key is a top-level publication target too, but it is not a
// database and has no sidecars.
var journalDBNames = map[string]bool{
	"nusashell.db": true,
	"secrets.db":   true,
	"whatsapp.db":  true,
}

// journalTopFiles are the exact top-level live names an extend may
// place: the merged application database, the merged vault pair, and
// the WhatsApp session store.
var journalTopFiles = map[string]bool{
	"nusashell.db": true,
	"secrets.db":   true,
	"secrets.key":  true,
	"whatsapp.db":  true,
}

// journalSidecarSuffixes are the SQLite sidecar endings a replaced
// database's live files may carry.
var journalSidecarSuffixes = []string{"-wal", "-shm", "-journal"}

// journalWorkSources maps the only staged work products a place op may
// carry to the exact live name each publishes under. The merged
// databases are the preparation phase's private outputs — never the
// archive's input copies and never a payload path.
var journalWorkSources = map[string]string{
	"work/nusashell.db":      "nusashell.db",
	"work/vault/secrets.db":  "secrets.db",
	"work/vault/secrets.key": "secrets.key",
}

// validateJournalOp proves an op's paths are canonical safe names under
// the extend roots before rollback joins them to the live root, the
// pre-restore dir, or the staging tree. Anything else is corruption —
// the journal is owner-adjacent state, not a trusted script.
func validateJournalOp(op JournalOp) error {
	switch op.Op {
	case JournalDisplace:
		if op.Staged != "" {
			return fmt.Errorf("journal.jsonl displace op carries a staged path")
		}
		if !validJournalRel(op.Rel) {
			return fmt.Errorf("journal.jsonl has unsafe rel path %q", op.Rel)
		}
	case JournalPlace:
		if !validJournalPlace(op) {
			return fmt.Errorf("journal.jsonl place op has unsafe source %q for rel %q", op.Staged, op.Rel)
		}
	default:
		return fmt.Errorf("journal.jsonl has unknown op %q", op.Op)
	}
	return nil
}

// journalSidecarRel reports whether rel is a SQLite sidecar name of one
// of the publishable databases — displace-only, never a place target.
func journalSidecarRel(rel string) bool {
	for name := range journalDBNames {
		for _, suffix := range journalSidecarSuffixes {
			if rel == name+suffix {
				return true
			}
		}
	}
	return false
}

// validJournalRel reports whether rel is a safe storage-root-relative
// destination: an exact top-level publication name (with its SQLite
// sidecar forms), or root/<something> under one of the extend dir
// roots — at least root/<child>, no parent segments, no absolute or
// backslash forms.
func validJournalRel(rel string) bool {
	if !valueobject.ValidBackupEntryName(rel) {
		return false
	}
	if journalTopFiles[rel] || journalSidecarRel(rel) {
		return true
	}
	root, rest, ok := strings.Cut(rel, "/")
	return ok && rest != "" && extendRoots[root]
}

// validJournalPlace proves a place op's source→destination pair: the
// merged work products publish to their exact live names, payload items
// keep their storage-relative name verbatim ("storage/<rel>"), and the
// whole staged logs tree is the only "storage/logs" source, landing
// under logs/restored-<ts>. Sidecar rels are never placed, work/
// sources outside the exact map are refused, and nothing under input/
// — merge inputs are never publication sources.
func validJournalPlace(op JournalOp) bool {
	rel, staged := op.Rel, op.Staged
	if !validJournalRel(rel) || journalSidecarRel(rel) {
		return false
	}
	if dest, ok := journalWorkSources[staged]; ok {
		return rel == dest
	}
	if strings.HasPrefix(staged, "work/") {
		return false
	}
	if staged == "storage/"+rel && journalPayloadRel(rel) {
		return true
	}
	return staged == "storage/logs" &&
		strings.HasPrefix(rel, "logs/restored-") && journalPayloadRel(rel)
}

// journalPayloadRel reports whether rel may receive a same-named
// payload file: anything under an extend dir root, plus whatsapp.db —
// the one top-level file restored verbatim. The merged database names
// and secrets.key are work products, never payload.
func journalPayloadRel(rel string) bool {
	if rel == "whatsapp.db" {
		return true
	}
	root, rest, ok := strings.Cut(rel, "/")
	return ok && rest != "" && extendRoots[root]
}
