package repobackup

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"

	_ "modernc.org/sqlite"
)

// SourceConfig wires the storage layout the backup source reads. Rooms is
// the conversation store's snapshot port; the rest are paths the caller
// resolved (storage.dir and the config file, which lives outside it).
type SourceConfig struct {
	StorageDir string
	ConfigPath string
	// BrowserDir is the browser profiles root — config.Browser.Dir
	// resolved by the caller. Empty means <StorageDir>/browser.
	BrowserDir string
	Rooms      drepo.RoomSnapshotter
	// Domains reads the DB-backed categories for partial backups. Nil
	// means a partial selection needing a domain document errors in
	// Units; whole backups never touch it.
	Domains *DomainSources
}

// Source is the BackupSource adapter: it knows where every category's
// bytes live under storage.dir and turns a category selection into
// BackupUnits the use case snapshots one at a time.
type Source struct {
	storageDir string
	configPath string
	browserDir string
	rooms      drepo.RoomSnapshotter
	domains    *DomainSources
}

// NewSource returns the backup source for the given storage layout.
func NewSource(cfg SourceConfig) *Source {
	return &Source{
		storageDir: cfg.StorageDir, configPath: cfg.ConfigPath,
		browserDir: cfg.BrowserDir, rooms: cfg.Rooms, domains: cfg.Domains,
	}
}

var _ drepo.BackupSource = (*Source)(nil)

// Units lists what a backup of sel holds, in category order and, inside
// chats, in RoomIDs order. whole adds the application database under
// settings — the only place a whole multi-domain database may be copied;
// a partial selection instead exports the DB-backed domains as JSON
// documents under domains/.
// Missing optional files and directories produce no unit, never an error.
func (s *Source) Units(ctx context.Context, sel drepo.BackupSelection) ([]drepo.BackupUnit, error) {
	want := make(map[valueobject.BackupCategory]bool, len(sel.Categories))
	for _, c := range sel.Categories {
		if _, ok := valueobject.ParseBackupCategory(string(c)); ok {
			want[c] = true
		}
	}
	var units []drepo.BackupUnit
	for _, cat := range valueobject.AllBackupCategories {
		if !want[cat] {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var (
			us  []drepo.BackupUnit
			err error
		)
		switch cat {
		case valueobject.BackupSettings:
			us, err = s.settingsUnits(sel)
		case valueobject.BackupChats:
			us, err = s.chatUnits(ctx)
		case valueobject.BackupMemory:
			// Whole backups carry memories inside nusashell.db; a
			// partial one exports the domain document instead.
			if !sel.Whole {
				us, err = s.domainUnits(sel, cat)
			}
		case valueobject.BackupUploads:
			us, err = s.pairUnits(cat, "uploads", "picks")
		case valueobject.BackupCredentials:
			us, err = s.credentialUnits()
		case valueobject.BackupLogs:
			us, err = s.pairUnits(cat, "logs", "recordings")
		}
		if err != nil {
			return nil, err
		}
		units = append(units, us...)
	}
	return units, nil
}

// settingsUnits lists config.json (outside storage.dir), the providers
// and agents document trees, and — only for a whole backup — the
// application database. A partial selection adds the four DB-backed
// domain documents instead.
func (s *Source) settingsUnits(sel drepo.BackupSelection) ([]drepo.BackupUnit, error) {
	var us []drepo.BackupUnit
	if s.configPath != "" {
		if u, ok, err := s.fileUnit(s.configPath, "config", "config.json", valueobject.BackupSettings); err != nil {
			return nil, err
		} else if ok {
			us = append(us, u)
		}
	}
	for _, name := range []string{"providers", "agents"} {
		u, ok, err := s.treeUnit(name, valueobject.BackupSettings)
		if err != nil {
			return nil, err
		}
		if ok {
			us = append(us, u)
		}
	}
	if sel.Whole {
		u, ok, err := s.dbUnit("nusashell.db", valueobject.BackupSettings)
		if err != nil {
			return nil, err
		}
		if ok {
			us = append(us, u)
		}
	} else {
		docs, err := s.domainUnits(sel, valueobject.BackupSettings)
		if err != nil {
			return nil, err
		}
		us = append(us, docs...)
	}
	return us, nil
}

// chatUnits lists one unit per room the conversation store holds.
func (s *Source) chatUnits(ctx context.Context) ([]drepo.BackupUnit, error) {
	if s.rooms == nil {
		return nil, errors.New("backup source: conversation snapshotter is not configured")
	}
	ids, err := s.rooms.RoomIDs(ctx)
	if err != nil {
		return nil, err
	}
	var us []drepo.BackupUnit
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		dir := filepath.Join(s.storageDir, "conversations", id)
		info, err := os.Lstat(dir)
		switch {
		case errors.Is(err, os.ErrNotExist), err == nil && !info.IsDir():
			continue // deleted between RoomIDs and here, or not a real dir
		case err != nil:
			return nil, err
		}
		size, err := repoconversation.RoomContentSize(dir)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, err
		}
		us = append(us, drepo.BackupUnit{
			ID: "room:" + id, Label: "conversation " + id,
			Category: valueobject.BackupChats, Size: size,
		})
	}
	return us, nil
}

// pairUnits lists two same-shaped directory trees under one category.
func (s *Source) pairUnits(cat valueobject.BackupCategory, names ...string) ([]drepo.BackupUnit, error) {
	var us []drepo.BackupUnit
	for _, name := range names {
		u, ok, err := s.treeUnit(name, cat)
		if err != nil {
			return nil, err
		}
		if ok {
			us = append(us, u)
		}
	}
	return us, nil
}

// credentialUnits lists the secret stores, the optional WhatsApp
// database, and the browser profile tree with its cache and socket
// debris filtered out.
func (s *Source) credentialUnits() ([]drepo.BackupUnit, error) {
	var us []drepo.BackupUnit
	u, ok, err := s.dbUnit("secrets.db", valueobject.BackupCredentials)
	if err != nil {
		return nil, err
	}
	if ok {
		us = append(us, u)
	}
	u, ok, err = s.fileUnit(filepath.Join(s.storageDir, "secrets.key"), "file:secrets.key", "secrets.key", valueobject.BackupCredentials)
	if err != nil {
		return nil, err
	}
	if ok {
		us = append(us, u)
	}
	u, ok, err = s.dbUnit("whatsapp.db", valueobject.BackupCredentials)
	if err != nil {
		return nil, err
	}
	if ok {
		us = append(us, u)
	}
	u, ok, err = s.treeUnit("browser", valueobject.BackupCredentials)
	if err != nil {
		return nil, err
	}
	if ok {
		us = append(us, u)
	}
	return us, nil
}

// fileUnit sizes one plain file. path is the absolute source; id and
// label name the unit. A missing or non-regular file yields no unit.
func (s *Source) fileUnit(path, id, label string, cat valueobject.BackupCategory) (drepo.BackupUnit, bool, error) {
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return drepo.BackupUnit{}, false, nil
		}
		return drepo.BackupUnit{}, false, err
	}
	if !info.Mode().IsRegular() {
		return drepo.BackupUnit{}, false, nil
	}
	return drepo.BackupUnit{ID: id, Label: label, Category: cat, Size: info.Size()}, true, nil
}

// treeRoot resolves the filesystem root a tree unit reads. The browser
// unit alone may live outside storage.dir (config.Browser.Dir); every
// other tree stays under it.
func (s *Source) treeRoot(name string) string {
	if name == "browser" && s.browserDir != "" {
		return s.browserDir
	}
	return filepath.Join(s.storageDir, name)
}

// treeUnit sizes one directory tree. The browser tree is walked with
// its cache/socket skip rules so the estimate matches what Snapshot
// will add.
func (s *Source) treeUnit(name string, cat valueobject.BackupCategory) (drepo.BackupUnit, bool, error) {
	root := s.treeRoot(name)
	info, err := os.Lstat(root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return drepo.BackupUnit{}, false, nil
		}
		return drepo.BackupUnit{}, false, err
	}
	if !info.IsDir() {
		return drepo.BackupUnit{}, false, nil
	}
	browser := name == "browser"
	var size int64
	err = walkBackupTree(root, browser, func(_ string, fi fs.FileInfo) error {
		size += fi.Size()
		return nil
	})
	if err != nil {
		return drepo.BackupUnit{}, false, err
	}
	return drepo.BackupUnit{ID: "tree:" + name, Label: name, Category: cat, Size: size}, true, nil
}

// dbUnit sizes one SQLite database under storage.dir: the live file plus
// its WAL sidecar when present, which is what a consistent snapshot
// roughly covers.
func (s *Source) dbUnit(name string, cat valueobject.BackupCategory) (drepo.BackupUnit, bool, error) {
	path := filepath.Join(s.storageDir, name)
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return drepo.BackupUnit{}, false, nil
		}
		return drepo.BackupUnit{}, false, err
	}
	if !info.Mode().IsRegular() {
		return drepo.BackupUnit{}, false, nil
	}
	size := info.Size()
	if wal, err := os.Lstat(path + "-wal"); err == nil && wal.Mode().IsRegular() {
		size += wal.Size()
	}
	return drepo.BackupUnit{ID: "db:" + name, Label: name, Category: cat, Size: size}, true, nil
}

// Snapshot materializes one unit and streams its entries through add.
// Working copies (room snapshots, database VACUUM INTO results) live in a
// private temp dir removed before Snapshot returns — on success, on add
// failure, and on ctx cancel.
func (s *Source) Snapshot(ctx context.Context, u drepo.BackupUnit, add func(category valueobject.BackupCategory, name string, r io.Reader) error) (drepo.BackupUnitInfo, error) {
	var info drepo.BackupUnitInfo
	switch {
	case u.ID == "config":
		return info, s.snapshotFile(ctx, s.configPath, u, "config.json", add)
	case strings.HasPrefix(u.ID, "file:"):
		name, ok := cleanUnitName(strings.TrimPrefix(u.ID, "file:"))
		if !ok {
			return info, fmt.Errorf("backup source: malformed unit %q", u.ID)
		}
		return info, s.snapshotFile(ctx, filepath.Join(s.storageDir, name), u, "storage/"+name, add)
	case strings.HasPrefix(u.ID, "tree:"):
		return info, s.snapshotTree(ctx, u, add)
	case strings.HasPrefix(u.ID, "db:"):
		return s.snapshotDB(ctx, u, add, &info)
	case strings.HasPrefix(u.ID, "room:"):
		return info, s.snapshotRoom(ctx, u, add)
	case strings.HasPrefix(u.ID, "domain:"):
		return info, s.snapshotDomain(ctx, u, add)
	default:
		return info, fmt.Errorf("backup source: unknown unit %q", u.ID)
	}
}

// cleanUnitName reports whether a unit's path suffix is a single plain
// name — no separators, no dot segments — so a hand-built unit cannot
// point Snapshot outside storage.dir.
func cleanUnitName(s string) (string, bool) {
	if s == "" || s == "." || s == ".." || strings.ContainsAny(s, `/\`) {
		return "", false
	}
	return s, true
}

// snapshotFile streams one plain file as a single zip entry.
func (s *Source) snapshotFile(ctx context.Context, path string, u drepo.BackupUnit, entry string, add func(valueobject.BackupCategory, string, io.Reader) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%w: %s", drepo.ErrBackupUnitGone, u.ID)
		}
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%w: %s", drepo.ErrBackupUnitGone, u.ID)
	}
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%w: %s", drepo.ErrBackupUnitGone, u.ID)
		}
		return err
	}
	defer f.Close()
	return add(u.Category, entry, f)
}

// snapshotTree streams every kept regular file under a storage.dir tree.
// Entry names are storage/<tree>/<relative path>; names that cannot be a
// valid zip entry are skipped, and files vanishing mid-walk are skipped.
func (s *Source) snapshotTree(ctx context.Context, u drepo.BackupUnit, add func(valueobject.BackupCategory, string, io.Reader) error) error {
	name, ok := cleanUnitName(strings.TrimPrefix(u.ID, "tree:"))
	if !ok {
		return fmt.Errorf("backup source: malformed unit %q", u.ID)
	}
	root := s.treeRoot(name)
	info, err := os.Lstat(root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%w: %s", drepo.ErrBackupUnitGone, u.ID)
		}
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%w: %s", drepo.ErrBackupUnitGone, u.ID)
	}
	browser := name == "browser"
	return walkBackupTree(root, browser, func(rel string, _ fs.FileInfo) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		entry := "storage/" + name + "/" + rel
		if !valueobject.ValidBackupEntryName(entry) {
			return nil
		}
		f, err := os.Open(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		defer f.Close()
		return add(u.Category, entry, f)
	})
}

// snapshotDB copies a SQLite database through VACUUM INTO into a private
// working dir, streams the copy as storage/<name>, and — for the
// application database only — learns from the copy whether it holds an
// owner row. The password hash itself is never read.
func (s *Source) snapshotDB(ctx context.Context, u drepo.BackupUnit, add func(valueobject.BackupCategory, string, io.Reader) error, info *drepo.BackupUnitInfo) (drepo.BackupUnitInfo, error) {
	name, ok := cleanUnitName(strings.TrimPrefix(u.ID, "db:"))
	if !ok {
		return *info, fmt.Errorf("backup source: malformed unit %q", u.ID)
	}
	work, err := os.MkdirTemp("", "nusashell-backup-*")
	if err != nil {
		return *info, err
	}
	defer os.RemoveAll(work)
	copyPath := filepath.Join(work, name)
	if err := SnapshotDB(ctx, filepath.Join(s.storageDir, name), copyPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return *info, fmt.Errorf("%w: %s", drepo.ErrBackupUnitGone, u.ID)
		}
		return *info, err
	}
	if name == "nusashell.db" {
		has, err := snapshotHasOwner(ctx, copyPath)
		if err != nil {
			return *info, err
		}
		info.HasOwnerPassword = has
	}
	f, err := os.Open(copyPath)
	if err != nil {
		return *info, err
	}
	defer f.Close()
	if err := add(u.Category, "storage/"+name, f); err != nil {
		return *info, err
	}
	return *info, nil
}

// snapshotHasOwner reports whether the database file at path holds an
// owner row. It opens its own connection — the snapshot copy, never the
// live database.
func snapshotHasOwner(ctx context.Context, path string) (bool, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return false, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, `PRAGMA busy_timeout = 5000`); err != nil {
		return false, err
	}
	var has bool
	if err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM owner)`).Scan(&has); err != nil {
		return false, err
	}
	return has, nil
}

// snapshotRoom copies one room through the store's own locked snapshot,
// then streams every copied file as storage/conversations/<id>/<path>.
func (s *Source) snapshotRoom(ctx context.Context, u drepo.BackupUnit, add func(valueobject.BackupCategory, string, io.Reader) error) error {
	if s.rooms == nil {
		return errors.New("backup source: conversation snapshotter is not configured")
	}
	id := strings.TrimPrefix(u.ID, "room:")
	work, err := os.MkdirTemp("", "nusashell-backup-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	dst := filepath.Join(work, "room")
	if err := s.rooms.SnapshotRoom(ctx, id, dst); err != nil {
		if errors.Is(err, drepo.ErrRoomGone) {
			return fmt.Errorf("%w: %s", drepo.ErrBackupUnitGone, u.ID)
		}
		return err
	}
	return filepath.WalkDir(dst, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(dst, path)
		if err != nil {
			return err
		}
		entry := "storage/conversations/" + id + "/" + filepath.ToSlash(rel)
		if !valueobject.ValidBackupEntryName(entry) {
			return nil
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		return add(u.Category, entry, f)
	})
}

// MigrationNumber reads the live application database's schema version on
// its own connection — the same approach SnapshotDB takes, so the app's
// pooled handle is never touched.
func (s *Source) MigrationNumber(ctx context.Context) (int, error) {
	path := filepath.Join(s.storageDir, "nusashell.db")
	if _, err := os.Stat(path); err != nil {
		return 0, fmt.Errorf("migration number: %w", err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return 0, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, `PRAGMA busy_timeout = 5000`); err != nil {
		return 0, err
	}
	var version int
	if err := db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		return 0, err
	}
	return version, nil
}

// walkBackupTree visits every regular file under root the backup keeps,
// calling fn with the file's slash-separated path relative to root. A
// file that vanishes mid-walk is skipped. When browser is true the walk
// applies the browser profile's skip rules: regenerable cache directories
// and runtime socket files are not backup content.
func walkBackupTree(root string, browser bool, fn func(rel string, info fs.FileInfo) error) error {
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if browser {
			if d.IsDir() {
				if rel != "." && browserSkipDir(d.Name(), filepath.Base(filepath.Dir(path))) {
					return filepath.SkipDir
				}
				return nil
			}
			if browserSkipFile(d.Name()) {
				return nil
			}
		} else if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return nil // symlinks and special files are never followed
		}
		info, err := d.Info()
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		return fn(filepath.ToSlash(rel), info)
	})
}

// browserSkipDir reports whether a directory inside a browser profile is
// regenerable cache content a backup does not keep. CacheStorage counts
// only under Service Worker — the name alone is not proof of cache.
func browserSkipDir(name, parent string) bool {
	switch name {
	case "Cache", "Code Cache", "GPUCache", "DawnCache", "DawnGraphiteCache",
		"DawnWebGPUCache", "GPUPersistentCache", "GrShaderCache",
		"GraphiteDawnCache", "ShaderCache", "component_crx_cache",
		"extensions_crx_cache", "AutofillAiModelCache",
		"optimization_guide_hint_cache_store":
		return true
	case "CacheStorage":
		return parent == "Service Worker"
	}
	return false
}

// browserSkipFile reports whether a file inside a browser profile is
// runtime state, not content: the singleton sockets/locks Chrome keeps
// per profile, the leveldb LOCK, and temp files.
func browserSkipFile(name string) bool {
	switch name {
	case "SingletonLock", "SingletonSocket", "SingletonCookie", "LOCK":
		return true
	}
	return strings.HasSuffix(name, ".tmp")
}
