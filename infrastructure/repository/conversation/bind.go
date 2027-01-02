package repoconversation

import (
	"encoding/json"
	"fmt"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// boundLine is one stored line and the message it belongs to.
type boundLine struct {
	raw []byte
	rec lineRecord
	// owner is the index among the stream's message lines: the message itself,
	// the message a patch names, or the one a reply_stream ends in. -1 is none:
	// a patch whose message is elsewhere, an open stream, a background finish.
	owner int
}

// bindLines resolves which message every line belongs to, so an operation that
// moves or drops a message takes all of it. A patch binds to the most recent
// message before it that has its id, because call ids repeat; a reply_stream
// belongs to the message that comes after it.
func bindLines(lines [][]byte) (bound []boundLine, messages int, err error) {
	callOwner, msgOwner := map[string]int{}, map[string]int{}
	for _, l := range lines {
		b := boundLine{raw: l, owner: -1}
		if err := json.Unmarshal(l, &b.rec); err != nil {
			return nil, 0, fmt.Errorf("corrupt line: %w", err)
		}
		switch b.rec.Type {
		case lineMessage:
			b.owner = messages
			if b.rec.Data != nil {
				msgOwner[b.rec.Data.ID] = messages
				for _, call := range b.rec.Data.ToolCalls {
					callOwner[call.ID] = messages
				}
			}
			messages++
		case lineMessagePart, lineDelivery, lineToolStream:
			if i, ok := msgOwner[b.rec.MessageID]; ok {
				b.owner = i
			}
		case lineToolOutput:
			if i, ok := callOwner[b.rec.CallID]; ok {
				b.owner = i
			}
		}
		bound = append(bound, b)
	}
	for i := range bound {
		if bound[i].rec.Type == lineReplyStream {
			if owner, ok := msgOwner[bound[i].rec.MessageID]; ok {
				bound[i].owner = owner
			}
		}
	}
	return bound, messages, nil
}

// knownLine reports whether the store writes lines of this type.
func knownLine(kind string) bool {
	switch kind {
	case lineMessage, lineToolOutput, lineDelivery, lineMessagePart,
		lineReplyStream, lineToolStream, lineCompletion, lineCompletionRead:
		return true
	}
	return false
}

// unreadFinishes lists the keys the lines park and nothing in them reads.
func unreadFinishes(bound []boundLine) map[string]bool {
	unread := map[string]bool{}
	for _, b := range bound {
		if b.rec.Completion != nil {
			unread[b.rec.Completion.Key()] = true
		}
	}
	read := func(list []valueobject.CompletionReceipt) {
		for _, rc := range list {
			delete(unread, rc.Key())
		}
	}
	for _, b := range bound {
		read(b.rec.Receipts)
		if b.rec.Data != nil {
			read(b.rec.Data.CompletionReceipts)
		}
	}
	return unread
}
