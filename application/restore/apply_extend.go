package restore

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	reporestore "github.com/jahrulnr/nusashell/infrastructure/repository/restore"
)

// extendItem is one unit the extend apply moves into the live root:
// a conversation room, an uploads/picks/recordings/providers/agents
// child or file, a browser profile, the whole staged logs tree landing
// under logs/restored-<ts>/, a payload database file, or a merged work
// product. rel is always storage-root-relative — it is what the journal
// records; stagedRel is the same item's path under <staging>/extend
// ("storage/<rel>" for payload, "work/…" for merged databases,
// "storage/logs" for the logs tree). A displaceOnly item carries no
// stagedRel: it journals and moves an existing live file — a replaced
// database's SQLite sidecar — into the pre-restore dir and places
// nothing in return.
type extendItem struct {
	rel          string
	staged       string // absolute path of the staged copy; "" when displaceOnly
	stagedRel    string // path relative to <staging>/extend, for the journal
	cat          valueobject.BackupCategory
	roomID       string // chats items only
	isRoom       bool
	displaceOnly bool
}

// ApplyExtend performs the staged extend restore at boot. The
// preparation phase merges the selected domain content and credentials
// into private working copies under staging — the live tree is only
// read — then every publication is journaled item-by-item: file payload
// lands at its storage-relative path, merged databases replace their
// live files after their SQLite sidecars are displaced, and the merged
// config document is written to the configured path outside the root.
// Atomicity comes from the journal plus the marker's config flags:
// every displace/place is written to journal.jsonl (fsync'd) before it
// runs, the config overwrite is flagged before it happens, and any
// failure — or a Recover after a crash — undoes it all by filesystem
// facts, never by assumption.
func ApplyExtend(ctx context.Context, d ApplyDeps) Outcome {
	r := newApplyRun(d)

	// read: the marker and the staged tree. Nothing changes yet.
	if err := r.hook("read"); err != nil {
		return r.stepFailedExtend(err)
	}
	marker, err := reporestore.ReadPending(r.d.StorageDir)
	if err != nil {
		return r.rollbackExtend(fmt.Errorf("cannot read pending marker: %w", err))
	}
	if marker == nil || marker.Mode != reporestore.ModeExtend {
		return Outcome{}
	}
	r.marker = marker
	if marker.State != reporestore.PendingStaged {
		// An "applying" marker means a previous boot died mid-apply —
		// never continue it; undo whatever the journal recorded. The
		// marker's pre-restore dir is the run's owned one.
		r.preDir = marker.PreRestoreDir
		return r.rollbackExtend(errors.New("an interrupted restore was rolled back"))
	}
	r.res.Mode = marker.Mode
	r.res.Categories = marker.Categories
	r.res.Files = marker.Manifest.Files
	stagedStorage := filepath.Join(r.staging, reporestore.ExtendName, "storage")
	if ok, err := r.fs.Exists(stagedStorage); err != nil {
		return r.rollbackExtend(err)
	} else if !ok {
		return r.rollbackExtend(fmt.Errorf("staged extend restore is missing %s", stagedStorage))
	}
	r.res.Threads.Before = r.countRooms()

	// mark: same contract as replace — "applying" plus the pre-restore
	// dir name, and the name must be free before the mark (a
	// pre-existing dir means the facts could point at foreign data).
	// The run owns the name only once the marker records it.
	if err := r.hook("mark"); err != nil {
		return r.stepFailedExtend(err)
	}
	preDirName := reporestore.PreRestoreDirName(r.d.StorageDir, r.d.Now())
	if ok, err := r.fs.Exists(preDirName); err != nil {
		return r.rollbackExtend(err)
	} else if ok {
		return r.rollbackExtend(fmt.Errorf("pre-restore folder already exists: %s", preDirName))
	}
	marker.State = reporestore.PendingApplying
	marker.PreRestoreDir = preDirName
	marker.StartedAt = r.d.Now().UTC().Format(time.RFC3339)
	if err := reporestore.WritePending(r.staging, marker); err != nil {
		return r.rollbackExtend(err)
	}
	r.preDir = preDirName

	// prepare: the offline working files — merged application database,
	// merged vault — and the config candidate are built before any
	// live item moves. Preparation only reads the live tree and writes
	// under staging, so a failure here leaves the install untouched.
	if err := r.hook("prepare"); err != nil {
		return r.stepFailedExtend(err)
	}
	work, err := reporestore.PrepareExtendWork(ctx, reporestore.ExtendWorkInput{
		StorageDir: r.d.StorageDir,
		StagingDir: r.staging,
		Selection: reporestore.ExtendSelection{
			Categories:           extendCategorySet(marker.Categories),
			RestoreOwnerPassword: marker.RestoreOwnerPassword,
		},
		OpenAppDB: r.d.OpenAppDB,
		Auth:      r.d.Auth,
	})
	if err != nil {
		return r.rollbackExtend(fmt.Errorf("cannot prepare extend work: %w", err))
	}
	if err := r.prepareExtendConfig(marker); err != nil {
		return r.rollbackExtend(err)
	}
	skipBrowser, err := r.browserProfilesExternal()
	if err != nil {
		return r.rollbackExtend(err)
	}

	// items: enumerate the staged tree plus the work products and
	// place each item under its storage-relative path, journaling
	// every move first.
	items, err := r.extendItems(stagedStorage, work, skipBrowser)
	if err != nil {
		return r.rollbackExtend(err)
	}
	renames := make(map[string]valueobject.RoomRename, len(marker.Renames))
	for _, rn := range marker.Renames {
		renames[rn.ID] = rn
	}
	r.res.Counts = map[string]int{}
	// The domain merge's own totals ride beside the per-category item
	// counts — distinct keys, never conflated with files placed.
	for k, v := range work.Counts {
		r.res.Counts[k] = v
	}
	for _, item := range items {
		if err := r.hook("item:" + item.rel); err != nil {
			return r.stepFailedExtend(err)
		}
		if err := r.placeExtendItem(ctx, item, renames); err != nil {
			return r.rollbackExtend(err)
		}
		if item.cat != "" {
			r.res.Counts[string(item.cat)]++
		}
	}

	// config-write: the merged document goes to the exact configured
	// path — never a path the archive named. The marker records the
	// pending write and whether a previous config existed BEFORE the
	// overwrite, so a crash or rollback puts back exactly what was
	// there (or removes what was not).
	if r.configWrite {
		if err := r.hook("config-write"); err != nil {
			return r.stepFailedExtend(err)
		}
		marker.ConfigWritePending = true
		marker.ConfigExisted = r.configExisted
		if err := reporestore.WritePending(r.staging, marker); err != nil {
			return r.rollbackExtend(err)
		}
		if err := r.fs.WriteFileAtomic(r.d.ConfigPath, r.mergedConfig); err != nil {
			return r.rollbackExtend(err)
		}
		r.wroteConfig = true
		// Best-effort second copy inside the pre-restore dir — the
		// staging copy written during prepare is the mandatory one and
		// outlives the marker; this one is for the owner's inspection.
		if r.configExisted && r.preDir != "" {
			if err := r.checkRealDir(r.preDir); err == nil {
				_ = r.fs.WriteFileAtomic(filepath.Join(r.preDir, reporestore.PreviousConfigName), r.oldConfig)
			}
		}
	}

	// result: the login outcome is the preparation's D9 answer —
	// "restored" only on the explicit opt-in, "kept" otherwise.
	if err := r.hook("result"); err != nil {
		return r.stepFailedExtend(err)
	}
	r.finishExtendPreDir()
	r.res.State = reporestore.ResultSucceeded
	r.res.RolledBack = false
	r.res.Login = work.Login
	if r.res.Login == "" {
		r.res.Login = "kept"
	}
	r.res.Threads.After = r.countRooms()
	r.res.At = r.d.Now()
	if err := reporestore.WriteResult(r.d.StorageDir, &r.res); err != nil {
		return r.rollbackExtend(err)
	}

	// cleanup: pending.json — the commit point — goes first; the
	// journal and staged copies may go with the rest of staging after.
	if err := r.hook("cleanup"); err != nil {
		return r.stepFailedExtend(err)
	}
	if err := r.commitStaging(); err != nil {
		return r.rollbackExtend(err)
	}

	r.d.Log.Info("restore extend applied", "categories", marker.Categories,
		"items", len(items), "threadsBefore", r.res.Threads.Before, "threadsAfter", r.res.Threads.After,
		"login", r.res.Login, "skipped", len(r.res.Skipped))
	return Outcome{Applied: true, Result: r.res}
}

// stepFailedExtend routes a non-crash step failure into the journal
// rollback; a simulated crash returns with disk state untouched.
func (r *applyRun) stepFailedExtend(err error) Outcome {
	if errors.Is(err, ErrSimulatedCrash) {
		return Outcome{}
	}
	return r.rollbackExtend(err)
}

// extendItems enumerates everything the apply may place, in journal
// order: first the displace-only sidecar items of every database being
// replaced (deterministic — fixed database order, then -wal/-shm/
// -journal), then every regular item sorted by storage-relative path.
// The staged payload tree contributes file items; the preparation
// phase's work products contribute the merged database publications.
func (r *applyRun) extendItems(stagedStorage string, work reporestore.ExtendWork, skipBrowser bool) ([]extendItem, error) {
	extendDir := filepath.Join(r.staging, reporestore.ExtendName)
	var items []extendItem

	// Replaced databases lose their live SQLite sidecars before the
	// main file moves — a stale -wal/-shm/-journal next to a fresh
	// database would corrupt it. Only sidecars that actually exist are
	// journaled; the final sort orders them deterministically by rel
	// (per database: -journal, -shm, -wal) ahead of every main file.
	var replaced []string
	if work.AppDB != "" {
		replaced = append(replaced, "nusashell.db")
	}
	if work.SecretsDB != "" {
		replaced = append(replaced, "secrets.db")
	}
	if ok, err := lexists(r.fs, filepath.Join(stagedStorage, "whatsapp.db")); err != nil {
		return nil, err
	} else if ok {
		replaced = append(replaced, "whatsapp.db")
	}
	for _, db := range replaced {
		for _, suffix := range []string{"-wal", "-shm", "-journal"} {
			rel := db + suffix
			exists, err := lexists(r.fs, filepath.Join(r.d.StorageDir, filepath.FromSlash(rel)))
			if err != nil {
				return nil, err
			}
			if exists {
				items = append(items, extendItem{rel: rel, displaceOnly: true})
			}
		}
	}

	children := func(root string, cat valueobject.BackupCategory) error {
		dir := filepath.Join(stagedStorage, root)
		names, err := r.fs.ReadDir(dir)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		sort.Strings(names)
		for _, name := range names {
			rel := root + "/" + name
			items = append(items, extendItem{
				rel:       rel,
				staged:    filepath.Join(dir, name),
				stagedRel: "storage/" + rel,
				cat:       cat,
				roomID:    name,
				isRoom:    root == "conversations",
			})
		}
		return nil
	}
	for _, spec := range []struct {
		root string
		cat  valueobject.BackupCategory
	}{
		{"conversations", valueobject.BackupChats},
		{"uploads", valueobject.BackupUploads},
		{"picks", valueobject.BackupUploads},
		{"recordings", valueobject.BackupLogs},
	} {
		if err := children(spec.root, spec.cat); err != nil {
			return nil, err
		}
	}

	// providers/ and agents/ contribute one item per file, however
	// deep the staged tree nests them.
	for _, root := range []string{"providers", "agents"} {
		if err := r.extendFiles(stagedStorage, root, valueobject.BackupSettings, &items); err != nil {
			return nil, err
		}
	}

	// Browser credentials land per profile — each child of the staged
	// browser tree is one item. An effective browser dir outside
	// <storage>/browser is outside the storage lease: those profiles
	// are skipped and reported by name instead of written.
	browserDir := filepath.Join(stagedStorage, "browser")
	if names, err := r.fs.ReadDir(browserDir); err == nil {
		sort.Strings(names)
		for _, name := range names {
			rel := "browser/" + name
			if skipBrowser {
				r.res.Skipped = append(r.res.Skipped, rel)
				continue
			}
			items = append(items, extendItem{
				rel:       rel,
				staged:    filepath.Join(browserDir, name),
				stagedRel: "storage/" + rel,
				cat:       valueobject.BackupCredentials,
			})
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}

	// The WhatsApp session store is a whole database file — payload,
	// never a merge input.
	if ok, err := lexists(r.fs, filepath.Join(stagedStorage, "whatsapp.db")); err != nil {
		return nil, err
	} else if ok {
		items = append(items, extendItem{
			rel:       "whatsapp.db",
			staged:    filepath.Join(stagedStorage, "whatsapp.db"),
			stagedRel: "storage/whatsapp.db",
			cat:       valueobject.BackupCredentials,
		})
	}

	// The archive's logs tree lands whole under a fresh restored-<ts>
	// directory — live log files are never touched, and a
	// same-timestamp tree already live gets a free suffix instead of
	// being displaced.
	if names, err := r.fs.ReadDir(filepath.Join(stagedStorage, "logs")); err == nil && len(names) > 0 {
		rel, err := r.freeLogDir()
		if err != nil {
			return nil, err
		}
		items = append(items, extendItem{
			rel:       rel,
			staged:    filepath.Join(stagedStorage, "logs"),
			stagedRel: "storage/logs",
			cat:       valueobject.BackupLogs,
		})
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}

	// The merged work products publish to their exact live names.
	// stagedRel is the work path relative to <staging>/extend —
	// filepath.Join may carry OS separators, normalized for the journal.
	for _, pub := range []struct {
		rel  string
		work string
	}{
		{"nusashell.db", work.AppDB},
		{"secrets.db", work.SecretsDB},
		{"secrets.key", work.SecretsKey},
	} {
		if pub.work == "" {
			continue
		}
		stagedRel := filepath.ToSlash(pub.work)
		items = append(items, extendItem{
			rel:       pub.rel,
			staged:    filepath.Join(extendDir, filepath.FromSlash(stagedRel)),
			stagedRel: stagedRel,
		})
	}

	// Regular items sort by rel; the displace-only sidecars collected
	// first keep their fixed order ahead of every main file.
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].displaceOnly != items[j].displaceOnly {
			return items[i].displaceOnly
		}
		return items[i].rel < items[j].rel
	})
	return items, nil
}

// extendFiles walks one staged payload root and appends one item per
// regular file — providers/ and agents/ restore per file, not per
// directory.
func (r *applyRun) extendFiles(stagedStorage, root string, cat valueobject.BackupCategory, items *[]extendItem) error {
	var walk func(dir, rel string) error
	walk = func(dir, rel string) error {
		names, err := r.fs.ReadDir(dir)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		sort.Strings(names)
		for _, name := range names {
			p := filepath.Join(dir, name)
			info, err := r.fs.Lstat(p)
			if err != nil {
				return err
			}
			childRel := rel + "/" + name
			if info.IsDir() {
				if err := walk(p, childRel); err != nil {
					return err
				}
				continue
			}
			*items = append(*items, extendItem{
				rel:       childRel,
				staged:    p,
				stagedRel: "storage/" + childRel,
				cat:       cat,
			})
		}
		return nil
	}
	return walk(filepath.Join(stagedStorage, root), root)
}

// freeLogDir picks logs/restored-<UTC ts> — or the first free
// restored-<ts>-<n> — that nothing live holds, so a fresh log tree
// never displaces one that happens to share the timestamp.
func (r *applyRun) freeLogDir() (string, error) {
	ts := r.d.Now().UTC().Format("20060102T150405Z")
	base := "logs/restored-" + ts
	for i := 0; ; i++ {
		rel := base
		if i > 0 {
			rel = fmt.Sprintf("%s-%d", base, i)
		}
		exists, err := lexists(r.fs, filepath.Join(r.d.StorageDir, filepath.FromSlash(rel)))
		if err != nil {
			return "", err
		}
		if !exists {
			return rel, nil
		}
		if i >= 100 {
			return "", fmt.Errorf("no free restored-logs name under %s", base)
		}
	}
}

// prepareExtendConfig builds the merged config candidate when the
// selection carries settings AND the archive staged a config document —
// settings without one leaves the live config untouched. The merge
// preserves the target's storage.dir and server.*, the candidate is
// proven against the strict config contract BEFORE any live item
// moves, and the previous config bytes are saved into staging
// atomically — the mandatory copy recovery restores from, kept until
// the marker commits. The error is sanitized: it never carries a
// document value.
func (r *applyRun) prepareExtendConfig(marker *reporestore.PendingMarker) error {
	r.configWrite = false
	if r.d.ConfigPath == "" || !hasCategory(marker.Categories, valueobject.BackupSettings) {
		return nil
	}
	stagedCfg := filepath.Join(r.staging, reporestore.ExtendName, "input", reporestore.ConfigName)
	exists, err := r.fs.Exists(stagedCfg)
	if err != nil {
		return err
	}
	if !exists {
		return nil
	}
	archiveCfg, err := r.fs.ReadFile(stagedCfg)
	if err != nil {
		return err
	}
	var oldCfg []byte
	if ok, err := r.fs.Exists(r.d.ConfigPath); err != nil {
		return err
	} else if ok {
		if oldCfg, err = r.fs.ReadFile(r.d.ConfigPath); err != nil {
			return err
		}
	}
	merged, err := reporestore.MergeConfig(archiveCfg, oldCfg, r.d.StorageDir)
	if err != nil {
		return err
	}
	if r.d.ValidateConfig == nil {
		return errors.New("restore apply cannot validate the merged config")
	}
	cfg, err := r.d.ValidateConfig(merged)
	if err != nil {
		r.d.Log.Error("restore: merged config failed validation", "error", err)
		return errors.New("the merged configuration is not valid")
	}
	r.mergedConfig = merged
	r.oldConfig = oldCfg
	r.configExisted = oldCfg != nil
	r.configWrite = true
	// The candidate's own browser.dir decides where profile payload
	// may land — remember it for the skip decision.
	r.browserDir = cfg.Browser.Dir
	if oldCfg != nil {
		if err := r.fs.WriteFileAtomic(filepath.Join(r.staging, reporestore.PreviousConfigName), oldCfg); err != nil {
			return err
		}
	}
	return nil
}

// browserProfilesExternal reports whether the effective browser dir —
// the merged candidate's when the config write is pending, the current
// config's otherwise, the default when no config path is wired —
// resolves outside <storage.dir>/browser. Writing profile payload
// there would escape the storage lease, so those items are skipped.
func (r *applyRun) browserProfilesExternal() (bool, error) {
	dir := r.browserDir
	if !r.configWrite {
		dir = ""
		if r.d.ConfigPath != "" && r.d.ValidateConfig != nil {
			if b, err := r.fs.ReadFile(r.d.ConfigPath); err == nil && len(b) > 0 {
				if cfg, err := r.d.ValidateConfig(b); err == nil {
					dir = cfg.Browser.Dir
				}
			}
		}
	}
	resolved := resolveBrowserDir(dir, r.d.StorageDir)
	return filepath.Clean(resolved) != filepath.Clean(filepath.Join(r.d.StorageDir, "browser")), nil
}

// resolveBrowserDir mirrors cmd/nusashell's browserProfileDir — the
// runtime's own resolution — so the skip decision matches where the
// restored install will actually look for profiles: empty keeps the
// storage default, "~" names the owner's home, anything else is used
// as given (a relative dir stays relative and can never prove it sits
// inside the storage root, so it skips).
func resolveBrowserDir(dir, storageDir string) string {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return filepath.Join(storageDir, "browser")
	}
	if dir == "~" || strings.HasPrefix(dir, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			dir = filepath.Join(home, strings.TrimPrefix(strings.TrimPrefix(dir, "~"), "/"))
		}
	}
	return dir
}

// placeExtendItem performs one item's displace/place pair. Every move
// is journaled BEFORE it happens; a room item is renamed and fully
// loaded on its staged copy first so what lands live already carries
// the marker's decided names and a transcript the store can read. A
// displaceOnly item — a replaced database's SQLite sidecar — journals
// and moves the live file into the pre-restore dir and places nothing.
func (r *applyRun) placeExtendItem(ctx context.Context, item extendItem, renames map[string]valueobject.RoomRename) error {
	livePath := filepath.Join(r.d.StorageDir, filepath.FromSlash(item.rel))
	// A symlinked or non-directory ancestor would make the place write
	// outside the storage root — refuse before anything moves.
	if err := r.checkLiveParents(item.rel); err != nil {
		return err
	}
	// The overwritten report needs the live room's names BEFORE the
	// displace rename moves them away.
	var liveName valueobject.RoomName
	if item.isRoom {
		if exists, err := lexists(r.fs, livePath); err != nil {
			return err
		} else if exists {
			liveName, _ = r.roomNamesAt(filepath.Join(livePath, "meta.json"))
		}
		if err := r.prepareExtendRoom(ctx, item, renames); err != nil {
			return err
		}
	}
	liveExists, err := lexists(r.fs, livePath)
	if err != nil {
		return err
	}
	if liveExists {
		if err := reporestore.JournalAppend(r.fs, r.staging, reporestore.JournalOp{
			Op: reporestore.JournalDisplace, Rel: item.rel,
		}); err != nil {
			return err
		}
		prePath := filepath.Join(r.preDir, filepath.FromSlash(item.rel))
		if err := r.checkRealDir(r.preDir); err != nil {
			return err
		}
		if err := r.fs.MkdirAll(filepath.Dir(prePath), 0o700); err != nil {
			return err
		}
		if err := r.fs.Rename(livePath, prePath); err != nil {
			return err
		}
		if item.isRoom {
			r.res.Overwritten = append(r.res.Overwritten, valueobject.ThreadRef{
				ID: item.roomID, Title: liveName.Title, Label: liveName.Label,
			})
		}
	}
	if item.displaceOnly {
		return nil
	}
	if err := reporestore.JournalAppend(r.fs, r.staging, reporestore.JournalOp{
		Op: reporestore.JournalPlace, Rel: item.rel, Staged: item.stagedRel,
	}); err != nil {
		return err
	}
	if err := r.fs.MkdirAll(filepath.Dir(livePath), 0o700); err != nil {
		return err
	}
	return r.fs.Rename(item.staged, livePath)
}

// checkLiveParents proves every existing ancestor of rel under the
// storage root is a real directory — a symlinked parent would redirect
// the place (and the displace's read) outside the root.
func (r *applyRun) checkLiveParents(rel string) error {
	parts := strings.Split(rel, "/")
	cur := r.d.StorageDir
	for _, p := range parts[:len(parts)-1] {
		cur = filepath.Join(cur, filepath.FromSlash(p))
		info, err := r.fs.Lstat(cur)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil // nothing deeper exists yet — MkdirAll makes real dirs
			}
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("restore target %s: parent %s is a symlink", rel, cur)
		}
		if !info.IsDir() {
			return fmt.Errorf("restore target %s: parent %s is not a directory", rel, cur)
		}
	}
	return nil
}

// checkRealDir proves path, when it exists, is a real directory — the
// pre-restore dir must never be a symlink the apply writes through.
func (r *applyRun) checkRealDir(path string) error {
	info, err := r.fs.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("restore path %s is not a real directory", path)
	}
	return nil
}

// lexists reports whether path exists at all — symlinks included, so a
// dangling link still counts as something the apply must not overwrite.
func lexists(fs drepo.RestoreFS, path string) (bool, error) {
	_, err := fs.Lstat(path)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return false, err
}

// prepareExtendRoom applies the marker's naming decision to the staged
// room copy — recording old→new names for the result — then proves the
// room still loads through the conversation repository before it may
// take the live path.
func (r *applyRun) prepareExtendRoom(ctx context.Context, item extendItem, renames map[string]valueobject.RoomRename) error {
	orig, _ := r.roomNamesAt(filepath.Join(item.staged, "meta.json"))
	if rn, ok := renames[item.roomID]; ok {
		if err := repoconversation.RenameRoomFiles(item.staged, rn.Label, rn.Title); err != nil {
			return fmt.Errorf("rename staged room %s: %w", item.roomID, err)
		}
		r.res.Renames = append(r.res.Renames, reporestore.RoomRenameRecord{
			ID: item.roomID, OldLabel: orig.Label, NewLabel: rn.Label,
			OldTitle: orig.Title, NewTitle: rn.Title,
		})
	}
	repo := repoconversation.NewConversationRepository(filepath.Dir(item.staged))
	if _, err := repo.Load(ctx, item.roomID); err != nil {
		return fmt.Errorf("staged room %s does not load: %w", item.roomID, err)
	}
	return nil
}

// roomNamesAt parses one meta.json through the store's own reader.
func (r *applyRun) roomNamesAt(metaPath string) (valueobject.RoomName, error) {
	b, err := r.fs.ReadFile(metaPath)
	if err != nil {
		return valueobject.RoomName{}, err
	}
	return repoconversation.ReadRoomNames(bytes.NewReader(b))
}

// rollbackExtend undoes a failed or interrupted extend apply strictly
// by the journal, in reverse. Each op decides by filesystem facts —
// never by assumption about how far a crashed run got:
//
//   - place: the staged source absent and the live path present means
//     the placed bytes still sit live — rename them back to the exact
//     staged path. A staged source that is present means the place
//     never ran or was already undone, so live is not ours to touch.
//   - displace: the parked original moves back only when it exists AND
//     live is absent — an ambiguous pair is left for the owner, never
//     overwritten.
//
// A journal that cannot be read, or an undo that cannot complete,
// preserves staging and pending.json so the next boot retries; a torn
// final line is dropped by JournalRead because its op never ran.
func (r *applyRun) rollbackExtend(cause error) Outcome {
	fs := r.fs
	rolledBack := true
	ops, err := reporestore.JournalRead(fs, r.staging)
	if err != nil {
		rolledBack = false
		r.d.Log.Error("restore rollback: cannot read journal; keeping staging for retry", "error", err)
	}
	for i := len(ops) - 1; i >= 0; i-- {
		if !r.undoExtendOp(ops[i]) {
			rolledBack = false
			break
		}
	}

	// Config: the marker's flag — recorded before the overwrite — says
	// the live config may carry merged bytes. Restore the staging copy
	// of the previous document, or remove the file when none existed.
	// The attempt runs even when the journal undo failed — the config
	// is independent of the item facts — and a restore that cannot
	// complete keeps marker and staging so the next boot retries; the
	// operation is idempotent.
	if r.marker != nil && r.marker.ConfigWritePending && r.d.ConfigPath != "" {
		prevPath := filepath.Join(r.staging, reporestore.PreviousConfigName)
		if r.marker.ConfigExisted {
			b, err := fs.ReadFile(prevPath)
			if err != nil {
				rolledBack = false
				r.d.Log.Error("restore rollback: cannot read saved config copy", "error", err)
			} else if err := fs.WriteFileAtomic(r.d.ConfigPath, b); err != nil {
				rolledBack = false
				r.d.Log.Error("restore rollback: cannot restore config", "error", err)
			}
		} else if err := fs.RemoveAll(r.d.ConfigPath); err != nil {
			rolledBack = false
			r.d.Log.Error("restore rollback: cannot remove written config", "error", err)
		}
	}

	r.finishExtendPreDir()
	r.res.State = reporestore.ResultFailed
	r.res.RolledBack = rolledBack
	r.res.Error = cause.Error()
	r.res.At = r.d.Now()
	r.res.Login = "kept"
	r.res.Threads.After = r.countRooms()
	if ok, _ := fs.Exists(r.d.StorageDir); ok {
		if err := reporestore.WriteResult(r.d.StorageDir, &r.res); err != nil {
			r.d.Log.Error("restore rollback: cannot write result record", "error", err)
		}
	}
	if rolledBack {
		// Commit point: pending.json goes first; the journal may go
		// with the rest of staging only after the marker is gone.
		if err := r.commitStaging(); err != nil {
			r.d.Log.Error("restore rollback: cannot commit staging cleanup; next boot retries", "error", err)
		}
	} else {
		r.d.Log.Error("restore rollback: undo incomplete; journal and marker preserved for the next boot", "error", cause)
	}
	r.d.Log.Error("restore extend rolled back", "error", cause, "rolledBack", rolledBack)
	return Outcome{RolledBack: rolledBack, Result: r.res}
}

// undoExtendOp reverses one journal op by filesystem facts and reports
// whether the op's end state is proven. False means the facts were
// ambiguous or a move failed — the caller stops and preserves the
// journal for a retry.
func (r *applyRun) undoExtendOp(op reporestore.JournalOp) bool {
	fs := r.fs
	rel := filepath.FromSlash(op.Rel)
	live := filepath.Join(r.d.StorageDir, rel)
	switch op.Op {
	case reporestore.JournalPlace:
		// The staged path is <staging>/extend/<staged>.
		staged := filepath.Join(r.staging, reporestore.ExtendName, filepath.FromSlash(op.Staged))
		stagedExists, err := lexists(fs, staged)
		if err != nil {
			r.d.Log.Error("restore rollback: cannot stat staged item", "rel", op.Rel, "error", err)
			return false
		}
		if stagedExists {
			// The place never ran or was already undone — live holds
			// something else (an original restored by the displace
			// undo, or a foreign file). Never touch it.
			return true
		}
		liveExists, err := lexists(fs, live)
		if err != nil {
			r.d.Log.Error("restore rollback: cannot stat live item", "rel", op.Rel, "error", err)
			return false
		}
		if !liveExists {
			return true // nothing live to move back — already undone
		}
		if err := fs.MkdirAll(filepath.Dir(staged), 0o700); err != nil {
			r.d.Log.Error("restore rollback: cannot create staged parent", "rel", op.Rel, "error", err)
			return false
		}
		if err := fs.Rename(live, staged); err != nil {
			r.d.Log.Error("restore rollback: cannot move placed item back to staging", "rel", op.Rel, "error", err)
			return false
		}
		return true
	case reporestore.JournalDisplace:
		if r.preDir == "" {
			// A displace can only exist after the mark recorded the
			// pre-restore dir — without it there is nowhere a parked
			// original could legitimately be, and a relative join must
			// never be stat'ed or renamed through.
			return true
		}
		pre := filepath.Join(r.preDir, rel)
		parked, err := lexists(fs, pre)
		if err != nil {
			r.d.Log.Error("restore rollback: cannot stat displaced item", "rel", op.Rel, "error", err)
			return false
		}
		if !parked {
			return true // already moved back — idempotent
		}
		liveExists, err := lexists(fs, live)
		if err != nil {
			r.d.Log.Error("restore rollback: cannot stat live item", "rel", op.Rel, "error", err)
			return false
		}
		if liveExists {
			// Both copies exist: live may hold the placed archive item
			// (its place-undo failed) or the original already restored.
			// Never overwrite — leave both and report incomplete.
			r.d.Log.Error("restore rollback: displaced original and live path both exist; leaving both", "rel", op.Rel)
			return false
		}
		if err := fs.MkdirAll(filepath.Dir(live), 0o700); err != nil {
			r.d.Log.Error("restore rollback: cannot create parent for displaced item", "rel", op.Rel, "error", err)
			return false
		}
		if err := fs.Rename(pre, live); err != nil {
			r.d.Log.Error("restore rollback: cannot move displaced item back", "rel", op.Rel, "error", err)
			return false
		}
		return true
	}
	return false
}

// finishExtendPreDir keeps the pre-restore dir whenever it holds
// anything — displaced originals, or even the empty directory skeleton
// a completed rollback leaves: emptiness is never decided through a
// recursive scan that errors could falsify, so any entry means keep.
// Only a missing or truly empty dir is removed, unreported.
func (r *applyRun) finishExtendPreDir() {
	if r.preDir == "" {
		return
	}
	names, err := r.fs.ReadDir(r.preDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return
		}
		// Cannot prove it is empty — keep it and report the path.
		r.d.Log.Error("restore: cannot inspect pre-restore dir; keeping it", "dir", r.preDir, "error", err)
		r.res.PreRestorePath = r.preDir
		return
	}
	if len(names) > 0 {
		r.res.PreRestorePath = r.preDir
		return
	}
	if err := r.fs.RemoveAll(r.preDir); err != nil {
		r.d.Log.Error("restore: cannot remove empty pre-restore dir", "dir", r.preDir, "error", err)
	}
}
