package job

import (
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// RoomHeads keeps each room's committed system head, and the section texts its
// model was told, while the server runs (ADR-0032). The prompt is the
// harness's, so none of it is stored with the room: a start begins empty, and a
// room's first turn builds its head from what this version ships and what its
// sections say now. Until then, and after that, the head stands as built, so
// the provider's cached prefix survives every later turn.
//
// Every method works on a nil receiver: a composition without one builds the
// head of every turn anew.
type RoomHeads struct {
	mu    sync.Mutex
	rooms map[string]roomHead
	now   func() time.Time
}

type roomHead struct {
	head      string
	announced map[string]string
	used      time.Time
}

// roomHeadIdle is how long a head outlives its room's last turn. No provider
// keeps a cached prefix longer, so dropping it then costs nothing: the next
// turn builds it again.
var roomHeadIdle = enum.PromptCacheTTL24h.Lifetime()

// NewRoomHeads returns an empty registry.
func NewRoomHeads() *RoomHeads {
	return &RoomHeads{rooms: map[string]roomHead{}, now: time.Now}
}

// keep records the head the room's aggregate carries.
func (r *RoomHeads) keep(conv *aggregate.Conversation) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	maps.DeleteFunc(r.rooms, func(_ string, h roomHead) bool { return now.Sub(h.used) > roomHeadIdle })
	r.rooms[conv.ID()] = roomHead{head: conv.Head(), announced: conv.Announced(), used: now}
}

// restore puts the kept head on an aggregate that was loaded without one, and
// reports whether the aggregate carries a head now.
func (r *RoomHeads) restore(conv *aggregate.Conversation) bool {
	if conv.HeadCommitted() || r == nil {
		return conv.HeadCommitted()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	h, ok := r.rooms[conv.ID()]
	if !ok {
		return false
	}
	h.used = r.now()
	r.rooms[conv.ID()] = h
	conv.CommitHead(h.head, h.announced)
	return true
}

// copyTo gives a room's copy the head the copied history was sent under.
func (r *RoomHeads) copyTo(srcID, dstID string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if h, ok := r.rooms[srcID]; ok {
		r.rooms[dstID] = roomHead{head: h.head, announced: maps.Clone(h.announced), used: r.now()}
	}
}

// Forget drops a room's head: the room is gone, or its history no longer holds
// what the kept texts say the model was told.
func (r *RoomHeads) Forget(convID string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	delete(r.rooms, convID)
	r.mu.Unlock()
}

// What the harness's own notes look like in a room's history.
const (
	headSectionNote = "Head section \""
	headRebuiltNote = "The system prompt of this thread was built again and holds what applies now. Where an earlier note here says that one of its head sections changed or was removed, go by the system prompt."
)

// Step-level notes that hold until another replaces them.
const (
	recordOrigin = "origin"
	recordWorker = "worker" // released versions told a worker room its limits
)

// headRebuilt is the announced key that asks the next step boundary for
// headRebuiltNote.
const headRebuilt = "head_rebuilt"

// historyBaselines reads from the live history what a new head must go on from:
// the origin the model was last told, a worker note that nothing has withdrawn,
// and whether section notes that the new head replaces stand in it.
func historyBaselines(messages []entity.Message) map[string]string {
	baselines := map[string]string{}
	record := func(text, name string) string {
		opening := entity.RecordReminder(name, "")
		i := strings.LastIndex(text, opening)
		if i < 0 {
			return ""
		}
		body, _, _ := strings.Cut(text[i+len(opening):], "\n</system-reminder>")
		return body
	}
	for _, m := range messages {
		if !m.Reminder() {
			continue
		}
		text := m.Content()
		if v := record(text, recordOrigin); v != "" {
			baselines[recordOrigin] = v
		}
		if v := record(text, recordWorker); v != "" {
			baselines[recordWorker] = v
		}
		if strings.Contains(text, entity.ReminderText(sectionRemovedNote(recordWorker))) {
			delete(baselines, recordWorker)
		}
		section := strings.LastIndex(text, entity.ReminderTag+"\n"+headSectionNote)
		if section > strings.LastIndex(text, headRebuiltNote) {
			baselines[headRebuilt] = headRebuiltNote
		} else if strings.Contains(text, headRebuiltNote) {
			delete(baselines, headRebuilt)
		}
	}
	return baselines
}

func sectionRemovedNote(name string) string { return headSectionNote + name + "\" was removed." }

// dropsNotes reports whether rewriting the history from msgID on takes harness
// notes away that the kept head counts as told.
func dropsNotes(messages []entity.Message, msgID string) bool {
	i := slices.IndexFunc(messages, func(m entity.Message) bool { return m.ID() == msgID })
	return i < 0 || slices.ContainsFunc(messages[i:], entity.Message.Reminder)
}
