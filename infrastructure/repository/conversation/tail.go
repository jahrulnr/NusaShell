package repoconversation

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// roomTail is what one room's history says about work in flight: the streams
// still open and the background finishes the room was told about. It is built
// by reading active.jsonl once and then only what was appended since, so a
// question asked at every turn boundary does not read the history again.
type roomTail struct {
	file   os.FileInfo
	offset int64 // everything before it is a complete line already noted

	openReplies map[string]bool // message id -> stream without its message
	openTools   map[string]bool // previewKey -> preview without its output

	parked  []valueobject.Completion // arrival order
	arrived map[string]bool          // keys with a completion line here
	read    map[string]bool          // keys a receipt or a read line names
	// sealed holds the keys each archive segment knows. Segments never change
	// in place, so one is read once; it is read only when a finish arrives.
	sealed map[string]sealedKeys
}

type sealedKeys struct {
	file os.FileInfo
	keys map[string]bool
}

// previewKey names one call of one message: call ids repeat across messages.
func previewKey(messageID, callID string) string { return messageID + "\x00" + callID }

// tailLine is the part of a line roomTail reads.
type tailLine struct {
	Type       string                          `json:"type"`
	MessageID  string                          `json:"messageId"`
	CallID     string                          `json:"callId"`
	Completion *valueobject.Completion         `json:"completion"`
	Receipts   []valueobject.CompletionReceipt `json:"receipts"`
	Data       *struct {
		ID                 string                          `json:"id"`
		CompletionReceipts []valueobject.CompletionReceipt `json:"completionReceipts"`
	} `json:"data"`
}

// note folds one line in. Noting a line twice changes nothing.
func (t *roomTail) note(l tailLine) {
	switch l.Type {
	case lineReplyStream:
		t.openReplies[l.MessageID] = true
	case lineToolStream:
		t.openTools[previewKey(l.MessageID, l.CallID)] = true
	case lineToolOutput:
		for key := range t.openTools {
			if _, callID, _ := cutPreviewKey(key); callID == l.CallID {
				delete(t.openTools, key)
			}
		}
	case lineMessage:
		if l.Data == nil {
			return
		}
		delete(t.openReplies, l.Data.ID)
		t.markRead(l.Data.CompletionReceipts)
	case lineCompletion:
		if c := l.Completion; c != nil && !t.arrived[c.Key()] {
			t.arrived[c.Key()] = true
			t.parked = append(t.parked, *c)
		}
	case lineCompletionRead:
		t.markRead(l.Receipts)
	}
}

func cutPreviewKey(key string) (messageID, callID string, ok bool) {
	m, c, ok := bytes.Cut([]byte(key), []byte{0})
	return string(m), string(c), ok
}

func (t *roomTail) markRead(receipts []valueobject.CompletionReceipt) {
	for _, rc := range receipts {
		if rc.Source != "" && rc.ID != "" {
			t.read[rc.Key()] = true
		}
	}
}

// pending lists the finishes nothing has read, oldest first.
func (t *roomTail) pending() []valueobject.Completion {
	kept := t.parked[:0]
	for _, c := range t.parked {
		if !t.read[c.Key()] {
			kept = append(kept, c)
		}
	}
	t.parked = kept
	return append([]valueobject.Completion(nil), kept...)
}

// tail answers the room's tail, brought up to the end of active.jsonl.
// Callers hold r.mu and the store lock. A file that is not the one read before
// — a compaction or an edit replaced it — is read from the start.
func (r *ConversationRepository) tail(convID string) (*roomTail, error) {
	path := filepath.Join(r.convDir(convID), activeFile)
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		r.forgetTail(convID)
		return newRoomTail(), nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	t := r.tails[convID]
	if t == nil || t.file == nil || !os.SameFile(t.file, fi) || fi.Size() < t.offset {
		fresh := newRoomTail()
		if t != nil {
			fresh.sealed = t.sealed
		}
		t = fresh
	}
	if fi.Size() > t.offset {
		raw := make([]byte, fi.Size()-t.offset)
		if _, err := f.ReadAt(raw, t.offset); err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		if err := t.follow(raw); err != nil {
			return nil, fmt.Errorf("conversation %s: %w", convID, err)
		}
	}
	t.file = fi
	if r.tails == nil {
		r.tails = make(map[string]*roomTail)
	}
	r.tails[convID] = t
	return t, nil
}

func newRoomTail() *roomTail {
	return &roomTail{
		openReplies: map[string]bool{}, openTools: map[string]bool{},
		arrived: map[string]bool{}, read: map[string]bool{},
	}
}

// follow notes the appended lines. It keeps readLines' tolerance: a damaged
// final line is a crash remnant the next append cuts off, so it is neither
// noted nor passed; an undamaged one without its newline is noted but read
// again once the newline is there.
func (t *roomTail) follow(raw []byte) error {
	for len(raw) > 0 {
		line, rest, ended := bytes.Cut(raw, []byte{'\n'})
		size := int64(len(raw) - len(rest))
		if trimmed := bytes.TrimSpace(line); len(trimmed) > 0 {
			var l tailLine
			if err := json.Unmarshal(trimmed, &l); err != nil || l.Type == "" {
				if len(bytes.TrimSpace(rest)) == 0 {
					return nil
				}
				return fmt.Errorf("corrupt line: %w", err)
			}
			t.note(l)
		}
		if !ended {
			return nil
		}
		t.offset += size
		raw = rest
	}
	return nil
}

// forgetTail drops what is remembered of a room whose files another operation
// replaces.
func (r *ConversationRepository) forgetTail(convID string) { delete(r.tails, convID) }

// knows reports whether the room ever heard of a finish, in its live history
// or an archived one.
func (r *ConversationRepository) knows(convID string, t *roomTail, key string) (bool, error) {
	if t.arrived[key] || t.read[key] {
		return true, nil
	}
	segs, err := sealedSegments(r.convDir(convID))
	if err != nil {
		return false, err
	}
	known := false
	for _, seg := range segs {
		fi, err := os.Stat(seg)
		if err != nil {
			return false, err
		}
		name := filepath.Base(seg)
		had, ok := t.sealed[name]
		if !ok || !os.SameFile(had.file, fi) || had.file.Size() != fi.Size() || !had.file.ModTime().Equal(fi.ModTime()) {
			lines, err := readLines(seg)
			if err != nil {
				return false, err
			}
			had = sealedKeys{file: fi, keys: map[string]bool{}}
			for _, rc := range knownFinishes(lines) {
				had.keys[rc.Key()] = true
			}
			if t.sealed == nil {
				t.sealed = map[string]sealedKeys{}
			}
			t.sealed[name] = had
		}
		known = known || had.keys[key]
	}
	return known, nil
}

// knownFinishes lists every finish the lines name: parked, read, or carried by
// a message.
func knownFinishes(lines [][]byte) []valueobject.CompletionReceipt {
	var out []valueobject.CompletionReceipt
	seen := map[string]bool{}
	add := func(rc valueobject.CompletionReceipt) {
		if rc.Source != "" && rc.ID != "" && !seen[rc.Key()] {
			seen[rc.Key()] = true
			out = append(out, rc)
		}
	}
	for _, raw := range lines {
		// Most lines name none; the cheap look spares parsing them.
		if !bytes.Contains(raw, []byte(`"completion`)) {
			continue
		}
		var l tailLine
		if json.Unmarshal(raw, &l) != nil {
			continue
		}
		if c := l.Completion; c != nil {
			add(valueobject.CompletionReceipt{Source: c.Source, ID: c.ID, Occurrence: c.Occurrence})
		}
		for _, rc := range l.Receipts {
			add(rc)
		}
		if l.Data != nil {
			for _, rc := range l.Data.CompletionReceipts {
				add(rc)
			}
		}
	}
	return out
}
