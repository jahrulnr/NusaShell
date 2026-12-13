package appconversation

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"mime"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// Import attachment reconciliation (#180 C2c). An export's references name
// the *source* install's paths; importing must never turn one into a live
// read here. Three outcomes per reference:
//
//   - a file:// URI shaped as this store's own uploads/u_<id>/<file>
//     resolves through the target upload store's narrow capability —
//     canonical local URI plus the stored content pin when the exact file
//     is really there;
//   - a well-formed inline data: URI whose declared media matches the
//     attachment and carries no active document type passes through;
//   - everything else — missing uploads, arbitrary paths, remote or
//     opaque URIs — becomes an inert nusashell-missing: marker that keeps
//     the display name and media type but names nothing resolvable.
//
// Markers are stable: re-importing one keeps it, so counts do not drift.

const (
	importMissingUploadPrefix = valueobject.UnavailableAttachmentURIPrefix + "upload:"
	importMissingRefPrefix    = valueobject.UnavailableAttachmentURIPrefix + "ref:"
)

// reconcileImportUploads normalizes every attachment reference in messages
// for import. It returns the mapped messages, the count of distinct missing
// upload ids, and the count of distinct unavailable other references. Only
// genuine repository I/O is an error; an absent resolver simply means no
// upload can be proven present.
func (app *ConversationApp) reconcileImportUploads(ctx context.Context, messages []entity.Message) (normalized []entity.Message, missingUploads int, unavailableOther int, err error) {
	app.mu.Lock()
	uploads := app.uploads
	app.mu.Unlock()
	var resolver drepo.ImportUploadResolver
	if uploads != nil {
		resolver, _ = uploads.(drepo.ImportUploadResolver)
	}

	missing := map[string]bool{}
	other := map[string]bool{}
	var firstErr error
	mapAttachment := func(a valueobject.Attachment) valueobject.Attachment {
		if firstErr != nil {
			return a
		}
		uri := a.URI()
		// Already-normalized markers pass through unchanged and still
		// count — a re-import reports the same gaps.
		if id, ok := parseImportMissingUpload(uri); ok {
			missing[id] = true
			return a
		}
		if sum, ok := parseImportMissingRef(uri); ok {
			other[sum] = true
			return a
		}
		if id, file, ok := importUploadRef(uri); ok {
			if resolver != nil {
				resolved, found, rerr := resolver.ResolveImportUpload(ctx, id, file)
				if rerr != nil {
					firstErr = rerr
					return a
				}
				if found {
					return importResolvedAttachment(a, resolved)
				}
			}
			missing[id] = true
			return importMarkedAttachment(a, importMissingUploadPrefix+id)
		}
		if importDataURIOK(uri, a.MediaType()) {
			return a
		}
		sum := sha256.Sum256([]byte(uri))
		digest := hex.EncodeToString(sum[:])
		other[digest] = true
		return importMarkedAttachment(a, importMissingRefPrefix+digest)
	}

	normalized = make([]entity.Message, len(messages))
	for i, m := range messages {
		normalized[i] = m.MapAttachmentReferences(mapAttachment)
	}
	if firstErr != nil {
		return nil, 0, 0, firstErr
	}
	return normalized, len(missing), len(other), nil
}

// importUploadRef recognizes the only file:// shape an import may resolve:
// a path whose final segments are uploads/u_<id>/<filename>. Backslashes
// normalize for cross-OS exports; dot segments are refused outright. The
// returned pair is all the target store ever sees — the source path itself
// is never dereferenced.
func importUploadRef(uri string) (id, file string, ok bool) {
	rest, ok := strings.CutPrefix(uri, "file://")
	if !ok || rest == "" {
		return "", "", false
	}
	segments := strings.Split(strings.ReplaceAll(rest, `\`, "/"), "/")
	if len(segments) < 3 {
		return "", "", false
	}
	for _, s := range segments {
		if s == "." || s == ".." {
			return "", "", false
		}
	}
	if segments[len(segments)-3] != "uploads" {
		return "", "", false
	}
	id, file = segments[len(segments)-2], segments[len(segments)-1]
	if file == "" || valueobject.ValidID(id) != nil || !strings.HasPrefix(id, "u_") {
		return "", "", false
	}
	return id, file, true
}

// importDataURIOK reports whether uri is a well-formed inline data: payload
// safe to keep: declared media matches the attachment's, a base64 flag is
// present, and the media is not an active document type. The payload's
// alphabet is checked without decoding it a second time.
func importDataURIOK(uri, mediaType string) bool {
	rest, ok := strings.CutPrefix(uri, "data:")
	if !ok {
		return false
	}
	meta, payload, ok := strings.Cut(rest, ",")
	if !ok {
		return false
	}
	segments := strings.Split(meta, ";")
	mt := strings.TrimSpace(segments[0])
	if _, _, err := mime.ParseMediaType(mt); err != nil {
		return false
	}
	base64Flag := false
	for _, p := range segments[1:] {
		if strings.EqualFold(strings.TrimSpace(p), "base64") {
			base64Flag = true
		}
	}
	if !base64Flag || !strings.EqualFold(mt, mediaType) {
		return false
	}
	switch strings.ToLower(mt) {
	case "text/html", "application/xhtml+xml", "image/svg+xml",
		"text/xml", "application/xml",
		"text/javascript", "application/javascript", "application/ecmascript", "text/ecmascript":
		return false
	}
	for _, r := range payload {
		if !strings.ContainsRune("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/=", r) {
			return false
		}
	}
	return true
}

// importResolvedAttachment keeps the document's display name and media
// type while taking the target store's canonical URI and content pin.
func importResolvedAttachment(doc, resolved valueobject.Attachment) valueobject.Attachment {
	mapped, err := valueobject.NewAttachment(resolved.URI(), doc.MediaType())
	if err != nil {
		return doc
	}
	mapped.SetName(doc.Name())
	mapped.SetSHA256(resolved.SHA256())
	return mapped
}

// importMarkedAttachment rewrites the reference to an inert marker while
// preserving the display name and media type. The source URI is never
// kept — for ref markers it survives only as a digest.
func importMarkedAttachment(doc valueobject.Attachment, uri string) valueobject.Attachment {
	mapped, err := valueobject.NewAttachment(uri, doc.MediaType())
	if err != nil {
		return doc
	}
	mapped.SetName(doc.Name())
	return mapped
}

// parseImportMissingUpload validates an upload marker strictly: the id
// must be a real upload id. Anything looser is not a marker and falls
// through to the generic unavailable path.
func parseImportMissingUpload(uri string) (string, bool) {
	id, ok := strings.CutPrefix(uri, importMissingUploadPrefix)
	if !ok || valueobject.ValidID(id) != nil || !strings.HasPrefix(id, "u_") {
		return "", false
	}
	return id, true
}

// parseImportMissingRef validates a ref marker strictly: 64 lowercase hex.
func parseImportMissingRef(uri string) (string, bool) {
	sum, ok := strings.CutPrefix(uri, importMissingRefPrefix)
	if !ok || len(sum) != sha256.Size*2 {
		return "", false
	}
	for _, r := range sum {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return "", false
		}
	}
	return sum, true
}
