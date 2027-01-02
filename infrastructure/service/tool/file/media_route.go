package toolfile

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/media"
	"github.com/jahrulnr/nusashell/infrastructure/service/wire"
)

const (
	// descriptionPromptVersion names the question asked; it rides the cache
	// key, so rewording the prompt never reuses an answer given to the old one.
	descriptionPromptVersion = "1"
	// descriptionPrompt is what the vision model is asked for. A description
	// is orientation for a model that cannot see: what is shown, every word
	// of text, and whatever the owner could act on.
	descriptionPrompt = "Describe this image for a model that cannot see it. Say what it shows, transcribe every piece of text exactly as written and in reading order, and note anything actionable: UI state, error messages, code, table values, diagram labels. Be concrete; do not speculate beyond the image."
	// videoDescriptionPrompt is the same orientation for a video: what
	// happens in order, every word on screen and spoken, and whatever the
	// owner could act on.
	videoDescriptionPrompt = "Describe this video for a model that cannot see it. Say what happens in order, transcribe every piece of on-screen text exactly as written, report what is said, and note anything actionable: UI state, error messages, code, table values, diagram labels. Be concrete; do not speculate beyond the video."
)

// Transcriber turns speech in an audio payload into text — the media use
// case's transcription role implements it.
type Transcriber interface {
	Transcribe(ctx context.Context, req dservice.TranscriptionRequest) (string, error)
	// Identity names the model that will read the audio, "<provider>/<model>".
	// A third party's answer belongs to the model that gave it, so a transcript
	// is cached under that identity: without it, switching models would serve
	// the previous reader's words. "" or an error is an unknown reader, and the
	// key says so explicitly instead of pretending to know.
	Identity(ctx context.Context) (string, error)
}

// MediaDeps is what a file tool needs to route a payload the turn's model
// cannot read: the vision bridge that describes an image, the transcription
// role that reads audio, the offline speech engine that transcribes when
// the role assigns no cloud model, and the per-conversation cache their
// answers live in. A nil bridge or transcriber only matters when that
// source is picked.
type MediaDeps struct {
	Descriptions dservice.MediaDescriptions
	Vision       dservice.Vision
	Describer    dservice.DescriptionModelService
	Transcriber  Transcriber
	// Offline is the local speech engine — the source the one rule
	// picks when no cloud transcription role is set.
	Offline dservice.OfflineTranscriber
	// Outputs keeps the conversation's own copy of a file the model was
	// shown. The history replays that copy on every request, so the original
	// may be overwritten, deleted, or sit on a machine that is gone.
	Outputs drepo.ToolOutput
}

// mediaRoute is the path a file tool takes for a payload that cannot go back
// as text: attach it when the turn's model accepts the modality, or read it
// for the model when it cannot — an image is described by the vision role,
// audio is transcribed. One implementation serves read_file and read_media,
// so the two names cannot disagree about what the harness does with a file,
// and neither asks the model to know its own modality support.
type mediaRoute struct {
	workspace drepo.Workspace
	root      string
	media     MediaDeps
}

// attachOrRead loads path — absolute anywhere on disk, or relative to the
// turn's workspace — and routes it by what the turn's model can read. Text
// goes back as read_file renders it (a first page, since this call carries no
// paging inputs); anything else is attached, or read for the model.
func (r mediaRoute) attachOrRead(ctx context.Context, call entity.ToolCall, path string) (result dservice.ToolResult, retErr error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return dservice.ToolResult{}, errors.New("path is required")
	}
	paths := r.workspace.Paths()
	path, err := paths.Expand(ctx, path)
	if err != nil {
		return dservice.ToolResult{}, err
	}
	// A room attachment the turn's reader recognizes answers from memory:
	// its bytes were verified by the provider, so no workspace session or
	// host handle is opened for them. An unmatched path falls through to
	// the ordinary route unchanged.
	if paths.IsAbs(path) {
		if reader, ok := dservice.RoomAttachmentReaderFrom(ctx); ok {
			data, attachmentURI, matched, err := reader.ReadRoomAttachment(ctx, path)
			if err != nil {
				return dservice.ToolResult{}, err
			}
			if matched {
				prefix := data
				if len(prefix) > 512 {
					prefix = prefix[:512]
				}
				return r.attachOrReadOpen(ctx, call, path, attachmentURI, bytes.NewReader(data[len(prefix):]), int64(len(data)), prefix)
			}
		}
	}
	var f io.ReadCloser
	var size int64
	var uri string
	// A confined contact's absolute path goes through the same os.Root
	// session relative paths do — the kernel resolves symlinks and `..`
	// inside the granted root. OpenHost's bare host open is the unscoped
	// path's privilege.
	if paths.IsAbs(path) && !dservice.ConfinedWorkspace(ctx) {
		file, stat, err := r.workspace.OpenHost(ctx, path)
		if err != nil {
			return dservice.ToolResult{}, fmt.Errorf("%q is not a readable regular file: %w", path, err)
		}
		f, size, uri = file, stat.Size(), r.workspace.HostURI(path)
	} else {
		root, rel, err := callRoot(ctx, r.workspace, r.root, path)
		if err != nil {
			return dservice.ToolResult{}, err
		}
		defer func() {
			if closeErr := root.Close(); retErr == nil {
				retErr = closeErr
			}
		}()
		file, stat, err := root.OpenRegular(rel)
		if err != nil {
			return dservice.ToolResult{}, fmt.Errorf("%q is not a readable regular file: %w", path, err)
		}
		f, size, uri = file, stat.Size(), root.AttachmentURI(rel)
	}
	defer func() {
		if closeErr := f.Close(); retErr == nil {
			retErr = closeErr
		}
	}()
	// Sniff the first 512 bytes — DetectContentType's window — and let the
	// shared rule settle what the bytes cannot say alone (a .m4a sniffs as
	// video, an aac stream as octet-stream). The same rule the media tools
	// use, so a voice note transcribes and reads alike.
	prefix := make([]byte, 512)
	n, err := io.ReadFull(f, prefix)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return dservice.ToolResult{}, err
	}
	return r.attachOrReadOpen(ctx, call, path, uri, f, size, prefix[:n])
}

// attachOrReadOpen routes a payload from a handle the caller already opened and
// sniffed. One read serves the decision and the payload alike, so a path is
// resolved once and the bytes the tool judged are the bytes it hands over — a
// second open could read a different file. size is the payload's length as the
// caller observed it. The caller owns f; nothing here closes it.
func (r mediaRoute) attachOrReadOpen(ctx context.Context, call entity.ToolCall, path, uri string, f io.Reader, size int64, prefix []byte) (dservice.ToolResult, error) {
	mediaType := media.SniffMediaType(prefix, path)
	att, err := valueobject.NewAttachment(uri, mediaType)
	if err != nil {
		return dservice.ToolResult{}, err
	}
	modality := att.Modality()
	if modality == enum.ModalityText {
		return r.readText(call, prefix, f, size, path)
	}
	// Cap by modality from the size, before the reference is handed out —
	// adapters resolve file:// by reading the file at send time, so an
	// oversized payload would otherwise fail late and less legibly.
	limit := wire.MaxAttachmentBytes(modality)
	if size > limit {
		return dservice.ToolResult{}, fmt.Errorf("%q exceeds the %d MiB limit for %s media", path, limit>>20, modality)
	}
	if accepted, known := dservice.ModelAccepts(ctx, modality); known && !accepted {
		return r.readForModel(ctx, path, mediaType, modality, prefix, f, limit)
	}
	return r.attach(ctx, path, att, prefix, f, limit, modality)
}

// readText renders a payload the sniff called text the way read_file does:
// UTF-8 checked and paged to the call's output budget. read_media carries no
// paging inputs, so it answers with the first page and the note read_file
// would have left.
func (r mediaRoute) readText(call entity.ToolCall, prefix []byte, f io.Reader, size int64, path string) (dservice.ToolResult, error) {
	if size > readFileMax {
		return dservice.ToolResult{}, fmt.Errorf("%q is too large to page through (%d bytes > %d MiB) — read parts of it with exec (sed -n, head, tail)", path, size, readFileMax>>20)
	}
	rest, err := io.ReadAll(io.LimitReader(f, readFileMax+1-int64(len(prefix))))
	if err != nil {
		return dservice.ToolResult{}, err
	}
	raw := append(append([]byte{}, prefix...), rest...)
	if len(raw) > readFileMax {
		return dservice.ToolResult{}, fmt.Errorf("%q is too large to page through (> %d MiB)", path, readFileMax>>20)
	}
	if !utf8.Valid(raw) {
		return dservice.ToolResult{}, fmt.Errorf("%q is not valid UTF-8 — convert it first (e.g. iconv via exec)", path)
	}
	text, err := readPage(string(raw), 1, 0, call.OutputBudget())
	if err != nil {
		return dservice.ToolResult{}, fmt.Errorf("%q: %w", path, err)
	}
	return dservice.ToolResult{Text: text}, nil
}

// attach hands the payload to the model as a reference to the conversation's
// own copy, written from the bytes read through this same confined handle and
// pinned to them. Referencing the original instead would let any later edit or
// delete rewrite a request already sent, which also breaks the prompt cache
// from that message on. A call outside a conversation has no history to
// protect: it references the original, pinned the same way.
func (r mediaRoute) attach(ctx context.Context, path string, att valueobject.Attachment, prefix []byte, f io.Reader, limit int64, modality enum.Modality) (dservice.ToolResult, error) {
	data, err := readRest(prefix, f, limit)
	if err != nil {
		return dservice.ToolResult{}, fmt.Errorf("%q: %w", path, err)
	}
	source, local := strings.CutPrefix(att.URI(), "file://")
	if convID := dservice.ConversationID(ctx); r.media.Outputs != nil && convID != "" {
		if !local {
			// "ssh://host/srv/a.png" is named after the host and the path.
			_, source, _ = strings.Cut(att.URI(), "://")
		}
		if att, err = r.media.Outputs.KeepRead(ctx, convID, source, att.MediaType(), data); err != nil {
			return dservice.ToolResult{}, fmt.Errorf("keep a copy of %q for this conversation: %w", path, err)
		}
	} else if !local {
		return dservice.ToolResult{}, errors.New("media on another machine can only be read inside a conversation")
	} else {
		sum := sha256.Sum256(data)
		att.SetSHA256(hex.EncodeToString(sum[:]))
	}
	att.SetName(r.workspace.Paths().Base(path))
	return dservice.ToolResult{
		Text:        fmt.Sprintf("loaded %s %s (%s, %d bytes) — it is now attached for the model", modality, att.Name(), att.MediaType(), len(data)),
		Attachments: []valueobject.Attachment{att},
	}, nil
}

// readForModel answers for a model that cannot take the modality: an image
// or a video is described by the vision role, audio is transcribed by the
// transcription role — the vision model is never asked for audio — and
// every other kind is refused with what the harness can and cannot do,
// never silently dropped. Both readings sit under one send consent, so the
// owner has one switch to turn on, not one per modality.
func (r mediaRoute) readForModel(ctx context.Context, path, mediaType string, modality enum.Modality, prefix []byte, f io.Reader, limit int64) (dservice.ToolResult, error) {
	raw, err := readRest(prefix, f, limit)
	if err != nil {
		return dservice.ToolResult{}, err
	}
	if r.media.Vision == nil {
		return dservice.ToolResult{}, errors.New("no reading bridge is wired in this build — the file cannot be read for the model")
	}
	reading, err := r.media.Vision.ReadSettings(ctx)
	if err != nil {
		return dservice.ToolResult{}, fmt.Errorf("could not read the media reading settings: %w", err)
	}
	switch modality {
	case enum.ModalityImage, enum.ModalityVideo:
		return r.describe(ctx, path, mediaType, modality, raw, reading)
	case enum.ModalityAudio:
		return r.transcribe(ctx, path, mediaType, raw, reading)
	}
	return dservice.ToolResult{}, fmt.Errorf("You cannot read this media: %q is %s and this model does not accept it — no reader is available for %s", path, modality, modality)
}

// describe reads an image or a video with the vision role. The owner's two
// decisions come first (the role names the reader, the switch allows the
// send), then the assigned model's own capability for that modality:
// nothing leaves the machine before all three agree.
func (r mediaRoute) describe(ctx context.Context, path, mediaType string, modality enum.Modality, raw []byte, reading dservice.VisionReading) (dservice.ToolResult, error) {
	if reading.ProviderID == "" || reading.ModelID == "" {
		return dservice.ToolResult{}, errors.New("You cannot read this media: no vision model is set — choose a provider and model for models.vision in Settings → Models so read_media (or read_file) can describe images and video")
	}
	if !reading.Consent {
		return dservice.ToolResult{}, fmt.Errorf(
			"You cannot read this media: sending files to %s / %s is off — turn on media.reading_consent in Settings → Models to let read_media or read_file send this %s (the switch covers image and video descriptions and audio transcripts)",
			reading.ProviderID, reading.ModelID, modality)
	}
	target, err := r.media.Vision.ResolveModel(ctx, reading.ProviderID, reading.ModelID)
	if err != nil {
		return dservice.ToolResult{}, err
	}
	if !target.Model.AcceptsInput(modality) {
		return dservice.ToolResult{}, fmt.Errorf(
			"You cannot read this media: it is %s, and the vision model %s on %s does not accept %s. Tell the owner; do not retry.",
			modality, target.Model.ID(), target.Provider.ID(), modality)
	}
	key := descriptionKey(raw, reading.ProviderID, reading.ModelID)
	if text, ok := r.cached(ctx, key); ok {
		return dservice.ToolResult{Text: text}, nil
	}
	if r.media.Describer == nil {
		return dservice.ToolResult{}, errors.New("no media description adapter is wired in this build")
	}
	prompt := descriptionPrompt
	if modality == enum.ModalityVideo {
		prompt = videoDescriptionPrompt
	}
	text, err := r.media.Describer.Describe(ctx, target.Provider, target.Key, target.AccountID, target.Model,
		dservice.Media{MediaType: mediaType, Data: raw, Name: r.workspace.Paths().Base(path)}, prompt)
	if err != nil {
		// A provider that refuses the media — or a wire family that
		// cannot carry it at all — will refuse it every time: the model
		// reads one honest answer instead of a retryable-looking error.
		if ae := apperror.As(err); apperror.ContentRefusalStatus(ae.StatusCode()) || ae.StatusCode() == apperror.StatusConflict {
			return dservice.ToolResult{}, fmt.Errorf(
				"You cannot read this media: the vision model %s on %s refused this %s (%s). Tell the owner; do not retry.",
				target.Model.ID(), target.Provider.ID(), modality, ae.Error())
		}
		return dservice.ToolResult{}, err
	}
	r.remember(ctx, key, text)
	return dservice.ToolResult{Text: text}, nil
}

// transcribe follows the one speech-source rule: the cloud transcription
// role when one is set, else the offline engine when it is ready, else
// guidance. The cloud source's send consent is the same switch that
// gates descriptions — a transcript sends the file to a third party
// exactly as a description does. The offline source sends nothing, so
// it needs no consent and no role.
func (r mediaRoute) transcribe(ctx context.Context, path, mediaType string, raw []byte, reading dservice.VisionReading) (dservice.ToolResult, error) {
	identity := ""
	if r.media.Transcriber != nil {
		if id, err := r.media.Transcriber.Identity(ctx); err == nil {
			identity = strings.TrimSpace(id)
		}
	}
	offlineReady, offlineBroken := false, ""
	if r.media.Offline != nil {
		offlineReady, offlineBroken = r.media.Offline.Available()
	}
	switch dservice.ResolveSpeechSource(identity != "", offlineReady) {
	case dservice.SpeechSourceCloud:
		return r.transcribeCloud(ctx, mediaType, raw, reading, identity)
	case dservice.SpeechSourceOffline:
		return r.transcribeOffline(ctx, mediaType, raw)
	default:
		if offlineBroken != "" {
			return dservice.ToolResult{}, errors.New("You cannot read this media: offline speech-to-text is installed but cannot run: " + offlineBroken + " — the owner can repair it in Settings → Models, or pick a cloud model there")
		}
		return dservice.ToolResult{}, errors.New("You cannot read this media: no speech-to-text is set — pick a model in Settings → Models (a cloud model, or an installed offline Whisper model)")
	}
}

// transcribeCloud is the cloud source: the transcription role reads the
// audio. The switch is checked here, inside the source — an owner who
// never set the role is not asked to consent to a send that cannot
// happen.
func (r mediaRoute) transcribeCloud(ctx context.Context, mediaType string, raw []byte, reading dservice.VisionReading, identity string) (dservice.ToolResult, error) {
	if !reading.Consent {
		return dservice.ToolResult{}, errors.New("You cannot read this media: sending audio to the transcription model is off — turn on media.reading_consent in Settings → Models to let read_media or read_file transcribe it (the switch covers image and video descriptions and audio transcripts)")
	}
	key := transcriptionKey(raw, identity)
	if text, ok := r.cached(ctx, key); ok {
		return dservice.ToolResult{Text: text}, nil
	}
	text, err := r.media.Transcriber.Transcribe(ctx, dservice.TranscriptionRequest{
		Audio: dservice.Media{MediaType: mediaType, Data: raw},
	})
	if err != nil {
		// A provider that refuses the audio says so with a content-
		// refusal status and will refuse it every time: the model reads
		// one honest answer instead of a retryable-looking error.
		if ae := apperror.As(err); apperror.ContentRefusalStatus(ae.StatusCode()) {
			return dservice.ToolResult{}, fmt.Errorf(
				"You cannot read this media: the speech-to-text model %s refused this audio (%s). Tell the owner; do not retry.",
				identity, ae.Error())
		}
		return dservice.ToolResult{}, fmt.Errorf("You cannot read this media: %w", err)
	}
	if strings.TrimSpace(text) == "" {
		return dservice.ToolResult{Text: "(no speech was heard)"}, nil
	}
	text = strings.TrimSpace(text)
	r.remember(ctx, key, text)
	return dservice.ToolResult{Text: text}, nil
}

// transcribeOffline is the offline source: the local whisper engine
// reads the audio. Its identity names engine, model, and language so a
// settings change is a cache miss, never a stale transcript.
func (r mediaRoute) transcribeOffline(ctx context.Context, mediaType string, raw []byte) (dservice.ToolResult, error) {
	key := transcriptionKey(raw, r.offlineIdentity())
	if text, ok := r.cached(ctx, key); ok {
		return dservice.ToolResult{Text: text}, nil
	}
	text, err := r.media.Offline.Transcribe(ctx, dservice.OfflineTranscriptionRequest{
		Audio: dservice.Media{MediaType: mediaType, Data: raw},
	})
	if err != nil {
		return dservice.ToolResult{}, fmt.Errorf("You cannot read this media: %w", err)
	}
	if strings.TrimSpace(text) == "" {
		return dservice.ToolResult{Text: "(no speech was heard)"}, nil
	}
	text = strings.TrimSpace(text)
	r.remember(ctx, key, text)
	return dservice.ToolResult{Text: text}, nil
}

// offlineIdentity names the offline reader for the cache key; an
// unnameable engine is the explicit unknown marker, like the cloud one.
func (r mediaRoute) offlineIdentity() string {
	if id := r.media.Offline.Identity(); strings.TrimSpace(id) != "" {
		return strings.TrimSpace(id)
	}
	return unknownIdentity
}

// cached reads one room's stored answer. An unreadable entry is a cold
// cache: describe the image again rather than fail a call the owner asked for.
func (r mediaRoute) cached(ctx context.Context, key string) (string, bool) {
	convID := dservice.ConversationID(ctx)
	if convID == "" || r.media.Descriptions == nil {
		return "", false
	}
	text, ok, err := r.media.Descriptions.Get(convID, key)
	return text, ok && err == nil
}

// remember stores the answer for this room. A cache that cannot write is a
// cold cache, not a failed description.
func (r mediaRoute) remember(ctx context.Context, key, text string) {
	convID := dservice.ConversationID(ctx)
	if convID == "" || r.media.Descriptions == nil {
		return
	}
	_ = r.media.Descriptions.Put(convID, key, text)
}

// transcriptionKey fingerprints one transcript: the audio bytes, the reader's
// identity, and the prompt version. A transcript belongs to the model that
// produced it — the same audio read by another model is another answer — so
// the identity rides the key; an unknown reader is the explicit
// "unknown" marker, never a key that silently omits the field.
func transcriptionKey(content []byte, identity string) string {
	sum := sha256.New()
	sum.Write(content)
	sum.Write([]byte("\x00transcribe\x00" + identity + "\x00" + descriptionPromptVersion))
	return hex.EncodeToString(sum.Sum(nil))
}

// unknownIdentity marks a transcript whose reader could not be named. It
// starts with NUL so no real identity — a trimmed "provider/model" — can ever
// equal it, and the key still carries an explicit marker instead of omitting
// the field. A plausible-looking sentinel ("unknown") would be a trap for the
// next implementation: a model or provider may well be named that.
const unknownIdentity = "\x00unknown"

// descriptionKey fingerprints one description: the image bytes, the model
// that read it, and the prompt version that asked. A changed model or prompt
// is a miss, never a stale answer.
func descriptionKey(content []byte, providerID, modelID string) string {
	sum := sha256.New()
	sum.Write(content)
	sum.Write([]byte("\x00" + providerID + "\x00" + modelID + "\x00" + descriptionPromptVersion))
	return hex.EncodeToString(sum.Sum(nil))
}

// readRest reads at most limit more bytes from f; a payload over the cap is
// reported, never truncated silently.
func readRest(prefix []byte, f io.Reader, limit int64) ([]byte, error) {
	rest, err := io.ReadAll(io.LimitReader(f, limit+1-int64(len(prefix))))
	if err != nil {
		return nil, err
	}
	if int64(len(prefix))+int64(len(rest)) > limit {
		return nil, fmt.Errorf("the payload exceeds the %d MiB limit", limit>>20)
	}
	return append(append([]byte{}, prefix...), rest...), nil
}
