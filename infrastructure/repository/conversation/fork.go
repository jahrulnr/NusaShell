package repoconversation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Fork copies a room's stored history into a new one: every sealed segment and
// the live tail, with the message attachments and tool-output files they
// reference. dst names the copy and supplies its bindings; the stored
// messages come from srcID, which is only read.
//
// The copy is assembled in the staging area and its record is written there
// last; a single rename then publishes it. Nothing is visible under the new
// name until that record exists, so Info, List, and Load never find a
// half-copied thread, and a failed fork leaves neither a published room nor an
// orphan directory behind.
func (r *ConversationRepository) Fork(ctx context.Context, srcID string, dst *aggregate.Conversation) error {
	if err := validID(srcID); err != nil {
		return err
	}
	if err := validID(dst.ID()); err != nil {
		return err
	}
	if dst.ID() == srcID {
		return apperror.New(400, "a fork needs a new conversation id", nil)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	unlock, err := r.lockStore()
	if err != nil {
		return err
	}
	defer unlock()

	src, err := r.readMeta(srcID)
	if err != nil {
		return err
	}
	srcDir, dstDir := r.convDir(srcID), r.convDir(dst.ID())
	if _, err := os.Stat(dstDir); err == nil {
		return apperror.New(409, "conversation "+dst.ID()+" already exists", nil)
	}
	stage, err := r.stageRoom(dst.ID())
	if err != nil {
		return err
	}
	// A published copy has moved out of the staging name; a failed one is
	// dropped whole.
	defer os.RemoveAll(stage)

	for i := range src.SealedSegments {
		name := fmt.Sprintf("%d.jsonl", i)
		if err := copyStream(filepath.Join(srcDir, name), filepath.Join(stage, name), srcDir, dstDir); err != nil {
			return err
		}
	}
	if err := copyStream(filepath.Join(srcDir, activeFile), filepath.Join(stage, activeFile), srcDir, dstDir); err != nil {
		return err
	}
	if err := copyTree(filepath.Join(srcDir, toolOutputDir), filepath.Join(stage, toolOutputDir)); err != nil {
		return err
	}

	// The record goes in before the rename: the publish is one atomic step, so
	// a crash cannot leave a directory whose meta is missing, and the counters
	// describe exactly the streams just copied.
	m := metaFor(dst)
	m.CreatedAt = time.Now()
	// A fork is a new room incarnation: it mints its own generation so an
	// input accepted under the source can never run here (ADR-0006 §4).
	if m.Generation, err = mintGeneration(); err != nil {
		return err
	}
	m.MessageCount, m.ActiveCount, m.SealedSegments = src.MessageCount, src.ActiveCount, src.SealedSegments
	if err := writeMetaFile(stage, m); err != nil {
		return err
	}
	return renamePath(stage, dstDir)
}

// copyStream rebuilds one stored stream for the copy. What is still under way
// in the source stays there: a reply or a tool output without its end, and the
// background finishes, which report to the room that started the work. A line that references a
// file inside the source room — tool output a message or a call carries — is
// repointed at the copy's own directory; every other line is written exactly
// as it was stored, patches included.
func copyStream(src, dst, srcDir, dstDir string) error {
	lines, err := readLines(src)
	if err != nil {
		return err
	}
	from := "file://" + filepath.Join(srcDir, toolOutputDir) + string(filepath.Separator)
	to := "file://" + filepath.Join(dstDir, toolOutputDir) + string(filepath.Separator)
	// A stored line holds the path as JSON text, where a Windows separator
	// and characters such as & are escaped.
	quoted, err := json.Marshal(from)
	if err != nil {
		return err
	}
	stored := quoted[1 : len(quoted)-1]
	bound, _, err := bindLines(lines)
	if err != nil {
		return fmt.Errorf("fork %s: %w", filepath.Base(src), err)
	}
	settled := map[string]bool{}
	for _, b := range bound {
		if b.rec.Type == lineToolOutput {
			settled[fmt.Sprint(b.owner, b.rec.CallID)] = true
		}
	}
	out := make([][]byte, 0, len(lines))
	for _, b := range bound {
		switch b.rec.Type {
		case lineCompletion, lineCompletionRead:
			continue
		case lineReplyStream:
			if b.owner < 0 {
				continue
			}
		case lineToolStream:
			if b.owner < 0 || !settled[fmt.Sprint(b.owner, b.rec.CallID)] {
				continue
			}
		}
		line := b.raw
		if !bytes.Contains(line, stored) {
			out = append(out, line)
			continue
		}
		rewritten, err := repointLine(line, from, to)
		if err != nil {
			return fmt.Errorf("fork %s: %w", filepath.Base(src), err)
		}
		out = append(out, rewritten)
	}
	return writeFileAtomic(dst, joinLines(out), 0o600)
}

// repointLine rewrites the stored file references of one line, leaving every
// other field of the record intact.
func repointLine(line []byte, from, to string) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.UseNumber() // counters keep their exact text instead of a float64 round trip
	var node any
	if err := dec.Decode(&node); err != nil {
		return nil, fmt.Errorf("corrupt line: %w", err)
	}
	repointURIs(node, from, to)
	return json.Marshal(node)
}

// repointURIs walks a decoded line for attachment uri values under the source
// room's directory and moves them to the copy's.
func repointURIs(node any, from, to string) {
	switch v := node.(type) {
	case map[string]any:
		for key, value := range v {
			if s, ok := value.(string); ok && key == "uri" && strings.HasPrefix(s, from) {
				v[key] = to + strings.TrimPrefix(s, from)
				continue
			}
			repointURIs(value, from, to)
		}
	case []any:
		for _, item := range v {
			repointURIs(item, from, to)
		}
	}
}

// copyTree copies the files a room spilled — its tool output — byte for byte,
// so the copy's history points at its own files instead of the source's. A
// missing source tree holds nothing to copy.
func copyTree(src, dst string) error {
	entries, err := os.ReadDir(src)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		return nil
	}
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return err
	}
	for _, e := range entries {
		// The spill folder holds plain files this store wrote. Anything else
		// there was planted, and a copy must not follow it.
		if !e.Type().IsRegular() {
			return fmt.Errorf("fork: %s is not a regular file", filepath.Join(src, e.Name()))
		}
		data, err := os.ReadFile(filepath.Join(src, e.Name()))
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dst, e.Name()), data, 0o600); err != nil {
			return err
		}
	}
	return nil
}
