package appcontrol

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// DeleteInput names the room to delete. Thread is an id or an @label;
// Force interrupts a running turn instead of refusing the busy room.
type DeleteInput struct {
	Thread string `json:"thread"`
	Force  bool   `json:"force"`
}

// RoomDeleter deletes one room and reports what it removed. The
// conversation broker owns the use case; control only gates who may ask.
type RoomDeleter interface {
	DeleteReport(ctx context.Context, conversationID string, requireIdle bool) (appconversation.DeleteReport, error)
}

// ManagesThreads reports whether the calling thread may manage the
// owner's threads and projects — the resident room's reach. An unknown or
// empty caller reads as without it; only a real lookup failure is an
// error, so the MCP tool filter never hides tools on a transient miss.
func (a *App) ManagesThreads(ctx context.Context, self string) (bool, error) {
	if strings.TrimSpace(self) == "" {
		return false, nil
	}
	info, err := a.rooms.Info(ctx, self)
	if err != nil {
		if apperror.As(err).StatusCode() == apperror.StatusNotFound {
			return false, nil
		}
		return false, err
	}
	return info.Role().ManagesThreads(), nil
}

// Delete removes one disposable thread. Only the resident room may call
// it — every other caller is refused before the target is even resolved.
// The resident room itself and watch rooms are permanent. Without force
// a busy room is refused twice over: the live-turn check answers first,
// and the worker's idle admission is the atomic backstop for work that
// landed in between. With force the running turn is interrupted by the
// preempting delete job and the answer names what it cut.
func (a *App) Delete(ctx context.Context, self string, in DeleteInput) (result map[string]any, err error) {
	target := ""
	defer func(start time.Time) { a.note(self, "delete", target, start, err) }(time.Now())
	thread := strings.TrimSpace(in.Thread)
	if thread == "" {
		return nil, apperror.New(400, "thread is required", nil)
	}
	if utf8.RuneCountInString(thread) > 384 {
		return nil, apperror.New(400, "thread is too long", nil)
	}
	caller, err := a.rooms.Info(ctx, self)
	if err != nil {
		return nil, err
	}
	if !caller.Role().ManagesThreads() {
		return nil, apperror.New(403, "only the resident conversation may delete threads", nil)
	}
	info, err := a.resolve(ctx, thread)
	if err != nil {
		return nil, err
	}
	target = info.ID
	if info.Role() == enum.RoomResident {
		return nil, apperror.NewCoded(409, "resident_permanent", "the resident room is permanent — clear or compact it instead of deleting", nil)
	}
	var turnID, turnKind string
	active := false
	if a.turns != nil {
		turnID, turnKind, active = a.turns.ActiveTurn(info.ID)
	}
	if active && !in.Force {
		return nil, apperror.New(409, "that thread is busy — retry when it is idle, or pass force to interrupt the running turn", nil)
	}
	if a.deleter == nil {
		return nil, apperror.New(503, "thread deletion is unavailable", nil)
	}
	report, err := a.deleter.DeleteReport(ctx, info.ID, !in.Force)
	if err != nil {
		return nil, err
	}
	out := map[string]any{
		"deleted":  true,
		"id":       info.ID,
		"label":    info.Label,
		"title":    info.Title,
		"messages": report.Messages,
		"files": map[string]any{
			"uploads": report.Files.Uploads,
			"picks":   report.Files.Picks,
		},
	}
	if in.Force && active {
		out["interruptedTurn"] = map[string]any{"id": turnID, "kind": turnKind}
	}
	return out, nil
}
