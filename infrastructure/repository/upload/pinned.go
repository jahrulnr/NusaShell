package repoupload

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

var _ drepo.PinnedUploadReader = (*Store)(nil)
var _ drepo.UploadPreviewReader = (*Store)(nil)

// errEntrySwapped reports that a verified directory or entry was replaced
// between its Lstat and the open built on it; ReadPinnedUpload answers it
// as the same not-found every other rejection gets.
var errEntrySwapped = errors.New("upload entry was replaced during open")

// pinnedUploadLimit bounds the payload ReadPinnedUpload will read and
// return; owner attachments are far smaller, so anything past it is not
// one.
const pinnedUploadLimit = 25 << 20

// ReadPinnedUpload returns the exact bytes the attachment pins by
// sha256 — the read a channel turn's file tools get for an upload the
// room's own history recorded. The caller has already established the
// attachment belongs to the room; the read establishes only the
// stored upload's identity: the URI must be the store's canonical
// file:// form for root/u_ID/<stored file> with exactly two components
// below the root, the pin must be a valid sha256 matching both the
// stored metadata pin and the digest of the bytes returned, and the id
// directory, meta.json, and payload must each be real non-symlink
// entries inside the root. The confined mechanics live in
// readStoredUpload, which ReadPreviewUpload shares without the
// attachment checks.
//
// os.Root is the confinement, not atomic no-follow: it resolves a
// symlink only while the target stays inside the root and refuses
// outside escapes at every component, so it permits in-root links. The
// no-symlink contract is therefore enforced in steps — Lstat rejects
// links it can see, openPinnedEntry opens each file without following a
// leaf link or blocking on a FIFO where the platform has the primitive
// (Unix: O_NOFOLLOW|O_NONBLOCK on a verified dirfd; elsewhere the plain
// os.Root open, with no atomic no-follow claimed), os.SameFile compares
// each opened handle's Stat against the FileInfo observed just before
// the open, and the sha256 pin binds whatever bytes come back, so an
// inode whose contents changed after the checks fails the digest rather
// than returning wrong data.
//
// Every rejection answers the same not-found: which check failed is not
// the caller's business, and a distinguishable answer would map the
// store's contents. No bytes are returned on error.
func (s *Store) ReadPinnedUpload(ctx context.Context, attachment valueobject.Attachment) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	notFound := func() error {
		return apperror.NewNotFoundError("pinned upload", nil)
	}
	pin := attachment.SHA256()
	if !validSHA256Pin(pin) {
		return nil, notFound()
	}
	rawPath, ok := strings.CutPrefix(attachment.URI(), "file://")
	if !ok {
		return nil, notFound()
	}
	rel, err := filepath.Rel(s.root, filepath.Clean(rawPath))
	if err != nil {
		return nil, notFound()
	}
	parts := strings.Split(rel, string(filepath.Separator))
	if len(parts) != 2 {
		return nil, notFound()
	}
	id := parts[0]
	if valueobject.ValidID(id) != nil || !strings.HasPrefix(id, "u_") {
		return nil, notFound()
	}
	data, _, err := s.readStoredUpload(ctx, id, &attachment, "pinned upload")
	if err != nil {
		return nil, err
	}
	return data, nil
}

// ReadPreviewUpload returns one stored upload's verified bytes and its
// recorded name and media type — the owner-facing preview read. It takes
// only the upload id, never a path, and shares the pinned read's
// confined open: a valid u_ id, non-symlink regular meta.json and
// payload, the 25 MiB bound, the root-relative no-follow opens, and the
// payload digest against the stored metadata pin. Every rejection is the
// same not-found and returns no bytes.
func (s *Store) ReadPreviewUpload(ctx context.Context, id string) ([]byte, string, string, error) {
	data, m, err := s.readStoredUpload(ctx, id, nil, "upload")
	if err != nil {
		return nil, "", "", err
	}
	return data, m.Name, m.MediaType, nil
}

// readStoredUpload is the confined read ReadPinnedUpload and
// ReadPreviewUpload share: it opens the id's directory through os.Root
// with the no-follow/nonblocking entry opens, decodes meta.json under
// the size bound, and returns the payload only when its digest matches
// the stored pin. att, when set, adds the room-attachment checks — the
// canonical file:// URI and the attachment's pin against the stored
// one. noun names the not-found entity each caller reports.
func (s *Store) readStoredUpload(ctx context.Context, id string, att *valueobject.Attachment, noun string) ([]byte, meta, error) {
	notFound := func() error {
		return apperror.NewNotFoundError(noun, nil)
	}
	if err := ctx.Err(); err != nil {
		return nil, meta{}, err
	}
	if valueobject.ValidID(id) != nil || !strings.HasPrefix(id, "u_") {
		return nil, meta{}, notFound()
	}

	root, err := os.OpenRoot(s.root)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, meta{}, notFound()
		}
		return nil, meta{}, err
	}
	defer root.Close()

	info, err := root.Lstat(id)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, meta{}, notFound()
		}
		return nil, meta{}, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, meta{}, notFound()
	}
	dirRoot, err := root.OpenRoot(id)
	if err != nil {
		return nil, meta{}, err
	}
	defer dirRoot.Close()
	// The id could have been swapped for an in-root link between the
	// Lstat and OpenRoot; the opened root's own stat must be the same
	// directory that was observed.
	dinfo, err := dirRoot.Stat(".")
	if err != nil {
		return nil, meta{}, err
	}
	if !os.SameFile(info, dinfo) {
		return nil, meta{}, notFound()
	}

	minfo, err := dirRoot.Lstat("meta.json")
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, meta{}, notFound()
		}
		return nil, meta{}, err
	}
	if !minfo.Mode().IsRegular() || minfo.Mode()&os.ModeSymlink != 0 {
		return nil, meta{}, notFound()
	}
	metaFile, err := openPinnedEntry(dirRoot, "meta.json", info)
	if err != nil {
		if errors.Is(err, errEntrySwapped) {
			return nil, meta{}, notFound()
		}
		return nil, meta{}, err
	}
	openedMeta, err := metaFile.Stat()
	if err != nil {
		_ = metaFile.Close()
		return nil, meta{}, err
	}
	if !os.SameFile(minfo, openedMeta) {
		_ = metaFile.Close()
		return nil, meta{}, notFound()
	}
	raw, readErr := io.ReadAll(io.LimitReader(metaFile, importMetaLimit+1))
	closeErr := metaFile.Close()
	if readErr != nil {
		return nil, meta{}, readErr
	}
	if closeErr != nil {
		return nil, meta{}, closeErr
	}
	if int64(len(raw)) > importMetaLimit {
		return nil, meta{}, fmt.Errorf("upload %s: metadata exceeds %d bytes", id, importMetaLimit)
	}
	m, err := decodeMeta(id, raw)
	if err != nil {
		return nil, meta{}, err
	}
	// The stored file name is a plain basename by construction;
	// anything else is a tampered record, not a readable upload.
	if m.SHA256 == "" || m.File == "" || m.File == "." || m.File == ".." || m.File == "meta.json" ||
		strings.ContainsAny(m.File, `/\`) {
		return nil, meta{}, notFound()
	}
	// A room attachment adds its own identity checks on top: the URI
	// must be the exact canonical form attachment() writes —
	// file:// + root/id/<stored file> — and the pin must be the stored
	// metadata pin, not just a well-formed digest.
	if att != nil && (att.URI() != "file://"+filepath.Join(s.root, id, m.File) || att.SHA256() != m.SHA256) {
		return nil, meta{}, notFound()
	}

	pinfo, err := dirRoot.Lstat(m.File)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, meta{}, notFound()
		}
		return nil, meta{}, err
	}
	if !pinfo.Mode().IsRegular() || pinfo.Mode()&os.ModeSymlink != 0 {
		return nil, meta{}, notFound()
	}
	payload, err := openPinnedEntry(dirRoot, m.File, info)
	if err != nil {
		if errors.Is(err, errEntrySwapped) {
			return nil, meta{}, notFound()
		}
		return nil, meta{}, err
	}
	finfo, err := payload.Stat()
	if err != nil {
		_ = payload.Close()
		return nil, meta{}, err
	}
	if !finfo.Mode().IsRegular() || finfo.Size() > pinnedUploadLimit || !os.SameFile(pinfo, finfo) {
		_ = payload.Close()
		return nil, meta{}, notFound()
	}
	data, readErr := io.ReadAll(io.LimitReader(payload, pinnedUploadLimit+1))
	closeErr = payload.Close()
	if readErr != nil {
		return nil, meta{}, readErr
	}
	if closeErr != nil {
		return nil, meta{}, closeErr
	}
	if int64(len(data)) > pinnedUploadLimit {
		return nil, meta{}, notFound()
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != m.SHA256 {
		return nil, meta{}, notFound()
	}
	return data, m, nil
}

// validSHA256Pin reports whether s is a lowercase-hex SHA-256 digest —
// the only pin form the domain records on an attachment.
func validSHA256Pin(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
