package repoconversation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

var _ drepo.ConversationImporter = (*ConversationRepository)(nil)

// importStale is the one refusal every version/occupancy disagreement
// shares: the caller previewed one store state and found another, so the
// only correct response is a fresh preview — never a silent overwrite.
func importStale(id, detail string) error {
	return apperror.NewCoded(409, "conversation_import_stale",
		"conversation "+id+" changed since it was previewed; preview the import again",
		errors.New(detail))
}

// importProtected refuses to replace a room that belongs to a live worker
// role. Those rooms are managed by the runtime that spawned them; an import
// overwriting one would orphan work the store cannot see.
func importProtected(id string, m metaRecord) error {
	return apperror.NewCoded(409, "conversation_import_protected",
		"conversation "+id+" is reserved for a live worker role and cannot be imported over",
		fmt.Errorf("resident=%v watchOf=%q reviewOf=%q workerOf=%q sidekickOf=%q build=%v",
			m.Resident, m.WatchOf, m.ReviewOf, m.WorkerOf, m.SidekickOf, m.Build != nil))
}

// ImportLive publishes one complete imported room into the live store —
// the seam a chat-import use case calls after planning names and bindings.
// expected nil claims a free room id; nonnil replaces only the exact
// incarnation it names (generation, record timestamps, message count), so
// a room that was cleared, rewritten, or recreated since the preview is
// refused instead of silently overwritten.
//
// The write reuses Clear's staging protocol: the room is built whole in
// the staging area and published with renames, an overwrite parks the live
// room first and puts it back if the publish fails, and a crash between
// the two renames is repaired by recoverRoom on the next read. The
// replacement is a new incarnation — it never carries the old or the
// document's generation.
func (r *ConversationRepository) ImportLive(ctx context.Context, room drepo.ImportedRoom, expected *drepo.RoomImportVersion) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validID(room.ID); err != nil {
		return err
	}
	// The app plans final names; the store only re-asserts the label rule
	// and refuses a handle another room already owns.
	if label := valueobject.NormalizeLabel(room.Label); label != "" && !valueobject.ValidLabel(label) {
		return apperror.New(400, "invalid label",
			fmt.Errorf("label %q is not a usable handle", room.Label))
	}

	// Everything that does not need the store lock is prepared up front:
	// the meta projection and the full encoded history. The generation is
	// the one field minted inside the lock, so only the small meta marshal
	// happens there — never a second pass over the message bytes.
	meta := importedMeta(room)
	active, err := importedActive(room.Messages)
	if err != nil {
		return err
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	unlock, err := r.lockStore()
	if err != nil {
		return err
	}
	defer unlock()

	dir := r.convDir(room.ID)
	// A swap a crash interrupted can leave this room parked with its name
	// empty; recover before the occupancy decision so a create cannot
	// publish over — and a later recovery discard — the parked copy.
	if err := r.recoverRoom(room.ID); err != nil {
		return err
	}
	overwrite := expected != nil
	// prevLabel is the stored room's own handle on an overwrite; an
	// incoming label identical to it is not a new claim, matching the
	// unchanged-owner rule assignLabel applies on ordinary saves.
	var prevLabel string
	info, err := os.Lstat(dir)
	switch {
	case errors.Is(err, os.ErrNotExist):
		if overwrite {
			return importStale(room.ID, "expected room is absent")
		}
	case err != nil:
		return err
	case !info.IsDir():
		// A file or symlink holding the name is an occupied name, never a
		// room the import may replace.
		return importStale(room.ID, "room name is held by a non-directory")
	case !overwrite:
		return importStale(room.ID, "room id is already taken")
	default:
		// Overwrite: the folder must be a trustworthy room record before
		// it may be moved aside — readMeta finishes any interrupted swap
		// and refuses a torn archive rather than hiding it.
		m, err := r.readMeta(room.ID)
		if err != nil {
			if ae := apperror.As(err); ae != nil && ae.StatusCode() == apperror.StatusNotFound {
				return importStale(room.ID, "room record is absent")
			}
			return err
		}
		prevLabel = valueobject.NormalizeLabel(m.Label)
		if m.Generation != expected.Generation ||
			!m.CreatedAt.Equal(expected.CreatedAt) ||
			!m.UpdatedAt.Equal(expected.UpdatedAt) ||
			m.MessageCount != expected.MessageCount {
			return importStale(room.ID, "stored room no longer matches the previewed version")
		}
		// Resident, watch, review, worker, sidekick, skill build, and
		// sandboxed rooms belong to a live role; an import never replaces one.
		if m.Resident || m.WatchOf != "" || m.ReviewOf != "" || m.WorkerOf != "" || m.SidekickOf != "" || m.Build != nil || m.Sandboxed {
			return importProtected(room.ID, m)
		}
	}

	// A nonempty incoming label — new or changed — must not collide with a
	// handle another room owns, including one parked for recovery. The
	// room's own unchanged handle is not a claim.
	if label := valueobject.NormalizeLabel(room.Label); label != "" && label != prevLabel {
		used, err := r.labelsInUseLocked(room.ID)
		if err != nil {
			return err
		}
		if owner, taken := used[label]; taken {
			return importStale(room.ID, fmt.Sprintf("label %q is owned by conversation %s", label, owner))
		}
	}

	generation, err := mintGeneration()
	if err != nil {
		return err
	}
	meta.Generation = generation
	metaRaw, err := json.Marshal(meta)
	if err != nil {
		return err
	}

	stage, err := r.stageRoom(room.ID)
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if err := writeFileAtomic(filepath.Join(stage, metaFile), metaRaw, 0o600); err != nil {
		return err
	}
	if err := writeFileAtomic(filepath.Join(stage, activeFile), active, 0o600); err != nil {
		return err
	}
	syncDir(stage)

	// Every rename below moves an entry between the live level and the
	// staging area, so both parents are synced at each boundary — the
	// same durability writeFileAtomicImpl gives a file publish.
	stageParent := filepath.Join(r.path, stagingRoot)
	syncParents := func() {
		syncDir(r.path)
		syncDir(stageParent)
	}

	// Recheck the live entry at the publish boundary: the name must still
	// hold the shape the checks above approved — absent for a create, a
	// real directory for an overwrite.
	info, err = os.Lstat(dir)
	switch {
	case overwrite:
		if err == nil && !info.IsDir() {
			return importStale(room.ID, "room name changed while the import was staged")
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if errors.Is(err, os.ErrNotExist) {
			return importStale(room.ID, "room disappeared while the import was staged")
		}
	default:
		if err == nil {
			return importStale(room.ID, "room id was claimed while the import was staged")
		}
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}

	if !overwrite {
		if err := renamePath(stage, dir); err != nil {
			return err
		}
		syncParents()
		return nil
	}

	// Overwrite: park the live room, publish the staged one, and put the
	// old room back if the publish fails — the same point-of-no-return
	// protocol Clear uses.
	parked, err := r.parkedName(room.ID)
	if err != nil {
		return err
	}
	if err := renamePath(dir, parked); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return importStale(room.ID, "room disappeared while the import was staged")
		}
		return err
	}
	syncParents()
	if err := renamePath(stage, dir); err != nil {
		if rerr := renamePath(parked, dir); rerr != nil {
			return fmt.Errorf("import %s: publish the imported room: %w; putting the room back failed too, its contents stay parked and are restored on the next read: %w", room.ID, err, rerr)
		}
		syncParents()
		return err
	}
	syncParents()
	// The imported room owns the name now; the parked old copy is debris.
	// A failed drop costs space, never readability — the next recovery
	// removes it — but it is logged, not silent.
	if err := removeAllPath(parked); err != nil {
		slog.Warn("could not remove the replaced conversation's old copy",
			"conversation", room.ID, "err", err)
	}
	return nil
}

// syncDir fsyncs a directory after a rename boundary, best-effort like
// writeFileAtomicImpl's parent sync: the entries are already durable once
// the files inside them are.
func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}
