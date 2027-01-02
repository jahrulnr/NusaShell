package repoconversation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// The two files released versions kept beside a room's history.
const (
	storedStreamJournal  = "stream.jsonl"
	storedCompletionBook = "completions.json"
)

// migrateOneHistory moves both into active.jsonl (ADR-0030): what a crash left
// of a reply or a tool's output becomes an open stream, which the boot that
// follows recovers, and the background finishes become completion and
// completion_read lines. Each file is backed up, its lines are published in one
// atomic rewrite, and only then is it removed, so a rerun after a crash finds
// the lines there and adds nothing. A journal damaged before its last line
// fails the step, as it kept the released version from starting.
func migrateOneHistory(ctx context.Context, storageDir, backupDir string) error {
	root := filepath.Join(storageDir, "conversations")
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if err := migrateRoomHistory(filepath.Join(root, e.Name()), backupDir, e.Name()); err != nil {
			return fmt.Errorf("conversation %s: %w", e.Name(), err)
		}
	}
	return nil
}

func migrateRoomHistory(dir, backupDir, convID string) error {
	journal, book := filepath.Join(dir, storedStreamJournal), filepath.Join(dir, storedCompletionBook)
	journalRaw, err := os.ReadFile(journal)
	hasJournal := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	bookRaw, err := os.ReadFile(book)
	hasBook := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if !hasJournal && !hasBook {
		return nil
	}
	active := filepath.Join(dir, activeFile)
	lines, err := readLines(active)
	if err != nil {
		return err
	}
	had := len(lines)
	if hasJournal {
		add, err := migrateStreamJournal(journalRaw, lines)
		if err != nil {
			return fmt.Errorf("%s: %w", storedStreamJournal, err)
		}
		lines = append(lines, add...)
	}
	if hasBook {
		segs, err := sealedSegments(dir)
		if err != nil {
			return err
		}
		known := knownFinishes(lines)
		for _, seg := range segs {
			sealed, err := readLines(seg)
			if err != nil {
				return err
			}
			known = append(known, knownFinishes(sealed)...)
		}
		add, err := migrateCompletionBook(bookRaw, known)
		if err != nil {
			return fmt.Errorf("%s: %w", storedCompletionBook, err)
		}
		lines = append(lines, add...)
	}
	if len(lines) > had {
		if _, err := os.Stat(active); err == nil {
			if err := backupMigrationFile(backupDir, convID, active); err != nil {
				return err
			}
		}
	}
	for _, f := range []struct {
		path    string
		present bool
	}{{journal, hasJournal}, {book, hasBook}} {
		if f.present {
			if err := backupMigrationFile(backupDir, convID, f.path); err != nil {
				return err
			}
		}
	}
	if len(lines) > had {
		if err := writeFileAtomic(active, joinLines(lines), 0o600); err != nil {
			return err
		}
	}
	for _, path := range []string{journal, book} {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	slog.Info("file migration one_history", "conversation", convID, "lines", len(lines)-had)
	return nil
}

// migrateStreamJournal renders a released journal as stream lines. One whose
// message, or whose call's output, already reached the history was only waiting
// to be removed.
func migrateStreamJournal(raw []byte, history [][]byte) ([][]byte, error) {
	type journalRecord struct {
		Head *struct {
			MessageID  string `json:"messageId"`
			ToolCallID string `json:"toolCallId"`
			streamHeadRecord
		} `json:"head"`
		Part   *messagePartRecord `json:"part"`
		Call   *toolCallRecord    `json:"call"`
		CallID string             `json:"callId"`
		Output string             `json:"output"`
		Result *bool              `json:"result"`
	}
	var records []journalRecord
	stored := bytes.Split(raw, []byte{'\n'})
	for i, line := range stored {
		if line = bytes.TrimSpace(line); len(line) == 0 {
			continue
		}
		var rec journalRecord
		if err := json.Unmarshal(line, &rec); err != nil {
			if len(bytes.TrimSpace(bytes.Join(stored[i+1:], nil))) == 0 {
				break // a crash cut the last line short
			}
			return nil, fmt.Errorf("line %d: %w", i+1, err)
		}
		records = append(records, rec)
	}
	if len(records) == 0 {
		return nil, nil
	}
	head := records[0].Head
	if head == nil {
		return nil, errors.New("the first line names no message")
	}
	bound, _, err := bindLines(history)
	if err != nil {
		return nil, err
	}
	tool := head.ToolCallID != ""
	owner := -1
	for _, b := range bound {
		switch b.rec.Type {
		case lineReplyStream:
			if !tool && b.rec.MessageID == head.MessageID {
				return nil, nil // moved by a run a crash cut short
			}
		case lineToolStream:
			if tool && b.rec.MessageID == head.MessageID && b.rec.CallID == head.ToolCallID {
				return nil, nil
			}
		case lineMessage:
			if b.rec.Data != nil && b.rec.Data.ID == head.MessageID {
				if !tool {
					return nil, nil
				}
				owner = b.owner
			}
		case lineToolOutput:
			if tool && b.owner == owner && b.rec.CallID == head.ToolCallID {
				return nil, nil
			}
		}
	}
	// One line per token was the old file's cost; neighbours join here. A
	// tool's live output was kept whole, whatever its size; the history takes
	// what a new recording would.
	var out []lineRecord
	recorded := 0
	for _, rec := range records {
		p, err := decodeStreamPiece(lineRecord{Part: rec.Part, Call: rec.Call, CallID: rec.CallID, Output: rec.Output, Result: rec.Result})
		if err != nil {
			return nil, err
		}
		if tool {
			p.Output = p.Output[:min(len(p.Output), drepo.MaxCallPreview-recorded)]
			if recorded += len(p.Output); p.Output == "" {
				break
			}
			rec.Output = p.Output
		}
		if n := len(out); n > 0 && joinsPiece(out[n-1], p) {
			if p.Part != nil {
				out[n-1].Part.Text += p.Part.Text
			} else {
				out[n-1].Output += p.Output
			}
			continue
		}
		line := lineRecord{Type: lineReplyStream, MessageID: head.MessageID, Part: rec.Part, Call: rec.Call, CallID: rec.CallID, Output: rec.Output, Result: rec.Result}
		if tool {
			line.Type = lineToolStream
		} else if len(out) == 0 {
			line.Stream = &streamHeadRecord{Author: head.Author, CreatedAt: head.CreatedAt}
		}
		out = append(out, line)
	}
	lines := make([][]byte, 0, len(out))
	for _, l := range out {
		raw, err := json.Marshal(l)
		if err != nil {
			return nil, err
		}
		lines = append(lines, raw)
	}
	return lines, nil
}

// joinsPiece reports whether a piece goes on with the text of the line before.
func joinsPiece(prev lineRecord, p drepo.ReplyStreamPiece) bool {
	if p.Part != nil && prev.Part != nil {
		return p.Part.Kind == prev.Part.Kind && (p.Part.Kind == entity.MessagePartText || p.Part.Kind == entity.MessagePartReasoning)
	}
	return p.Output != "" && prev.Output != "" && p.CallID == prev.CallID
}

// migrateCompletionBook renders a released book as lines: the finishes still
// waiting, and the rest as read.
func migrateCompletionBook(raw []byte, known []valueobject.CompletionReceipt) ([][]byte, error) {
	var book struct {
		Seen    []valueobject.CompletionReceipt `json:"seen"`
		Pending []valueobject.Completion        `json:"pending"`
	}
	if err := json.Unmarshal(raw, &book); err != nil {
		return nil, err
	}
	have := map[string]bool{}
	for _, rc := range known {
		have[rc.Key()] = true
	}
	var lines [][]byte
	add := func(rec lineRecord) error {
		line, err := json.Marshal(rec)
		if err == nil {
			lines = append(lines, line)
		}
		return err
	}
	for _, c := range book.Pending {
		if c.Source == "" || c.ID == "" || have[c.Key()] {
			continue // a receipt in the history says it was read
		}
		have[c.Key()] = true
		if err := add(lineRecord{Type: lineCompletion, Completion: &c}); err != nil {
			return nil, err
		}
	}
	var read []valueobject.CompletionReceipt
	for _, rc := range book.Seen {
		if rc.Source != "" && rc.ID != "" && !have[rc.Key()] {
			have[rc.Key()] = true
			read = append(read, rc)
		}
	}
	if len(read) > 0 {
		if err := add(lineRecord{Type: lineCompletionRead, Receipts: read}); err != nil {
			return nil, err
		}
	}
	return lines, nil
}
