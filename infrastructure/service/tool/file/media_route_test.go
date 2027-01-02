package toolfile

import (
	"context"
	"errors"
	"fmt"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	"github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
	coredescription "github.com/jahrulnr/nusashell/infrastructure/service/core/description"
)

// visionStub is the vision bridge without Settings or a provider repository:
// it answers a scripted reading and resolution and records what was resolved,
// so a refusal can prove nothing was loaded.
type visionStub struct {
	reading  service.VisionReading
	target   service.VisionTarget
	resolved []string
}

func (v *visionStub) ReadSettings(context.Context) (service.VisionReading, error) {
	return v.reading, nil
}

func (v *visionStub) ResolveModel(_ context.Context, providerID, modelID string) (service.VisionTarget, error) {
	v.resolved = append(v.resolved, providerID+"/"+modelID)
	return v.target, nil
}

// visionText is the text adapter a resolved target points at: it records what
// the vision model was shown and answers with a scripted description.
type visionText struct {
	calls int
	seen  []entity.Message
	reply string
}

func (v *visionText) Send(_ context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ string, _ string, _ entity.Model, _ event.TurnEventHandler) (entity.TextReply, error) {
	v.calls++
	v.seen = append([]entity.Message(nil), conv.Messages()...)
	answer, err := entity.NewMessage(enum.RoleAssistant, v.reply)
	if err != nil {
		return entity.TextReply{}, err
	}
	return entity.TextReply{Message: &answer}, nil
}

// scriptedTranscriber answers the audio branch: it records the request and
// replies with a scripted transcript.
type scriptedTranscriber struct {
	calls       int
	seen        []service.TranscriptionRequest
	text        string
	err         error
	identity    string
	identityErr error
}

func (s *scriptedTranscriber) Identity(context.Context) (string, error) {
	if s.identityErr != nil {
		return "", s.identityErr
	}
	return s.identity, nil
}

func (s *scriptedTranscriber) Transcribe(_ context.Context, req service.TranscriptionRequest) (string, error) {
	s.calls++
	s.seen = append(s.seen, req)
	if s.err != nil {
		return "", s.err
	}
	return s.text, nil
}

// mp3Fixture is enough of an ID3 header for the sniffer to call it audio.
var mp3Fixture = []byte("ID3\x04\x00\x00\x00\x00\x00\x00")

// mp4Fixture is enough of an ISO-BMFF header for the sniffer to call it video.
var mp4Fixture = []byte("\x00\x00\x00\x18ftypmp42\x00\x00\x00\x00mp42isom")

// describerStub scripts the description adapter's answer — including the
// provider refusal the media route must translate into a final answer.
type describerStub struct {
	text string
	err  error
}

func (d describerStub) Describe(context.Context, *aggregate.Provider, string, string, entity.Model, service.Media, string) (string, error) {
	return d.text, d.err
}

// memDescriptions is the media-description port over a map, one namespace per
// conversation — the real store's isolation rule without a disk.
type memDescriptions struct {
	rooms map[string]map[string]string
}

func (m *memDescriptions) Get(convID, key string) (string, bool, error) {
	text, ok := m.rooms[convID][key]
	return text, ok, nil
}

func (m *memDescriptions) Put(convID, key, text string) error {
	if m.rooms[convID] == nil {
		m.rooms[convID] = map[string]string{}
	}
	m.rooms[convID][key] = text
	return nil
}

func (m *memDescriptions) Purge(convID string) error { delete(m.rooms, convID); return nil }
func (m *memDescriptions) PurgeAll() error           { clear(m.rooms); return nil }

// mediaHarness wires both file readers over one workspace and a scripted
// vision bridge, so a test can drive the same file through either name.
type mediaHarness struct {
	media       MediaDeps
	vision      *visionStub
	text        *visionText
	transcriber *scriptedTranscriber
	cache       *memDescriptions
	root        string
}

func newMediaHarness(t *testing.T) *mediaHarness {
	t.Helper()
	root := t.TempDir()
	prov, err := aggregate.NewProvider("vision-prov", "stub", "http://unused", enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	model, err := entity.NewModel("vision-model")
	if err != nil {
		t.Fatal(err)
	}
	model.SetInputModalities([]enum.Modality{enum.ModalityText, enum.ModalityImage})
	text := &visionText{reply: "A terminal shows the failing test and its stack trace."}
	vision := &visionStub{
		reading: service.VisionReading{ProviderID: "vision-prov", ModelID: "vision-model", Consent: true},
		target:  service.VisionTarget{Provider: &prov, Model: model, Service: text},
	}
	cache := &memDescriptions{rooms: map[string]map[string]string{}}
	transcriber := &scriptedTranscriber{text: "halo, ini rekaman rapat.", identity: "speech-prov/whisper-large"}
	return &mediaHarness{
		media:       MediaDeps{Descriptions: cache, Vision: vision, Describer: coredescription.New(map[enum.Style]service.TextModelService{enum.StyleCompletion: text}), Transcriber: transcriber},
		vision:      vision,
		text:        text,
		transcriber: transcriber,
		cache:       cache,
		root:        root,
	}
}

func (h *mediaHarness) readMedia(t *testing.T) service.Tool {
	t.Helper()
	tool, err := NewReadMediaTool(repoworkspace.NewLocal(), h.root, h.media)
	if err != nil {
		t.Fatal(err)
	}
	return tool
}

func (h *mediaHarness) readFileTool(t *testing.T) service.Tool {
	t.Helper()
	tool, err := NewFileReadTool(repoworkspace.NewLocal(), h.root, h.media)
	if err != nil {
		t.Fatal(err)
	}
	return tool
}

func (h *mediaHarness) write(t *testing.T, name string, data []byte) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(h.root, name), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// ctx carries the conversation and the turn model's declared modalities —
// the harness's whole answer to "can this model see?".
func (h *mediaHarness) ctx(convID string, mods ...enum.Modality) context.Context {
	model := entity.Model{}
	model.SetInputModalities(mods)
	return h.ctxModel(convID, model)
}

// ctxModel binds an explicit turn model — declared modalities and proven
// refusals alike — for cases the mods shorthand cannot express.
func (h *mediaHarness) ctxModel(convID string, model entity.Model) context.Context {
	ctx := service.WithConversationID(service.WithWorkspaceDir(context.Background(), h.root), convID)
	return service.WithModelInputs(ctx, model)
}

func runMedia(t *testing.T, tool service.Tool, ctx context.Context, input string) (service.ToolResult, error) {
	t.Helper()
	tc, err := entity.NewToolCall("call_1", tool.Schema().Name(), input, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	return tool.Execute(ctx, tc, nil)
}

// A model that declares image input gets the file attached, exactly as
// before the bridge existed — no vision call, no description.
func TestReadMediaAttachesForAVisionModel(t *testing.T) {
	h := newMediaHarness(t)
	h.write(t, "shot.png", pngFixture)

	res, err := runMedia(t, h.readMedia(t), h.ctx("c1", enum.ModalityText, enum.ModalityImage), `{"path":"shot.png"}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Attachments) != 1 || res.Attachments[0].Modality() != enum.ModalityImage {
		t.Fatalf("attachments = %+v, want the image", res.Attachments)
	}
	if h.text.calls != 0 {
		t.Fatalf("vision model called %d times for a model that can see", h.text.calls)
	}
	if len(h.vision.resolved) != 0 {
		t.Fatalf("resolved %v for a model that can see", h.vision.resolved)
	}
}

// A model that declares text-only input gets the image described, on the model
// models.vision names, with the file and its name reaching that model.
func TestReadMediaDescribesForABlindModelWithConsent(t *testing.T) {
	h := newMediaHarness(t)
	h.write(t, "shot.png", pngFixture)

	res, err := runMedia(t, h.readMedia(t), h.ctx("c1", enum.ModalityText), `{"path":"shot.png"}`)
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != h.text.reply {
		t.Fatalf("result = %q, want the vision model's description", res.Text)
	}
	if len(res.Attachments) != 0 {
		t.Fatalf("a description is text, got %d attachments", len(res.Attachments))
	}
	if h.text.calls != 1 {
		t.Fatalf("vision model calls = %d, want 1", h.text.calls)
	}
	if len(h.vision.resolved) != 1 || h.vision.resolved[0] != "vision-prov/vision-model" {
		t.Fatalf("resolved %v, want the models.vision assignment", h.vision.resolved)
	}
	seen := h.text.seen
	if len(seen) != 1 || seen[0].Content() != descriptionPrompt {
		t.Fatalf("vision call saw %#v, want the describe prompt", seen)
	}
	atts := seen[0].Attachments()
	if len(atts) != 1 || atts[0].Modality() != enum.ModalityImage || atts[0].Name() != "shot.png" {
		t.Fatalf("vision call carried %+v, want the named image", atts)
	}
}

// Consent gates the describe branch: without it the file never leaves, and the
// refusal names the switch and the model that would have read it.
func TestReadMediaRefusesWhenConsentIsOff(t *testing.T) {
	h := newMediaHarness(t)
	h.write(t, "shot.png", pngFixture)
	h.vision.reading.Consent = false

	_, err := runMedia(t, h.readMedia(t), h.ctx("c1", enum.ModalityText), `{"path":"shot.png"}`)
	if err == nil {
		t.Fatal("read_media sent a file without consent")
	}
	for _, want := range []string{"sending files to vision-prov / vision-model is off", "media.reading_consent", "image and video descriptions and audio transcripts"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("refusal %q does not mention %q", err, want)
		}
	}
	if h.text.calls != 0 {
		t.Fatalf("vision model called %d times without consent", h.text.calls)
	}
	if len(h.vision.resolved) != 0 {
		t.Fatalf("resolved %v before consent — the tool must refuse before loading a provider", h.vision.resolved)
	}
}

// A turn whose context carries no modality list keeps the behaviour that
// predates the bridge: attach, and let the encoder degrade the attachment
// afterwards. The fallback is deliberate — a wiring bug must land here, not in
// a silent refusal.
func TestReadMediaFallsBackToAttachingWithoutCapabilityOnContext(t *testing.T) {
	h := newMediaHarness(t)
	h.write(t, "shot.png", pngFixture)

	res, err := runMedia(t, h.readMedia(t), h.ctx("c1"), `{"path":"shot.png"}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Attachments) != 1 {
		t.Fatalf("attachments = %d, want the fallback to attach", len(res.Attachments))
	}
	if h.text.calls != 0 || len(h.vision.resolved) != 0 {
		t.Fatalf("the fallback touched the vision bridge: calls=%d resolved=%v", h.text.calls, h.vision.resolved)
	}
}

// The description comes back as text — never as an attachment, so it cannot
// count toward the serving's image cap or appear as a file in the transcript.
func TestDescriptionIsTextAndNeverAnAttachment(t *testing.T) {
	h := newMediaHarness(t)
	h.write(t, "shot.png", pngFixture)

	res, err := runMedia(t, h.readMedia(t), h.ctx("c1", enum.ModalityText), `{"path":"shot.png"}`)
	if err != nil {
		t.Fatal(err)
	}
	if res.Text == "" || len(res.Attachments) != 0 {
		t.Fatalf("result = %+v, want text and no attachments", res)
	}
}

// A description is cached per conversation, keyed by the image and the model:
// the same file is described once in a room, another room never reuses it, and
// another model reads it again.
func TestDescriptionCacheIsPerConversation(t *testing.T) {
	h := newMediaHarness(t)
	h.write(t, "shot.png", pngFixture)
	tool := h.readMedia(t)

	for range 2 {
		res, err := runMedia(t, tool, h.ctx("room-a", enum.ModalityText), `{"path":"shot.png"}`)
		if err != nil {
			t.Fatal(err)
		}
		if res.Text != h.text.reply {
			t.Fatalf("result = %q, want the cached description", res.Text)
		}
	}
	if h.text.calls != 1 {
		t.Fatalf("vision model calls = %d for one image in one room, want 1", h.text.calls)
	}
	if _, err := runMedia(t, tool, h.ctx("room-b", enum.ModalityText), `{"path":"shot.png"}`); err != nil {
		t.Fatal(err)
	}
	if h.text.calls != 2 {
		t.Fatalf("vision model calls = %d after another room, want a fresh send", h.text.calls)
	}
	if _, err := runMedia(t, tool, h.ctx("room-a", enum.ModalityText), `{"path":"shot.png"}`); err != nil {
		t.Fatal(err)
	}
	if h.text.calls != 2 {
		t.Fatalf("vision model calls = %d, want the first room's cache hit", h.text.calls)
	}
}

// The name the encoder's placeholder prints is the tool's own: one constant,
// so the pointer cannot drift from the registration.
func TestMediaReaderNameIsReadMedia(t *testing.T) {
	if ReadMediaToolName != "read_media" {
		t.Fatalf("ReadMediaToolName = %q, want read_media", ReadMediaToolName)
	}
	h := newMediaHarness(t)
	if got := h.readMedia(t).Schema().Name(); got != ReadMediaToolName {
		t.Fatalf("schema name = %q, want %q", got, ReadMediaToolName)
	}
}

// The vision role must name a model that accepts images: describing for a
// blind model with a blind reader would only move the blindness.
func TestVisionModelMustAcceptImages(t *testing.T) {
	h := newMediaHarness(t)
	h.write(t, "shot.png", pngFixture)
	h.vision.target.Model.SetInputModalities([]enum.Modality{enum.ModalityText})

	_, err := runMedia(t, h.readMedia(t), h.ctx("c1", enum.ModalityText), `{"path":"shot.png"}`)
	if err == nil || !strings.Contains(err.Error(), "does not accept image") || !strings.Contains(err.Error(), "vision-model") {
		t.Fatalf("refusal = %v, want the capability gap named", err)
	}
	if h.text.calls != 0 {
		t.Fatalf("vision model called %d times for a model that cannot take images", h.text.calls)
	}
}

// countingWorkspace counts how many times a tool opens a room root — one read
// resolves the path once, so a payload is judged and served through the same
// handle.
type countingWorkspace struct {
	drepo.Workspace
	mu    sync.Mutex
	opens int
}

func (c *countingWorkspace) Open(ctx context.Context, dir string) (drepo.WorkspaceSession, error) {
	c.mu.Lock()
	c.opens++
	c.mu.Unlock()
	return c.Workspace.Open(ctx, dir)
}

func (c *countingWorkspace) opened() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.opens
}

// A non-text payload is resolved once: the tool that sniffs it hands the same
// open file to the media route instead of opening the path a second time.
func TestReadFileResolvesThePathOnce(t *testing.T) {
	h := newMediaHarness(t)
	h.write(t, "shot.png", pngFixture)
	store := &countingWorkspace{Workspace: repoworkspace.NewLocal()}
	tool, err := NewFileReadTool(store, h.root, h.media)
	if err != nil {
		t.Fatal(err)
	}
	res, err := runMedia(t, tool, h.ctx("c1", enum.ModalityText, enum.ModalityImage), `{"path":"shot.png"}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Attachments) != 1 {
		t.Fatalf("result = %+v, want the image", res)
	}
	if got := store.opened(); got != 1 {
		t.Fatalf("the payload was resolved %d times, want one read", got)
	}
}

// read_file and read_media sniff the same window, so a payload that turns out
// not to be text is not a mistake: read_file routes it exactly as read_media
// would instead of answering with a redirect the model has to act on.
func TestReadFileAttachesNonText(t *testing.T) {
	h := newMediaHarness(t)
	h.write(t, "shot.png", pngFixture)

	res, err := runMedia(t, h.readFileTool(t), h.ctx("c1", enum.ModalityText, enum.ModalityImage), `{"path":"shot.png"}`)
	if err != nil {
		t.Fatalf("read_file refused a non-text payload: %v", err)
	}
	if len(res.Attachments) != 1 || res.Attachments[0].Modality() != enum.ModalityImage {
		t.Fatalf("attachments = %+v, want the image", res.Attachments)
	}
}

// The routed payload comes from the handle the tool already opened: the file is
// gone from disk by the time the route runs, and the bytes still cross. A second
// open would resolve a path that no longer holds what was judged.
func TestRoutedPayloadComesFromTheOpenHandle(t *testing.T) {
	h := newMediaHarness(t)
	h.write(t, "shot.png", pngFixture)
	path := filepath.Join(h.root, "shot.png")
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	prefix := make([]byte, 512)
	n, err := io.ReadFull(f, prefix)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	tc, err := entity.NewToolCall("call_1", "read_file", `{"path":"shot.png"}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	tool := h.readFileTool(t).(*FileReadTool)
	res, err := tool.route.attachOrReadOpen(h.ctx("c1", enum.ModalityText, enum.ModalityImage), tc, path, "file://"+path, f, info.Size(), prefix[:n])
	if err != nil {
		t.Fatalf("a payload read from the open handle was refused: %v", err)
	}
	if len(res.Attachments) != 1 || res.Attachments[0].Modality() != enum.ModalityImage {
		t.Fatalf("result = %+v, want the image from the handle", res)
	}
}

// The cross-routing carries the capability decision too: a blind model reading
// a PNG through read_file gets the same description it would get through
// read_media.
func TestReadFileDescribesForABlindModel(t *testing.T) {
	h := newMediaHarness(t)
	h.write(t, "shot.png", pngFixture)

	res, err := runMedia(t, h.readFileTool(t), h.ctx("c1", enum.ModalityText), `{"path":"shot.png"}`)
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != h.text.reply || len(res.Attachments) != 0 {
		t.Fatalf("result = %+v, want the description text", res)
	}
}

// And the other direction: read_media on text renders it the way read_file
// does, so neither name can be the wrong choice.
func TestReadMediaReturnsText(t *testing.T) {
	h := newMediaHarness(t)
	h.write(t, "notes.txt", []byte("alpha\nbeta\n"))

	res, err := runMedia(t, h.readMedia(t), h.ctx("c1", enum.ModalityText), `{"path":"notes.txt"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Text, "alpha") || !strings.Contains(res.Text, "beta") || len(res.Attachments) != 0 {
		t.Fatalf("result = %+v, want the text and no attachment", res)
	}
}

// Audio follows the same pattern as images: a model that accepts it gets the
// file attached, and a model that cannot gets the transcript — under the same
// send consent, not a second switch.
func TestReadMediaTranscribesForABlindModelWithConsent(t *testing.T) {
	h := newMediaHarness(t)
	h.write(t, "meeting.mp3", mp3Fixture)

	res, err := runMedia(t, h.readMedia(t), h.ctx("c1", enum.ModalityText), `{"path":"meeting.mp3"}`)
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != h.transcriber.text || len(res.Attachments) != 0 {
		t.Fatalf("result = %+v, want the transcript as text", res)
	}
	if h.transcriber.calls != 1 {
		t.Fatalf("transcription calls = %d, want 1", h.transcriber.calls)
	}
	if seen := h.transcriber.seen[0].Audio; seen.MediaType != "audio/mpeg" || len(seen.Data) != len(mp3Fixture) {
		t.Fatalf("transcriber saw %+v, want the audio bytes", seen)
	}
}

// The audio branch sits under the same switch as the image branch: with it off
// the file never leaves, and the refusal names the switch and what it covers.
func TestReadMediaRefusesTranscriptionWithoutConsent(t *testing.T) {
	h := newMediaHarness(t)
	h.write(t, "meeting.mp3", mp3Fixture)
	h.vision.reading.Consent = false

	_, err := runMedia(t, h.readMedia(t), h.ctx("c1", enum.ModalityText), `{"path":"meeting.mp3"}`)
	if err == nil {
		t.Fatal("read_media transcribed audio without consent")
	}
	for _, want := range []string{"sending audio to the transcription model is off", "media.reading_consent", "audio transcripts"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("refusal %q does not mention %q", err, want)
		}
	}
	if h.transcriber.calls != 0 {
		t.Fatalf("transcriber called %d times without consent", h.transcriber.calls)
	}
}

// A model that declares audio input gets the audio attached — no transcription,
// no consent needed for a file that never leaves the machine.
func TestReadMediaAttachesAudioForAnAudioCapableModel(t *testing.T) {
	h := newMediaHarness(t)
	h.write(t, "meeting.mp3", mp3Fixture)

	res, err := runMedia(t, h.readMedia(t), h.ctx("c1", enum.ModalityText, enum.ModalityAudio), `{"path":"meeting.mp3"}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Attachments) != 1 || res.Attachments[0].Modality() != enum.ModalityAudio {
		t.Fatalf("attachments = %+v, want the audio", res.Attachments)
	}
	if h.transcriber.calls != 0 {
		t.Fatalf("transcriber called %d times for a model that can hear", h.transcriber.calls)
	}
}

// A transcript belongs to the model that produced it: switching the
// transcription role is a cache miss, never the previous reader's words.
func TestTranscriptionCacheIsPerModel(t *testing.T) {
	h := newMediaHarness(t)
	h.write(t, "meeting.mp3", mp3Fixture)
	tool := h.readMedia(t)

	for range 2 {
		if _, err := runMedia(t, tool, h.ctx("room-a", enum.ModalityText), `{"path":"meeting.mp3"}`); err != nil {
			t.Fatal(err)
		}
	}
	if h.transcriber.calls != 1 {
		t.Fatalf("transcription calls = %d for one file in one room, want 1", h.transcriber.calls)
	}

	h.transcriber.identity = "speech-prov/whisper-small"
	if _, err := runMedia(t, tool, h.ctx("room-a", enum.ModalityText), `{"path":"meeting.mp3"}`); err != nil {
		t.Fatal(err)
	}
	if h.transcriber.calls != 2 {
		t.Fatalf("transcription calls = %d after switching the model, want a fresh send", h.transcriber.calls)
	}
}

// The audio ladder's cloud rung runs only when the transcription role is
// set — an empty or unreadable identity means no role, so the cloud
// transcriber is never called and the rung falls through.
func TestTranscriptionSkipsCloudWhenRoleUnset(t *testing.T) {
	h := newMediaHarness(t)
	h.write(t, "meeting.mp3", mp3Fixture)
	tool := h.readMedia(t)
	run := func() error {
		t.Helper()
		_, err := runMedia(t, tool, h.ctx("room-a", enum.ModalityText), `{"path":"meeting.mp3"}`)
		return err
	}

	h.transcriber.identity = ""
	err := run()
	if err == nil || !strings.Contains(err.Error(), "no speech-to-text is set — pick a model in Settings → Models") {
		t.Fatalf("audio read with no transcription role and no offline engine: %v", err)
	}
	if h.transcriber.calls != 0 {
		t.Fatalf("cloud transcriber called %d times with the role unset", h.transcriber.calls)
	}

	h.transcriber.identityErr = errors.New("settings unreadable")
	err = run()
	if err == nil || !strings.Contains(err.Error(), "no speech-to-text is set") {
		t.Fatalf("audio read with an unreadable role and no offline engine: %v", err)
	}
	if h.transcriber.calls != 0 {
		t.Fatalf("cloud transcriber called %d times with an unreadable role", h.transcriber.calls)
	}
}

// scriptedOffline answers the offline rung: it records the request and
// replies with a scripted transcript.
type scriptedOffline struct {
	broken    string // why an installed engine cannot run
	calls     int
	seen      []service.OfflineTranscriptionRequest
	text      string
	err       error
	available bool
	identity  string
}

func (s *scriptedOffline) Transcribe(_ context.Context, req service.OfflineTranscriptionRequest) (string, error) {
	s.calls++
	s.seen = append(s.seen, req)
	if s.err != nil {
		return "", s.err
	}
	return s.text, nil
}

func (s *scriptedOffline) Identity() string {
	if s.identity == "" {
		return ""
	}
	return s.identity
}

func (s *scriptedOffline) Available() (bool, string) { return s.available, s.broken }

// With no cloud role set, the offline engine is the rung — and it needs
// no send consent, because nothing leaves the machine.
func TestReadMediaTranscribesOfflineWhenRoleUnset(t *testing.T) {
	h := newMediaHarness(t)
	h.transcriber.identity = ""
	h.vision.reading.Consent = false // offline sends nothing; consent is moot
	offline := &scriptedOffline{available: true, identity: "offline/whisper/ggml-small", text: "teks lokal"}
	h.media.Offline = offline
	h.write(t, "meeting.mp3", mp3Fixture)

	res, err := runMedia(t, h.readMedia(t), h.ctx("c1", enum.ModalityText), `{"path":"meeting.mp3"}`)
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "teks lokal" || len(res.Attachments) != 0 {
		t.Fatalf("result = %+v, want the offline transcript", res)
	}
	if offline.calls != 1 || h.transcriber.calls != 0 {
		t.Fatalf("offline calls = %d, cloud calls = %d", offline.calls, h.transcriber.calls)
	}
	if seen := offline.seen[0].Audio; seen.MediaType != "audio/mpeg" || len(seen.Data) != len(mp3Fixture) {
		t.Fatalf("offline engine saw %+v, want the audio bytes", seen)
	}
}

// The cloud rung wins when its role is set — offline is only the fallback.
func TestReadMediaPrefersCloudOverOffline(t *testing.T) {
	h := newMediaHarness(t)
	offline := &scriptedOffline{available: true, identity: "offline/whisper/ggml-small", text: "teks lokal"}
	h.media.Offline = offline
	h.write(t, "meeting.mp3", mp3Fixture)

	res, err := runMedia(t, h.readMedia(t), h.ctx("c1", enum.ModalityText), `{"path":"meeting.mp3"}`)
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != h.transcriber.text {
		t.Fatalf("result = %q, want the cloud transcript", res.Text)
	}
	if h.transcriber.calls != 1 || offline.calls != 0 {
		t.Fatalf("cloud calls = %d, offline calls = %d", h.transcriber.calls, offline.calls)
	}
}

// An offline transcript is cached under the offline reader's identity:
// the same audio read twice transcribes once, and a changed engine
// selection is a miss, never a stale transcript.
func TestOfflineTranscriptionCacheIsPerIdentity(t *testing.T) {
	h := newMediaHarness(t)
	h.transcriber.identity = ""
	offline := &scriptedOffline{available: true, identity: "offline/whisper/ggml-small", text: "teks"}
	h.media.Offline = offline
	h.write(t, "meeting.mp3", mp3Fixture)
	tool := h.readMedia(t)
	run := func() {
		t.Helper()
		if _, err := runMedia(t, tool, h.ctx("room-a", enum.ModalityText), `{"path":"meeting.mp3"}`); err != nil {
			t.Fatal(err)
		}
	}

	run()
	run()
	if offline.calls != 1 {
		t.Fatalf("offline calls = %d for one file in one room, want 1", offline.calls)
	}
	offline.identity = "offline/whisper/ggml-tiny"
	run()
	if offline.calls != 2 {
		t.Fatalf("offline calls = %d after switching the model, want a fresh run", offline.calls)
	}
}

// B-023: a voice note must not be refused as an unreadable "file". Both doors
// sniff through one rule, so a .m4a the transcription role can read routes as
// audio — an attachment for a model that takes audio, a transcript otherwise.
func TestReadRoutesM4aAsAudio(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "test", "media", "audio.m4a"))
	if err != nil {
		t.Skip("fixture missing:", err)
	}
	h := newMediaHarness(t)
	h.write(t, "voice.m4a", raw)

	// A model that takes audio gets the file attached, named as audio.
	res, err := runMedia(t, h.readMedia(t), h.ctx("c1", enum.ModalityText, enum.ModalityAudio), `{"path":"voice.m4a"}`)
	if err != nil {
		t.Fatalf("read_media refused an m4a voice note: %v", err)
	}
	if len(res.Attachments) != 1 || res.Attachments[0].Modality() != enum.ModalityAudio || res.Attachments[0].MediaType() != "audio/mp4" {
		t.Fatalf("attachments = %+v, want the audio/mp4 voice note", res.Attachments)
	}

	// A model that cannot hear it reads it through the transcription role.
	res, err = runMedia(t, h.readMedia(t), h.ctx("c2", enum.ModalityText), `{"path":"voice.m4a"}`)
	if err != nil {
		t.Fatalf("read_media refused to transcribe an m4a: %v", err)
	}
	if res.Text != h.transcriber.text || h.transcriber.calls != 1 {
		t.Fatalf("result = %q calls = %d, want the transcript", res.Text, h.transcriber.calls)
	}
	if seen := h.transcriber.seen[0].Audio; seen.MediaType != "audio/mp4" {
		t.Fatalf("transcriber saw %q, want audio/mp4", seen.MediaType)
	}

	// And through read_file, the door QA used.
	res, err = runMedia(t, h.readFileTool(t), h.ctx("c3", enum.ModalityText, enum.ModalityAudio), `{"path":"voice.m4a"}`)
	if err != nil {
		t.Fatalf("read_file refused an m4a voice note: %v", err)
	}
	if len(res.Attachments) != 1 || res.Attachments[0].Modality() != enum.ModalityAudio {
		t.Fatalf("read_file attachments = %+v, want the audio", res.Attachments)
	}

	// The exact QA reproduction: read_file on a blind model with the
	// transcription role set — a transcript, never "nothing can hand file".
	res, err = runMedia(t, h.readFileTool(t), h.ctx("c4", enum.ModalityText), `{"path":"voice.m4a"}`)
	if err != nil {
		t.Fatalf("read_file refused to transcribe an m4a: %v", err)
	}
	if res.Text != h.transcriber.text || h.transcriber.calls != 2 {
		t.Fatalf("result = %q calls = %d, want the transcript", res.Text, h.transcriber.calls)
	}
}

// An .mp4 stays video: the extension rule fixes only the audio-only MPEG-4
// container, never the video one.
func TestReadKeepsMp4AsVideo(t *testing.T) {
	h := newMediaHarness(t)
	h.write(t, "clip.mp4", []byte("\x00\x00\x00\x18ftypmp42\x00\x00\x00\x00mp42isom"))

	res, err := runMedia(t, h.readMedia(t), h.ctx("c1", enum.ModalityText, enum.ModalityVideo), `{"path":"clip.mp4"}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Attachments) != 1 || res.Attachments[0].Modality() != enum.ModalityVideo || res.Attachments[0].MediaType() != "video/mp4" {
		t.Fatalf("attachments = %+v, want the video", res.Attachments)
	}

	// A blind model is told video — not mistaken for audio and transcribed.
	_, err = runMedia(t, h.readMedia(t), h.ctx("c2", enum.ModalityText), `{"path":"clip.mp4"}`)
	if err == nil || !strings.Contains(err.Error(), "video") {
		t.Fatalf("refusal = %v, want the video modality named", err)
	}
	if h.transcriber.calls != 0 {
		t.Fatalf("transcriber called %d times for a video", h.transcriber.calls)
	}
}

// An Ogg stream is audio unless its name says .ogv — the one place the
// extension, not the bytes, tells the two apart.
func TestReadTellsOggAudioFromOggVideo(t *testing.T) {
	ogg := []byte("OggS\x00\x02\x00\x00\x00\x00\x00\x00\x00\x00")
	h := newMediaHarness(t)
	h.write(t, "voice.ogg", ogg)
	h.write(t, "clip.ogv", ogg)

	res, err := runMedia(t, h.readMedia(t), h.ctx("c1", enum.ModalityText, enum.ModalityAudio), `{"path":"voice.ogg"}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Attachments) != 1 || res.Attachments[0].MediaType() != "audio/ogg" {
		t.Fatalf("attachments = %+v, want audio/ogg", res.Attachments)
	}
	res, err = runMedia(t, h.readMedia(t), h.ctx("c2", enum.ModalityText, enum.ModalityVideo), `{"path":"clip.ogv"}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Attachments) != 1 || res.Attachments[0].MediaType() != "video/ogg" {
		t.Fatalf("attachments = %+v, want video/ogg", res.Attachments)
	}
}

// The containers the byte sniffer misses (aac, flac) route as audio too, so a
// blind model transcribes them instead of meeting "nothing can hand file".
func TestReadRoutesAacAndFlacAsAudio(t *testing.T) {
	h := newMediaHarness(t)
	h.write(t, "voice.aac", []byte{0xFF, 0xF1, 0x50, 0x80, 0x00, 0x1F, 0xFC})
	h.write(t, "voice.flac", []byte("fLaC\x00\x00\x00\x22"))

	for _, room := range []string{"room-aac", "room-flac"} {
		name := "voice.aac"
		if room == "room-flac" {
			name = "voice.flac"
		}
		if _, err := runMedia(t, h.readMedia(t), h.ctx(room, enum.ModalityText), `{"path":"`+name+`"}`); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if h.transcriber.calls != 2 {
		t.Fatalf("transcription calls = %d, want one per container", h.transcriber.calls)
	}
	if got := h.transcriber.seen[0].Audio.MediaType; got != "audio/aac" {
		t.Fatalf("aac media type = %q", got)
	}
	if got := h.transcriber.seen[1].Audio.MediaType; got != "audio/flac" {
		t.Fatalf("flac media type = %q", got)
	}
}

// Text keeps its own path through both doors: the shared sniffer must not make
// a document look like media.
func TestReadKeepsTextOnTheTextPath(t *testing.T) {
	h := newMediaHarness(t)
	h.write(t, "notes.txt", []byte("alpha\nbeta\n"))

	res, err := runMedia(t, h.readFileTool(t), h.ctx("c1", enum.ModalityText), `{"path":"notes.txt"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Text, "alpha") || len(res.Attachments) != 0 {
		t.Fatalf("read_file = %+v, want the text and no attachment", res)
	}
}

// A model that cannot take video gets the same describe path an image gets:
// the vision role reads it, under the same consent, with the video prompt —
// whether the turn model merely declares no video or the provider proved it
// refuses one.
func TestReadMediaDescribesVideoForAVisionModel(t *testing.T) {
	for _, tc := range []struct {
		name string
		ctx  func(h *mediaHarness) context.Context
	}{
		{"declared without video", func(h *mediaHarness) context.Context {
			return h.ctx("c1", enum.ModalityText)
		}},
		{"video refused by the provider", func(h *mediaHarness) context.Context {
			model := entity.Model{}
			return h.ctxModel("c1", model.RefusingInput([]enum.Modality{enum.ModalityVideo}))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newMediaHarness(t)
			h.write(t, "clip.mp4", mp4Fixture)
			h.vision.target.Model.SetInputModalities([]enum.Modality{enum.ModalityText, enum.ModalityImage, enum.ModalityVideo})

			res, err := runMedia(t, h.readMedia(t), tc.ctx(h), `{"path":"clip.mp4"}`)
			if err != nil {
				t.Fatal(err)
			}
			if res.Text != h.text.reply || len(res.Attachments) != 0 {
				t.Fatalf("result = %+v, want the vision model's description as text", res)
			}
			if h.text.calls != 1 {
				t.Fatalf("vision model calls = %d, want 1", h.text.calls)
			}
			seen := h.text.seen
			if len(seen) != 1 || seen[0].Content() != videoDescriptionPrompt {
				t.Fatalf("vision call saw %q, want the video describe prompt", seen[0].Content())
			}
			atts := seen[0].Attachments()
			if len(atts) != 1 || atts[0].Modality() != enum.ModalityVideo || atts[0].Name() != "clip.mp4" {
				t.Fatalf("vision call carried %+v, want the named video", atts)
			}
		})
	}
}

// The vision model must declare the video's modality: describing for a
// vision model that takes images only moves the blindness, so the answer
// names the gap and nothing is sent.
func TestReadMediaVideoNeedsAVideoCapableVisionModel(t *testing.T) {
	h := newMediaHarness(t)
	h.write(t, "clip.mp4", mp4Fixture)

	_, err := runMedia(t, h.readMedia(t), h.ctx("c1", enum.ModalityText), `{"path":"clip.mp4"}`)
	if err == nil {
		t.Fatal("read_media described video for an image-only vision model")
	}
	for _, want := range []string{"does not accept video", "vision-model", "vision-prov"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("refusal %q does not mention %q", err, want)
		}
	}
	if h.text.calls != 0 {
		t.Fatalf("vision model called %d times for a modality it cannot take", h.text.calls)
	}
}

// A provider that refuses the describe request — a content-refusal status,
// or the 409 a wire family that cannot carry video answers — will refuse it
// every time: the model reads one honest final answer instead of a
// retryable-looking error.
func TestReadMediaVideoProviderRefusalIsFinal(t *testing.T) {
	for _, status := range []int{400, apperror.StatusConflict} {
		t.Run(fmt.Sprintf("status %d", status), func(t *testing.T) {
			h := newMediaHarness(t)
			h.write(t, "clip.mp4", mp4Fixture)
			h.vision.target.Model.SetInputModalities([]enum.Modality{enum.ModalityText, enum.ModalityImage, enum.ModalityVideo})
			h.media.Describer = describerStub{err: apperror.New(status, "invalid media input", errors.New("refused upstream"))}

			_, err := runMedia(t, h.readMedia(t), h.ctx("c1", enum.ModalityText), `{"path":"clip.mp4"}`)
			if err == nil {
				t.Fatal("read_media retried a refused describe")
			}
			for _, want := range []string{
				"the vision model vision-model on vision-prov refused this video",
				"invalid media input",
				"Tell the owner; do not retry",
			} {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("refusal %q does not mention %q", err, want)
				}
			}
		})
	}
}

// Audio the provider proved it refuses takes the transcribe path like any
// other unreadable audio — and the vision model is never asked for it.
func TestReadMediaTranscribesAudioTheModelRefused(t *testing.T) {
	h := newMediaHarness(t)
	h.write(t, "meeting.mp3", mp3Fixture)
	model := entity.Model{}.RefusingInput([]enum.Modality{enum.ModalityAudio})

	res, err := runMedia(t, h.readMedia(t), h.ctxModel("c1", model), `{"path":"meeting.mp3"}`)
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != h.transcriber.text || len(res.Attachments) != 0 {
		t.Fatalf("result = %+v, want the transcript as text", res)
	}
	if h.transcriber.calls != 1 {
		t.Fatalf("transcription calls = %d, want 1", h.transcriber.calls)
	}
	if h.text.calls != 0 || len(h.vision.resolved) != 0 {
		t.Fatalf("the vision bridge saw audio: calls=%d resolved=%v", h.text.calls, h.vision.resolved)
	}
}
