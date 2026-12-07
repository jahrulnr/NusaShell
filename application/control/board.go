package appcontrol

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	appboard "github.com/jahrulnr/nusashell/application/board"
	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Wake queues a project-board message into a thread. It is never steered into
// a running turn: board text is not the owner's words, so it waits for the
// room's FIFO. The SystemEvent record keeps it operational evidence — never
// an owner instruction — in both the transcript and the model's head.
func (a *App) Wake(ctx context.Context, convID, text string) error {
	if _, err := a.rooms.Info(ctx, convID); err != nil {
		return err
	}
	if a.queue == nil {
		return apperror.New(503, "conversation queue unavailable", nil)
	}
	ev := valueobject.NewSystemEvent("", valueobject.EventSourceBoard, enum.EventRoutine, "Tickets you watch changed")
	_, err := a.queue.Enqueue(ctx, convID, "", "", text, nil, appjob.SendOptions{
		Origin: valueobject.TurnOrigin{Kind: enum.TurnOriginBoard},
		Event:  &ev,
	})
	return err
}

// ReadAttachment reads one file a board comment attaches. Relative paths mean
// the calling thread's workspace, the same contract relayed attachments use.
func (a *App) ReadAttachment(ctx context.Context, self, spec string) (appboard.FileInput, error) {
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
