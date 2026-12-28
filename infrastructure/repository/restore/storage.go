package reporestore

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/repository/filemigration"
)

// Storage is the storage side of one boot-time restore: the staging area
// with its marker, trees, saved config and journal, the result record,
// and the application databases. It keeps every layout name and encoding
// to itself; the use case decides the order of steps, and moves files
// through the RestoreFS it was given.
type Storage struct {
	storageDir string
	fs         drepo.RestoreFS
	open       func(ctx context.Context, path string) (*sql.DB, error)
	auth       func(*sql.DB) drepo.Auth
	steps      []filemigration.Step
}

var _ drepo.RestoreStorage = (*Storage)(nil)

// NewStorage wires the restore storage for one install: storageDir is the
// live storage root, fs its file mechanics, open opens (and forward
// migrates) an application database, auth builds the login port on an
// opened database, and steps are the file migrations serve runs, which an
// extend applies to the rooms it takes from an older backup. fs defaults to
// the OS filesystem when nil.
func NewStorage(storageDir string, fs drepo.RestoreFS, open func(ctx context.Context, path string) (*sql.DB, error), auth func(*sql.DB) drepo.Auth, steps []filemigration.Step) *Storage {
	if fs == nil {
		fs = OSFS{}
	}
	return &Storage{storageDir: storageDir, fs: fs, open: open, auth: auth, steps: steps}
}

// staging is the restore staging area beside the live storage root.
func (s *Storage) staging() string { return Dir(s.storageDir) }

// Marker reads pending.json through the same reader intake and the boot
// hook use.
func (s *Storage) Marker() (*valueobject.RestoreMarker, error) {
	return ReadPending(s.storageDir)
}

// SaveMarker replaces pending.json atomically.
func (s *Storage) SaveMarker(m *valueobject.RestoreMarker) error {
	return WritePending(s.staging(), m)
}

// Commit removes pending.json — the apply's commit point — then the rest
// of the staging area best-effort. The marker must outlive every other
// staging file: it is what a not-yet-committed apply still needs at the
// next boot, so nothing under staging may go first. A staging area that
// survives the removal is reported as leftover and is not an error — the
// restore is decided all the same.
func (s *Storage) Commit() (error, error) {
	dir := s.staging()
	if err := s.fs.RemoveAll(PendingPath(dir)); err != nil {
		return nil, err
	}
	if err := s.fs.RemoveAll(dir); err != nil {
		return err, nil
	}
	return nil, nil
}

// SaveResult writes restore-result.json into the live storage root.
func (s *Storage) SaveResult(r *valueobject.RestoreResult) error {
	return WriteResult(s.storageDir, r)
}

// PreRestoreDir names the sibling folder the live storage root is parked
// in before the staged tree takes its place.
func (s *Storage) PreRestoreDir(at time.Time) string {
	return PreRestoreDirName(s.storageDir, at)
}

// ReplaceTree is the extracted storage tree a replace restore swaps in.
func (s *Storage) ReplaceTree() string {
	return filepath.Join(s.staging(), StagingRootName)
}

// ReplaceConfig is the archive's config document a replace restore merges.
func (s *Storage) ReplaceConfig() string {
	return filepath.Join(s.staging(), ConfigName)
}

// ExtendTree is the staged payload tree an extend restore publishes from.
func (s *Storage) ExtendTree() string {
	return filepath.Join(s.staging(), ExtendName, "storage")
}

// ExtendConfig is the archive's config document an extend restore merges.
func (s *Storage) ExtendConfig() string {
	return filepath.Join(s.staging(), ExtendName, "input", ConfigName)
}

// ExtendItem locates one staged item by the name the journal records —
// "storage/…" for payload, "work/…" for a prepared database.
func (s *Storage) ExtendItem(name string) string {
	return filepath.Join(s.staging(), ExtendName, filepath.FromSlash(name))
}

// SavePreviousConfig keeps the config document this restore replaces, in
// the staging area the marker owns.
func (s *Storage) SavePreviousConfig(doc []byte) error {
	return s.fs.WriteFileAtomic(filepath.Join(s.staging(), valueobject.PreviousConfigName), doc)
}

// PreviousConfig reads the saved copy back.
func (s *Storage) PreviousConfig() ([]byte, error) {
	return s.fs.ReadFile(filepath.Join(s.staging(), valueobject.PreviousConfigName))
}

// MergeConfig is the archive's config document with this install's
// storage folder and server settings.
func (s *Storage) MergeConfig(archive, current []byte) ([]byte, error) {
	return MergeConfig(archive, current, s.storageDir)
}

// AppendJournal records one move durably before it runs.
func (s *Storage) AppendJournal(op valueobject.RestoreJournalOp) error {
	return JournalAppend(s.fs, s.staging(), op)
}

// Journal reads the recorded moves in order.
func (s *Storage) Journal() ([]valueobject.RestoreJournalOp, error) {
	return JournalRead(s.fs, s.staging())
}

// CurrentLogin reads who can sign in to the current install: no database
// answers an empty login, an unreadable owner state reads as "no owner",
// and a session list or close failure is an error. The database is
// closed in every path.
func (s *Storage) CurrentLogin(ctx context.Context) (valueobject.RestoreLogin, error) {
	var out valueobject.RestoreLogin
	dbPath := filepath.Join(s.storageDir, "nusashell.db")
	if ok, err := s.fs.Exists(dbPath); err != nil {
		return out, err
	} else if !ok {
		return out, nil
	}
	db, err := s.open(ctx, dbPath)
	if err != nil {
		return out, fmt.Errorf("cannot open current nusashell.db: %w", err)
	}
	auth := s.auth(db)
	if hash, err := auth.OwnerPasswordHash(ctx); err == nil {
		out.HasOwner = true
		out.PasswordHash = hash
		if gen, err := auth.OwnerPasswordGenerated(ctx); err == nil {
			out.Generated = gen
		}
	}
	sessions, err := auth.Sessions(ctx)
	if err != nil {
		db.Close()
		return valueobject.RestoreLogin{}, fmt.Errorf("cannot list current sessions: %w", err)
	}
	out.Sessions = sessions
	if err := db.Close(); err != nil {
		return valueobject.RestoreLogin{}, fmt.Errorf("cannot close current nusashell.db: %w", err)
	}
	return out, nil
}

// RestoredLogin opens the restored database — forward migration runs
// here exactly as on a normal boot — and answers its login port; the
// caller closes it.
func (s *Storage) RestoredLogin(ctx context.Context) (drepo.RestoredLogin, error) {
	db, err := s.open(ctx, filepath.Join(s.storageDir, "nusashell.db"))
	if err != nil {
		return nil, fmt.Errorf("cannot open restored nusashell.db: %w", err)
	}
	return &restoredLogin{Auth: s.auth(db), db: db}, nil
}

// restoredLogin is an opened restored database: the login port on it and
// the handle the caller closes.
type restoredLogin struct {
	drepo.Auth
	db *sql.DB
}

func (l *restoredLogin) Close() error { return l.db.Close() }

// PrepareExtend brings the staged files to the current format and builds the
// merged databases of an extend restore, all under staging. The live files are
// only read. The live ledger already names every step, so a file from an older
// backup is converted here or never.
func (s *Storage) PrepareExtend(ctx context.Context, sel valueobject.RestoreSelection) (valueobject.RestoreWork, error) {
	extend := filepath.Join(s.staging(), ExtendName)
	if err := filemigration.Convert(ctx, filepath.Join(extend, "storage"), filepath.Join(extend, "file-migrations"), s.steps); err != nil {
		return valueobject.RestoreWork{}, err
	}
	return PrepareExtendWork(ctx, ExtendWorkInput{
		StorageDir: s.storageDir,
		StagingDir: s.staging(),
		Selection:  sel,
		OpenAppDB:  s.open,
		Auth:       s.auth,
	})
}
