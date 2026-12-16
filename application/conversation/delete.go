package appconversation

import (
	"context"
	"errors"
	"fmt"
	"strings"

	appjob "github.com/jahrulnr/nusashell/application/job"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// DeleteFileReport counts the room-scoped artifacts a delete removed:
// the screenshots picks pointed at, the pick records themselves, and
// the room's browser recordings. Ordinary uploads are owner-scoped and
// are never counted here — drafts and other rooms may still reference
// them.
type DeleteFileReport struct {
	Uploads    int
	Picks      int
	Recordings int
}

// DeleteReport is what one room delete removed: the message count read
// before the room went, and the room-scoped artifacts cleaned after it.
type DeleteReport struct {
	Messages int
	Files    DeleteFileReport
}

// Delete removes the conversation and everything it stored — meta, the
// live tail, every sealed segment, and conversation-owned tool output.
// A running job is interrupted before
// the repository call, so an in-flight tool or provider request dies with
// the room; queued jobs get 410. Delete returns only once the retired
// worker's loop has exited and its map entry is gone — the id is free
// again, so a new Send with the same id mints a fresh room.
//
// The repository delete runs under a background context: a caller who
// abandons Delete mid-flight must not half-delete a room.
func (app *ConversationApp) Delete(ctx context.Context, convID string) error {
	_, err := app.DeleteReport(ctx, convID, false)
	return err
}

// DeleteReport is Delete with a report and an admission choice.
// requireIdle posts through the guarded idle path: the room's worker must
// have no running or queued work at the enqueue itself, and a busy room
// is refused with 409 instead of being preempted. The message count is
// read before the delete is posted; an Info failure does not stop the
// delete — the job produces the authoritative error for a room already
// gone. Artifact cleanup after the room is gone is best-effort: a
// failure there never turns a completed delete into an error.
func (app *ConversationApp) DeleteReport(ctx context.Context, convID string, requireIdle bool) (report DeleteReport, err error) {
	// The report reads room state and posts a destructive job, so it
	// holds an admission permit for the whole operation: an import
	// reservation refuses to overlap it.
	admission, aerr := app.beginRoomAdmission(convID)
	if aerr != nil {
		return report, aerr
	}
	defer admission()
	// A lead's sidekick works for that lead alone, so it goes first: when
	// this delete later fails or is canceled, the lead can open a fresh
	// sidekick; the reverse order would leave a hidden room no surface names.
	if err := app.ResetSidekick(context.WithoutCancel(ctx), convID); err != nil {
		return report, err
	}
	deps := app.depsSnapshot()
	if info, ierr := deps.Convs.Info(ctx, convID); ierr == nil {
		report.Messages = info.MessageCount
	}
	app.forgetCompletions(convID)
	app.mu.Lock()
	delete(app.arrivals, convID)
	app.mu.Unlock()
	res := make(chan error, 1)
	j := &appjob.Delete{}
	j.Result = res
	post := app.post
	if requireIdle {
		post = app.postIdle
	}
	if _, perr := post(convID, j); perr != nil {
		if errors.Is(perr, errRoomBusy) {
			return report, apperror.New(409, "conversation is busy", perr)
		}
		return report, perr
	}
	select {
	case err := <-res:
		if err != nil {
			return report, err
		}
		// The job's reply outruns the retirement it triggers: finish
		// answers before the worker's loop exits, so a post landing in
		// that window could still Submit to the corpse and be drained
		// to a 410. Done closes only after OnTerminate dropped the map
		// entry — wait for it and the next post mints a fresh worker.
		if w := j.Worker(); w != nil {
			select {
			case <-w.Done():
			case <-ctx.Done():
				return report, apperror.New(408, "delete request canceled", ctx.Err())
			}
		}
		// The thread's view goes with it; a stale one only wastes a row.
		// Room-scoped artifacts leave with the room too — see
		// cleanupDeletedFiles, shared with the import replacement path.
		report.Files = app.cleanupDeletedFiles(ctx, convID)
		return report, nil
	case <-ctx.Done():
		return report, apperror.New(408, "delete request canceled", ctx.Err())
	}
}

// cleanupDeletedFiles removes the artifacts only the removed room owned:
// its thread view, the media descriptions its files produced, the picks
// its pages made — each naming the screenshot upload it points at — and
// its browser recordings. Ordinary uploads are owner-scoped and stay;
// only a pick's own linked screenshot goes. Every cleanup runs detached
// like the view cleanup: the room is already gone, so an abandoned caller
// must not leave its artifacts behind, and a failure never turns a
// completed removal into an error.
func (app *ConversationApp) cleanupDeletedFiles(ctx context.Context, convID string) DeleteFileReport {
	var files DeleteFileReport
	clean := context.WithoutCancel(ctx)
	if views, err := app.threadViews(); err == nil {
		_ = views.Delete(clean, convID)
	}
	app.mu.Lock()
	descriptions := app.mediaDescriptions
	app.mu.Unlock()
	if descriptions != nil {
		_ = descriptions.Purge(convID)
	}
	app.mu.Lock()
	picks, recordings, uploads, feedbacks := app.picks, app.recordings, app.uploads, app.feedbacks
	app.mu.Unlock()
	if picks != nil {
		if removed, perr := picks.DeleteConversation(clean, convID); perr == nil {
			files.Picks = len(removed)
			if uploads != nil {
				for _, p := range removed {
					if p.Upload == "" {
						continue
					}
					if uerr := uploads.Delete(clean, p.Upload); uerr == nil {
						files.Uploads++
					}
				}
			}
		}
	}
	if recordings != nil {
		if n, perr := recordings.DeleteConversation(clean, convID); perr == nil {
			files.Recordings = n
		}
	}
	if feedbacks != nil {
		_, _ = feedbacks.DeleteConversation(clean, convID)
	}
	return files
}

// DeleteAll removes every stored conversation, then the artifacts that
// only threads own — uploads, picks, recordings, and the saved views.
// Rooms delete one at a time: each Delete preempts a running turn, so a
// busy thread is cancelled, not skipped. A room already gone between
// List and its turn (404) still counts as deleted — the end state is the
// same.
//
// The global purge is all-or-nothing: when any room fails to delete, its
// uploads and views must survive, so DeleteAll reports the deleted count
// plus the ids that failed and leaves every artifact store untouched.
func (app *ConversationApp) DeleteAll(ctx context.Context) (int, error) {
	deps := app.depsSnapshot()
	infos, err := deps.Convs.List(ctx)
	if err != nil {
		return 0, err
	}
	deleted := 0
	var failed []string
	for _, info := range infos {
		if info.Resident || info.WatchOf != "" {
			// The resident room stays — and with it the watch room, which is
			// the resident's own; their history goes with everything else,
			// so no line keeps pointing at an upload the purge removes.
			if info.MessageCount > 0 {
				if err := app.Clear(ctx, info.ID); err != nil {
					failed = append(failed, info.ID)
				}
			}
			continue
		}
		err := app.Delete(ctx, info.ID)
		if err == nil || apperror.As(err).StatusCode() == 404 {
			deleted++
			continue
		}
		failed = append(failed, info.ID)
	}
	if len(failed) > 0 {
		return deleted, apperror.New(500,
			"failed to delete conversations: "+strings.Join(failed, ", "),
			fmt.Errorf("delete-all stopped with %d failures", len(failed)))
	}
	// Every thread is gone — now the shared stores empty too. A nil
	// store means the surface was never wired; skip it like the
	// per-room paths do.
	if app.uploads != nil {
		if err := app.uploads.Purge(ctx); err != nil {
			return deleted, err
		}
	}
	app.mu.Lock()
	descriptions := app.mediaDescriptions
	app.mu.Unlock()
	if descriptions != nil {
		if err := descriptions.PurgeAll(); err != nil {
			return deleted, err
		}
	}
	if app.picks != nil {
		if err := app.picks.Purge(ctx); err != nil {
			return deleted, err
		}
	}
	if app.recordings != nil {
		if err := app.recordings.Purge(ctx); err != nil {
			return deleted, err
		}
	}
	if views, err := app.threadViews(); err == nil {
		if err := views.Purge(ctx); err != nil {
			return deleted, err
		}
	}
	return deleted, nil
}
