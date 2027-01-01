package repoconversation

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

// RoomIDs lists the ids of the rooms the store currently holds, in List's
// order. A room deleted between this answer and a SnapshotRoom call
// reports ErrRoomGone there.
func (r *ConversationRepository) RoomIDs(ctx context.Context) ([]string, error) {
	infos, err := r.List(ctx)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(infos))
	for _, info := range infos {
		ids = append(ids, info.ID)
	}
	return ids, nil
}

// SnapshotRoom copies one room's files into dstDir — meta.json, sealed
// segments, active.jsonl, a pending stream.jsonl, completions.json,
// pending-selection.json, and the tool-output subtree — while holding the
// store lock, so the copy is a state the store itself would load: meta and
// active history can never disagree the way a raw folder copy can
// (load.go refuses a room whose counts its message stream does not back).
// The lock is released when the copy ends; the caller zips dstDir
// afterwards. Store debris — the .lock file, rewrite
// payloads and parked segments, atomic-write temps — is left behind.
func (r *ConversationRepository) SnapshotRoom(ctx context.Context, id, dstDir string) error {
	if err := validID(id); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	unlock, err := r.lockStore()
	if err != nil {
		return err
	}
	defer unlock()

	dir := r.convDir(id)
	st, err := os.Lstat(dir)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return fmt.Errorf("%w: %s", drepo.ErrRoomGone, id)
	case err != nil:
		return err
	case !st.IsDir():
		// A file, link, or socket holding the name is not a room.
		return fmt.Errorf("%w: %s", drepo.ErrRoomGone, id)
	}

	var rels []string
	hasMeta := false
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return nil // links and special files are never room content
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		if skipRoomEntry(rel, d.Name()) {
			return nil
		}
		rels = append(rels, rel)
		if rel == metaFile {
			hasMeta = true
		}
		return nil
	})
	if err != nil {
		return err
	}
	if !hasMeta {
		// Directories without a record are not rooms — List skips them
		// the same way.
		return fmt.Errorf("%w: %s", drepo.ErrRoomGone, id)
	}

	if err := os.MkdirAll(dstDir, 0o700); err != nil {
		return err
	}
	for _, rel := range rels {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := copyRoomFile(filepath.Join(dir, rel), filepath.Join(dstDir, rel)); err != nil {
			return err
		}
	}
	return nil
}

// skipRoomEntry reports whether a room entry is store debris rather than
// room content. The skip names are the store's own write-protocol debris,
// which only ever sits at the room root — a tool-output file is content
// whatever its name holds. The history folder is skipped whole: it is written
// from the messages the copy already has, and written again when needed.
func skipRoomEntry(rel, name string) bool {
	if first, _, nested := strings.Cut(filepath.ToSlash(rel), "/"); nested && first == historyDir {
		return true
	}
	return filepath.Dir(rel) == "." && (name == lockFileName || transientName(name))
}

// RoomContentSize sums the bytes SnapshotRoom would copy out of the room
// at dir — the same entries under the same skip rules. A backup listing
// sizes a room without holding the store lock.
func RoomContentSize(dir string) (int64, error) {
	var total int64
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		if skipRoomEntry(rel, d.Name()) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		total += info.Size()
		return nil
	})
	return total, err
}

// transientName reports whether a room entry is store debris rather than
// room content: the sealed-edit payload and parked segments
// (*.rewrite, *.rewrite-old), atomic-write temps (*.tmp, *.tmp-*), and
// partial downloads (*.part). The store's own repair glob treats *.tmp*
// the same way.
func transientName(name string) bool {
	return strings.HasSuffix(name, ".rewrite") ||
		strings.HasSuffix(name, ".rewrite-old") ||
		strings.HasSuffix(name, ".part") ||
		strings.Contains(name, ".tmp")
}

// copyRoomFile copies one regular file into the snapshot, creating its
// parent directory private. Room content is owner data, so the copy gets
// the store's own privacy: dirs 0700, files 0600.
func copyRoomFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}
