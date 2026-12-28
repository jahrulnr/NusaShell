// Package wire holds wire-neutral helpers shared by adapter families —
// URI resolution, base64 materialization. Wire-shaped part assembly stays
// inside each adapter; only the mechanics that never change per wire live
// here.
package wire

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/media"
)

// MaxAttachmentBytes returns the largest local media payload materialized by
// a tool or provider adapter for the given modality.
func MaxAttachmentBytes(modality enum.Modality) int64 {
	switch modality {
	case enum.ModalityImage:
		return 10 << 20
	case enum.ModalityAudio:
		return 50 << 20
	case enum.ModalityVideo:
		return 100 << 20
	default:
		return 20 << 20
	}
}

// MediaRoot binds a provider send to the workspace repository chosen at
// composition time. Empty Dir disables local file references.
type MediaRoot struct {
	Dir   string
	Store drepo.Workspace
	// Readers names the tools that can read an attachment the target model
	// cannot take, by modality. The placeholder a dropped file leaves behind
	// points at the one that can actually help — read_media for images,
	// transcribe for audio, nothing for video.
	Readers Readers
}

// Readers names the tools that can read an attachment the target model cannot
// take. A modality with no reader is named by no tool: pointing a video at a
// tool that cannot hand it over would be worse than silence.
type Readers struct {
	Image string
	Audio string
}

// For returns the tool that can read mod, "" when nothing can help.
func (r Readers) For(mod enum.Modality) string {
	switch mod {
	case enum.ModalityImage:
		return r.Image
	case enum.ModalityAudio:
		return r.Audio
	}
	return ""
}

// LocalPath names the cleaned absolute local copy behind a file:// attachment.
// The path lands in a prompt, so a control character refuses the whole note;
// non-local references have no local copy to name.
func LocalPath(a valueobject.Attachment) string {
	uri := a.URI()
	if !strings.HasPrefix(uri, "file://") {
		return ""
	}
	raw := strings.TrimPrefix(uri, "file://")
	if raw == "" {
		return ""
	}
	p := filepath.Clean(raw)
	if !filepath.IsAbs(p) {
		abs, err := filepath.Abs(p)
		if err != nil {
			return ""
		}
		p = abs
	}
	for _, r := range p {
		if unicode.IsControl(r) {
			return ""
		}
	}
	return p
}

// Attached is the location note that precedes a local attachment delivered
// inline: the model receives the bytes and the path of the copy it may hand
// to its tools.
func Attached(a valueobject.Attachment) string {
	p := LocalPath(a)
	if p == "" {
		return ""
	}
	return "(attachment " + strconv.Quote(safeName(a.Name())) + " saved at " + strconv.Quote(p) + ")"
}

// WithSavedAt inserts the local copy location into a parenthesized degraded
// attachment label, preserving the label's own reason first.
func WithSavedAt(label string, a valueobject.Attachment) string {
	p := LocalPath(a)
	if p == "" || !strings.HasSuffix(label, ")") {
		return label
	}
	return strings.TrimSuffix(label, ")") + "; saved at " + strconv.Quote(p) + ")"
}

// Omitted is the placeholder that stands in for an attachment the target
// model cannot read: it names the file and why it was dropped, gives the
// local copy's path when one exists, and — when a reader can help with that
// modality — the tool that can. A dropped file is never silent: the model
// either asks the right tool or, with no reader, still learns which file it
// is missing and where its copy is.
func Omitted(a valueobject.Attachment, readers Readers) string {
	modality := a.Modality().String()
	var b strings.Builder
	b.WriteString("(" + modality)
	if name := safeName(a.Name()); name != "" {
		b.WriteString(" " + strconv.Quote(name))
	}
	b.WriteString(" omitted: model does not accept " + pluralModality(a.Modality()))
	if p := LocalPath(a); p != "" {
		b.WriteString("; saved at " + strconv.Quote(p))
	}
	if reader := readers.For(a.Modality()); reader != "" {
		b.WriteString("; " + reader + " can read it")
	}
	b.WriteString(")")
	return b.String()
}

// Refused is the placeholder that stands in for an attachment the provider
// proved it refuses: the turn's probe resent without it and the send
// landed, so the room remembers and every later request — turn, fold,
// keep-alive — carries this note instead of the bytes. Like Omitted it
// names the file and the local copy's path when one exists; unlike it, the
// reader clause points at read_media for every media kind, because that one
// tool routes image and video to the vision model and audio to
// transcription — the modality no longer decides which tool can help.
func Refused(a valueobject.Attachment, readers Readers) string {
	modality := a.Modality()
	var b strings.Builder
	b.WriteString("(" + modality.String())
	if name := safeName(a.Name()); name != "" {
		b.WriteString(" " + strconv.Quote(name))
	}
	b.WriteString(" omitted: this model's provider refused it")
	p := LocalPath(a)
	if p != "" {
		b.WriteString("; saved at " + strconv.Quote(p))
	}
	if p != "" && readers.Image != "" {
		switch modality {
		case enum.ModalityImage, enum.ModalityAudio, enum.ModalityVideo:
			b.WriteString("; call " + readers.Image + " on that path to have it read for you")
		}
	}
	b.WriteString(")")
	return b.String()
}

// Uncarried names an attachment whose format the wire has no document part
// for: a provider answers 400 for the whole request on an unsupported MIME
// type, so the file is named with its local copy instead of sent. accepts says
// what the wire does take, in its own words.
func Uncarried(a valueobject.Attachment, accepts string) string {
	name := safeName(a.Name())
	if name == "" {
		name = "attachment"
	}
	return WithSavedAt("(attached file: "+name+", "+a.MediaType()+" — not carried: this wire accepts "+accepts+")", a)
}

// pluralModality names the modality as a denominal object: "images" and
// "files" read as classes, "audio" and "video" as mass nouns.
func pluralModality(mod enum.Modality) string {
	switch mod {
	case enum.ModalityImage:
		return "images"
	case enum.ModalityFile:
		return "files"
	}
	return mod.String()
}

// inlineTextLimit bounds what is pasted into a prompt: a report is a few tens
// of kilobytes, and a file past this is better named than pasted.
const inlineTextLimit = 256 << 10

// AttachmentText renders a file attachment as the prompt text a wire reads
// instead of uploading it: a text file's bytes whole inside an <attachment>
// block, or one line naming the file. inline reports that the bytes are in the
// text; textFile reports that the attachment is text at all, so a caller with a
// document part of its own carries the file itself when it is not. The payload
// decides what is text (media.IsTextPayload), never the name; a reference
// this helper cannot open counts as text only when its own media type says so —
// uploading a text file is exactly what a provider without file-part support
// refuses for the whole request.
func AttachmentText(a valueobject.Attachment, fileRoot MediaRoot) (text string, inline, textFile bool) {
	name := safeName(a.Name())
	if name == "" {
		name = "attachment"
	}
	mediaType := a.MediaType()
	declaredText := a.Modality() == enum.ModalityText
	data, _, err := ResolveBase64(a, fileRoot)
	raw, derr := base64.StdEncoding.DecodeString(data)
	switch {
	case err != nil || derr != nil:
		return WithSavedAt("(attached file: "+name+", "+mediaType+" — cannot be read here)", a), false, declaredText
	case !media.IsTextPayload(raw):
		if declaredText {
			return WithSavedAt("(attached file: "+name+", "+mediaType+" — not UTF-8 text, not shown inline)", a), false, true
		}
		return WithSavedAt("(attached file: "+name+", "+mediaType+" — not shown inline)", a), false, false
	case len(raw) > inlineTextLimit:
		return WithSavedAt("(attached file: "+name+", "+mediaType+" — too large to inline, "+strconv.Itoa(len(raw))+" bytes)", a), false, true
	}
	body := strings.ReplaceAll(string(raw), "</attachment", "<\\/attachment")
	return "<attachment name=\"" + name + "\" media=\"" + mediaType + "\">\n" + body + "\n</attachment>", true, true
}

// safeName reduces a stored attachment name to one printable path base —
// the name lands in a prompt, so newlines and quotes must not survive.
func safeName(name string) string {
	name = path.Base(strings.ReplaceAll(name, `\`, "/"))
	if name == "." || name == "/" {
		return ""
	}
	var b strings.Builder
	for _, r := range name {
		if r >= 0x20 && r != 0x7f && r != '"' && r != '\'' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// ResolveURI materializes an attachment reference into a sendable URL. Local
// file references require fileRoot and are reopened beneath it at send time;
// reads are bounded before allocation and a sha256 pin must still match.
func ResolveURI(a valueobject.Attachment, fileRoot MediaRoot) (string, error) {
	uri, mt := a.URI(), a.MediaType()
	// An import's inert marker names nothing on this install — readable
	// not-found, never a fetch.
	if valueobject.IsUnavailableAttachmentURI(uri) {
		name := a.Name()
		if name == "" {
			name = "file"
		}
		return "", apperror.NewNotFoundError("attachment "+name, nil)
	}
	if strings.HasPrefix(uri, "file://") {
		raw, err := readLocal(a, fileRoot)
		if err != nil {
			return "", err
		}
		if a.Modality() == enum.ModalityImage {
			raw, mt, err = prepareImage(raw)
			if err != nil {
				return "", err
			}
		}
		return DataURI(mt, raw), nil
	}
	if strings.HasPrefix(uri, "data:") {
		marker := strings.Index(uri, ";base64,")
		if marker >= 0 && len(uri)-marker-len(";base64,") > base64.StdEncoding.EncodedLen(int(MaxAttachmentBytes(a.Modality()))) {
			return "", apperror.New(400, "attachment exceeds media limit", nil)
		}
		if a.SHA256() != "" || a.Modality() == enum.ModalityImage {
			raw, err := decodeDataURI(uri)
			if err != nil {
				return "", err
			}
			if int64(len(raw)) > MaxAttachmentBytes(a.Modality()) {
				return "", apperror.New(400, "attachment exceeds media limit", nil)
			}
			if err := verifyPin(a, raw); err != nil {
				return "", err
			}
			if a.Modality() == enum.ModalityImage {
				raw, mt, err = prepareImage(raw)
				if err != nil {
					return "", err
				}
				return DataURI(mt, raw), nil
			}
		}
		return uri, nil
	}
	if a.SHA256() != "" {
		return "", apperror.New(400, "pinned attachment must be a local reference",
			fmt.Errorf("cannot verify sha256 of remote uri"))
	}
	return uri, nil
}

func readLocal(a valueobject.Attachment, fileRoot MediaRoot) (raw []byte, err error) {
	if fileRoot.Dir == "" || fileRoot.Store == nil {
		return nil, apperror.New(400, "local attachment root is not configured", nil)
	}
	absRoot, err := filepath.Abs(fileRoot.Dir)
	if err != nil {
		return nil, err
	}
	absPath, err := filepath.Abs(strings.TrimPrefix(a.URI(), "file://"))
	if err != nil {
		return nil, err
	}
	var f io.ReadCloser
	var info fs.FileInfo
	relative, relErr := filepath.Rel(absRoot, absPath)
	inside := relErr == nil && relative != ".." && !filepath.IsAbs(relative) &&
		!strings.HasPrefix(relative, ".."+string(filepath.Separator))
	if inside {
		// Workspace paths are slash-separated on every host; Rel emits host
		// separators, so normalize before the workspace grammar validates it.
		workspace, err := valueobject.NewWorkspace(filepath.ToSlash(relative))
		if err != nil {
			return nil, apperror.New(400, "attachment outside workspace", err)
		}
		root, err := fileRoot.Store.Open(context.Background(), absRoot)
		if err != nil {
			return nil, err
		}
		defer func() {
			if closeErr := root.Close(); err == nil {
				err = closeErr
			}
		}()
		f, info, err = root.OpenRegular(workspace.Path())
		if err != nil {
			return nil, apperror.New(400, "attachment unreadable", err)
		}
	} else {
		// Outside the root only a sha256-pinned reference may cross: pins
		// are minted by tools at read time, so the file hashed then is
		// provably what send-time serves. An unmediated file:// outside
		// the workspace stays rejected.
		if a.SHA256() == "" {
			return nil, apperror.New(400, "attachment outside workspace", relErr)
		}
		f, info, err = fileRoot.Store.OpenHost(context.Background(), absPath)
		if err != nil {
			return nil, apperror.New(400, "attachment unreadable", err)
		}
	}
	defer func() {
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
	}()
	limit := MaxAttachmentBytes(a.Modality())
	if info.Size() > limit {
		return nil, apperror.New(400, "attachment exceeds media limit", nil)
	}
	raw, err = io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, apperror.New(400, "attachment unreadable", err)
	}
	if int64(len(raw)) > limit {
		return nil, apperror.New(400, "attachment exceeds media limit", nil)
	}
	if err := verifyPin(a, raw); err != nil {
		return nil, err
	}
	return raw, nil
}

// ErrPinChanged marks an attachment whose bytes no longer match the digest its
// producer pinned: the caller decides what a changed file means, but every path
// must refuse to serve it.
var ErrPinChanged = errors.New("attachment content changed")

// verifyPin enforces the optional content pin: resolved bytes must hash
// to the digest the producer recorded at check time.
func verifyPin(a valueobject.Attachment, raw []byte) error {
	if a.SHA256() == "" {
		return nil
	}
	sum := sha256.Sum256(raw)
	if got := hex.EncodeToString(sum[:]); got != a.SHA256() {
		return apperror.New(400, "attachment content changed",
			fmt.Errorf("%w: got %s, want %s", ErrPinChanged, got, a.SHA256()))
	}
	return nil
}

// VerifyPinnedFile re-checks a pinned local attachment without handing its
// bytes back: it reads the file through the same door that serves it. A
// workspace file is opened confined, so a symlink that leaves the folder is
// refused here exactly as it would be at send time, and a file outside the root
// crosses only under a pin. Hashing one file and serving another proves
// nothing.
//
// An unpinned file has nothing to check, and a remote URI is the provider's to
// fetch: both are left to the serving path, which owns the confinement rule.
func VerifyPinnedFile(a valueobject.Attachment, fileRoot MediaRoot) error {
	if !strings.HasPrefix(a.URI(), "file://") || a.SHA256() == "" {
		return nil
	}
	_, err := readLocal(a, fileRoot)
	return err
}

// decodeDataURI extracts the base64 payload of a data: URI.
func decodeDataURI(uri string) ([]byte, error) {
	_, after, ok := strings.Cut(uri, ";base64,")
	if !ok {
		return nil, apperror.New(400, "invalid data URI",
			fmt.Errorf("missing ;base64, marker"))
	}
	raw, err := base64.StdEncoding.DecodeString(after)
	if err != nil {
		return nil, apperror.New(400, "invalid data URI", err)
	}
	return raw, nil
}

// DataURI assembles data:<mime>;base64,<raw> — the inline-payload form
// most chat wires accept for media.
func DataURI(mediaType string, raw []byte) string {
	return "data:" + mediaType + ";base64," + base64.StdEncoding.EncodeToString(raw)
}

// ResolveBase64 splits a data: URI (or resolves file:// into one) into its
// raw base64 payload and the media type of that payload — what wires that
// take media as separate fields expect instead of a URL. The media type is
// the payload's own, which differs from the attachment's when an image was
// sent smaller. Audio over plain http(s) is rejected: nothing to embed
// without fetching, and adapters do not fetch arbitrary URLs.
func ResolveBase64(a valueobject.Attachment, fileRoot MediaRoot) (data, mediaType string, err error) {
	uri := a.URI()
	if !strings.HasPrefix(uri, "data:") && !strings.HasPrefix(uri, "file://") {
		return "", "", apperror.New(400, "attachment must be a data: or file:// URI",
			fmt.Errorf("unsupported uri scheme: %s", uri))
	}
	u, err := ResolveURI(a, fileRoot)
	if err != nil {
		return "", "", err
	}
	header, data, ok := strings.Cut(u, ";base64,")
	if !ok {
		return "", "", apperror.New(400, "invalid data URI",
			fmt.Errorf("missing ;base64, marker"))
	}
	return data, strings.TrimPrefix(header, "data:"), nil
}

// FormatName maps a MIME subtype to the format token wires expect:
// audio/mpeg → mp3, audio/x-wav → wav; anything else stays verbatim.
func FormatName(mediaType string) string {
	sub := mediaType[strings.IndexByte(mediaType, '/')+1:]
	switch sub {
	case "mpeg":
		return "mp3"
	case "x-wav", "wave":
		return "wav"
	default:
		return sub
	}
}
