package appcontrol

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	appboard "github.com/jahrulnr/nusashell/application/board"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Wake delivers a project-board message into a thread through the same
// ladder a prompt takes — steer a live turn, start one when idle, queue
// only behind what is already waiting. What keeps board text from reading
// as the owner's words is provenance, not the channel: the line carries a
// SystemEvent, which the transcript records as an operational event
// (LLMUserTypeEvent), so steering it into a running turn is safe. The
// outcome says what the ladder did; a room waiting on the owner or a full
// queue is skipped, not forced — the change stays on the board.
func (a *App) Wake(ctx context.Context, convID, text string) (appboard.WakeOutcome, error) {
	out, err := a.SendEvent(ctx, EventInput{
		Thread: convID,
		Text:   text,
		Title:  "Tickets you watch changed",
	})
	if err != nil {
		switch apperror.As(err).StatusCode() {
		case 404:
			// The room is gone: the board forgets the thread.
			return appboard.WakeOutcome{}, err
		case 409:
			return appboard.WakeOutcome{Delivery: "skipped", Reason: "permission"}, nil
		case 429:
			return appboard.WakeOutcome{Delivery: "skipped", Reason: "full"}, nil
		default:
			return appboard.WakeOutcome{}, err
		}
	}
	delivery, _ := out["delivery"].(string)
	return appboard.WakeOutcome{Delivery: delivery}, nil
}

// SpawnThread opens the project room a board "new" assignee names. It is
// the board's own spawn: the first line carries the ticket's dispatch
// record, and no relay head — the room is the owner's new teammate, not a
// message from the assigning thread.
// The admitted row must carry its @label; a room without one broke the
// harness contract the board assigns by.
func (a *App) SpawnThread(ctx context.Context, in appboard.ThreadSpawn) (appboard.SpawnedThread, error) {
	out, err := a.Spawn(ctx, "", SpawnInput{
		Prompt: in.Prompt, Title: in.Title, Project: in.Project,
		Agent: in.Agent, Provider: in.Provider, Model: in.Model,
		Effort: in.Effort, Origin: enum.TurnOriginBoard, Fusion: in.Fusion, Dispatch: &in.Dispatch,
	})
	if err != nil {
		return appboard.SpawnedThread{}, err
	}
	thread, _ := out["thread"].(Thread)
	if thread.Label == "" {
		return appboard.SpawnedThread{}, apperror.New(500, "the new thread was admitted without a label", nil)
	}
	return appboard.SpawnedThread{ID: thread.ID, Label: thread.Label, Title: thread.Title}, nil
}

// ReadAttachment reads one file a board comment attaches. Relative paths mean
// the calling thread's workspace, the same contract relayed attachments use.
func (a *App) ReadAttachment(ctx context.Context, self, spec string) (appboard.FileInput, error) {
	if a.elsewhere(ctx, self) {
		name, mediaType, data, err := a.readElsewhere(ctx, self, spec, func(string) (int64, string) {
			return entity.MaxTicketFileBytes, "ticket file cap"
		})
		return appboard.FileInput{Name: name, MediaType: mediaType, Data: data}, err
	}
	abs, err := a.senderPath(ctx, self, spec)
	if err != nil {
		return appboard.FileInput{}, err
	}
	info, err := os.Lstat(abs)
	if err != nil {
		return appboard.FileInput{}, apperror.New(400, "cannot read "+abs, err)
	}
	if !info.Mode().IsRegular() {
		return appboard.FileInput{}, apperror.New(400, abs+" is not a regular file", nil)
	}
	if info.Size() > entity.MaxTicketFileBytes {
		return appboard.FileInput{}, apperror.New(413, fmt.Sprintf("%s is over the 25 MiB ticket file cap", filepath.Base(abs)), nil)
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return appboard.FileInput{}, apperror.New(400, "cannot read "+abs, err)
	}
	return appboard.FileInput{Name: filepath.Base(abs), MediaType: mediaTypeFor(abs), Data: data}, nil
}
