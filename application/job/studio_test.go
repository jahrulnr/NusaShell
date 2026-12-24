package job

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	appmedia "github.com/jahrulnr/nusashell/application/media"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
)

type studioImageAdapter struct{ reqs []dservice.ImageRequest }

func (a *studioImageAdapter) GenerateImage(_ context.Context, _ *aggregate.Provider, _, _ string, _ entity.Model, req dservice.ImageRequest) ([]dservice.Media, error) {
	a.reqs = append(a.reqs, req)
	return []dservice.Media{{MediaType: "image/png", Data: []byte("png")}}, nil
}

type studioVideoAdapter struct{ reqs []dservice.VideoRequest }

func (a *studioVideoAdapter) GenerateVideo(_ context.Context, _ *aggregate.Provider, _ string, _ entity.Model, req dservice.VideoRequest, _ dservice.VideoProgress) (dservice.Media, error) {
	a.reqs = append(a.reqs, req)
	return dservice.Media{MediaType: "video/mp4", Data: []byte("mp4")}, nil
}

type studioSpeechAdapter struct{ reqs []dservice.SpeechRequest }

func (a *studioSpeechAdapter) Speak(_ context.Context, _ *aggregate.Provider, _ string, _ entity.Model, req dservice.SpeechRequest) (dservice.Media, error) {
	a.reqs = append(a.reqs, req)
	return dservice.Media{MediaType: "audio/mpeg", Data: []byte("mp3")}, nil
}

type studioMusicAdapter struct{ reqs []dservice.MusicRequest }

func (a *studioMusicAdapter) Generate(_ context.Context, _ *aggregate.Provider, _ string, _ entity.Model, req dservice.MusicRequest) (dservice.MusicResult, error) {
	a.reqs = append(a.reqs, req)
	return dservice.MusicResult{MediaType: "audio/wav", Audio: []byte("wav")}, nil
}

type studioCaps struct{}

// studioCaps answers the options and studio evidence the fixture's models
// document: the quality option every seeded binding carries, and a studio
// report covering every parameter and reference the tests send — explicit
// bound sends are revalidated against it before the adapter runs.
func (studioCaps) MediaCapabilities(_ context.Context, _ *aggregate.Provider, _ string, _ entity.Model, _ enum.ModelType, _ bool) (valueobject.MediaCapabilities, error) {
	one, four, maxDur := 1.0, 4.0, 600.0
	return valueobject.MediaCapabilities{
		Endpoints: []valueobject.MediaEndpoint{{
			Slug: "openai", Tag: "openai",
			Options: []valueobject.MediaOptionDescriptor{{Key: "quality", Kind: valueobject.MediaOptionEnum, Values: []string{"auto", "high", "low"}}},
			Studio: valueobject.StudioCapabilities{
				Parameters: map[string]valueobject.StudioParameterCapability{
					"aspectRatio": {Status: valueobject.StudioCapabilitySupported, Descriptor: valueobject.MediaOptionDescriptor{
						Key: "aspect_ratio", Kind: valueobject.MediaOptionEnum, Values: []string{"16:9", "9:16", "1:1"},
					}},
					"size": {Status: valueobject.StudioCapabilitySupported, Descriptor: valueobject.MediaOptionDescriptor{
						Key: "size", Kind: valueobject.MediaOptionEnum, Values: []string{"1024x1024", "512x512"},
					}},
					"resolution": {Status: valueobject.StudioCapabilitySupported, Descriptor: valueobject.MediaOptionDescriptor{
						Key: "resolution", Kind: valueobject.MediaOptionString,
					}},
					"count": {Status: valueobject.StudioCapabilitySupported, Descriptor: valueobject.MediaOptionDescriptor{
						Key: "n", Kind: valueobject.MediaOptionInteger, Min: &one, Max: &four,
					}},
					"duration": {Status: valueobject.StudioCapabilitySupported, Descriptor: valueobject.MediaOptionDescriptor{
						Key: "duration", Kind: valueobject.MediaOptionInteger, Min: &one, Max: &maxDur,
					}},
					"generateAudio": {Status: valueobject.StudioCapabilitySupported, Descriptor: valueobject.MediaOptionDescriptor{
						Key: "generate_audio", Kind: valueobject.MediaOptionBoolean,
					}},
				},
				References: map[string]valueobject.StudioReferenceCapability{
					"image":      {Status: valueobject.StudioCapabilitySupported, MaxCount: 16},
					"firstFrame": {Status: valueobject.StudioCapabilitySupported, MaxCount: 1},
					"lastFrame":  {Status: valueobject.StudioCapabilitySupported, MaxCount: 1},
					"audio":      {Status: valueobject.StudioCapabilitySupported, MaxCount: 4},
				},
			},
		}},
	}, nil
}

type studioFixture struct {
	deps   Deps
	images *studioImageAdapter
	videos *studioVideoAdapter
	speech *studioSpeechAdapter
	music  *studioMusicAdapter
	root   string
}

func mediaModel(t *testing.T, id string, kind enum.ModelType, quality string) entity.Model {
	t.Helper()
	m, err := entity.NewModel(id)
	if err != nil {
		t.Fatal(err)
	}
	m.SetModelType(kind)
	if quality != "" {
		opts, err := valueobject.NewMediaOptions("openai", map[string]any{"quality": quality}, nil)
		if err != nil {
			t.Fatal(err)
		}
		m.SetMediaOptions(opts)
	}
	return m
}

func newStudioFixture(t *testing.T) studioFixture {
	t.Helper()
	text := &selectionSpy{}
	d := hydrationDeps(t, text)
	workspaceRoot := t.TempDir()
	d.Environments[enum.EnvironmentLocal] = EnvironmentBundle{
		WorkspaceStore: repoworkspace.NewLocal(),
		DefaultRoot:    workspaceRoot,
		Services:       map[enum.Style]dservice.TextModelService{enum.StyleCompletion: text},
	}
	prov, err := d.Providers.Load(t.Context(), "gw1")
	if err != nil {
		t.Fatal(err)
	}
	models := prov.Models()
	for i := range models {
		if models[i].ID() == "m1" {
			models[i].SetModelType(enum.ModelTypeText)
		}
	}
	models = append(models,
		mediaModel(t, "img", enum.ModelTypeImage, "high"),
		mediaModel(t, "img2", enum.ModelTypeImage, "auto"),
		mediaModel(t, "vid", enum.ModelTypeVideo, ""),
		mediaModel(t, "tts", enum.ModelTypeSpeech, ""),
		mediaModel(t, "mus", enum.ModelTypeMusic, ""),
	)
	prov.SetModels(models)
	if err := d.Providers.Save(t.Context(), prov); err != nil {
		t.Fatal(err)
	}
	images := &studioImageAdapter{}
	videos := &studioVideoAdapter{}
	speechAdapter := &studioSpeechAdapter{}
	musicAdapter := &studioMusicAdapter{}
	d.Media = appmedia.New(d.Providers, func() (appmedia.Roles, error) { return appmedia.Roles{}, nil }, appmedia.Adapters{
		Image: images, Video: videos, Speech: speechAdapter, Music: musicAdapter, Options: studioCaps{},
	}, testCredentials{}, nil, nil)
	root := t.TempDir()
	d.StudioRoot = func() (string, error) { return root, nil }
	return studioFixture{deps: d, images: images, videos: videos, speech: speechAdapter, music: musicAdapter, root: root}
}

func sendStudioModel(t *testing.T, d Deps, convID, modelID, message string, attachments []valueobject.Attachment, opts SendOptions) error {
	t.Helper()
	j := &Send{Deps: d, Ctx: t.Context(), Receipt: NewPersistenceReceipt(), ProviderID: "gw1", ModelID: modelID, Message: message, Attachments: attachments, Opts: opts}
	j.Result = make(chan error, 1)
	j.Bind(convID, nil)
	if err := j.Execute(t.Context()); err != nil {
		return err
	}
	return <-j.Result
}

func sendStudio(t *testing.T, d Deps, message string, attachments []valueobject.Attachment, opts SendOptions) error {
	t.Helper()
	return sendStudioModel(t, d, "studio", "img", message, attachments, opts)
}

func studioParams(t *testing.T) valueobject.StudioParams {
	t.Helper()
	p, err := valueobject.NewStudioParams("16:9", "1024x1024", "", 2, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestStudioImageSendWritesOutputParamsAndSeededOptions(t *testing.T) {
	f := newStudioFixture(t)
	params := studioParams(t)
	if err := sendStudio(t, f.deps, "draw a house", nil, SendOptions{Studio: enum.ModelTypeImage, StudioParams: &params}); err != nil {
		t.Fatal(err)
	}
	conv, err := f.deps.Convs.Load(t.Context(), "studio")
	if err != nil {
		t.Fatal(err)
	}
	if conv.Runtime() != enum.RuntimeStudio || conv.Studio() != enum.ModelTypeImage || conv.ProviderID() != "gw1" || conv.ModelID() != "img" {
		t.Fatalf("stored studio binding = runtime %s kind %s provider %s model %s", conv.Runtime(), conv.Studio(), conv.ProviderID(), conv.ModelID())
	}
	if conv.Workspace() != filepath.Join(f.root, "image") {
		t.Fatalf("workspace = %q, want the default image root", conv.Workspace())
	}
	if got := conv.StudioOptions().Values()["quality"]; got != "high" {
		t.Fatalf("seeded options = %#v", conv.StudioOptions().Values())
	}
	if conv.StudioParams().AspectRatio() != "16:9" || conv.StudioParams().Count() != 2 {
		t.Fatalf("stored params = %#v", conv.StudioParams())
	}
	if len(f.images.reqs) != 1 {
		t.Fatalf("image calls = %d", len(f.images.reqs))
	}
	req := f.images.reqs[0]
	if req.Prompt != "draw a house" || req.AspectRatio != "16:9" || req.Size != "1024x1024" || req.Count != 2 {
		t.Fatalf("request typed fields = %+v", req)
	}
	if got := req.Options.Values["quality"]; got != "high" {
		t.Fatalf("capability-checked options = %#v", req.Options.Values)
	}
	if _, ok := req.Options.Values["aspect_ratio"]; ok {
		t.Fatalf("call-owned aspect ratio leaked into provider options: %#v", req.Options.Values)
	}
	files, err := os.ReadDir(conv.Workspace())
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || !strings.HasSuffix(files[0].Name(), ".png") {
		t.Fatalf("workspace files = %+v", files)
	}
	msgs := conv.Messages()
	if len(msgs) != 2 || msgs[1].Role() != enum.RoleAssistant || len(msgs[1].Media()) != 1 {
		t.Fatalf("history = %+v", msgs)
	}
	if media := msgs[1].Media()[0]; media.MediaType() != "image/png" || !strings.HasPrefix(media.URI(), "file://") {
		t.Fatalf("assistant media = %+v", media)
	}
}

func TestStudioModelChangeReseedsOptionsAndKeepsParams(t *testing.T) {
	f := newStudioFixture(t)
	params := studioParams(t)
	if err := sendStudio(t, f.deps, "first", nil, SendOptions{Studio: enum.ModelTypeImage, StudioParams: &params}); err != nil {
		t.Fatal(err)
	}
	if err := sendStudioModel(t, f.deps, "studio", "img2", "second", nil, SendOptions{}); err != nil {
		t.Fatal(err)
	}
	conv, err := f.deps.Convs.Load(t.Context(), "studio")
	if err != nil {
		t.Fatal(err)
	}
	if got := conv.StudioOptions().Values()["quality"]; got != "auto" {
		t.Fatalf("model change left options %#v, want img2's auto seed", conv.StudioOptions().Values())
	}
	if conv.StudioParams().AspectRatio() != "16:9" || conv.StudioParams().Count() != 2 {
		t.Fatalf("model change changed params: %#v", conv.StudioParams())
	}
	last := f.images.reqs[len(f.images.reqs)-1]
	if last.AspectRatio != "16:9" || last.Count != 2 {
		t.Fatalf("params did not reach the changed model's request: %+v", last)
	}

	explicit, err := valueobject.NewMediaOptions("openai", map[string]any{"quality": "low"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := sendStudioModel(t, f.deps, "studio", "img", "third", nil, SendOptions{StudioOptions: &explicit}); err != nil {
		t.Fatal(err)
	}
	conv, err = f.deps.Convs.Load(t.Context(), "studio")
	if err != nil {
		t.Fatal(err)
	}
	if got := conv.StudioOptions().Values()["quality"]; got != "low" {
		t.Fatalf("send-carried options = %#v, want low", conv.StudioOptions().Values())
	}
}

func TestStudioVideoParamsFillTypedRequestFields(t *testing.T) {
	f := newStudioFixture(t)
	audio := true
	params, err := valueobject.NewStudioParams("9:16", "", "1080p", 0, 8, &audio)
	if err != nil {
		t.Fatal(err)
	}
	if err := sendStudioModel(t, f.deps, "video", "vid", "animate", nil, SendOptions{Studio: enum.ModelTypeVideo, StudioParams: &params}); err != nil {
		t.Fatal(err)
	}
	if len(f.videos.reqs) != 1 {
		t.Fatalf("video calls = %d", len(f.videos.reqs))
	}
	req := f.videos.reqs[0]
	if req.AspectRatio != "9:16" || req.Resolution != "1080p" || req.Duration != 8 || req.GenerateAudio == nil || !*req.GenerateAudio {
		t.Fatalf("video typed fields = %+v", req)
	}
}

func TestStudioMusicSendWritesTrackAndReferenceRules(t *testing.T) {
	f := newStudioFixture(t)
	if err := sendStudioModel(t, f.deps, "music", "mus", "a lo-fi beat", nil, SendOptions{Studio: enum.ModelTypeMusic}); err != nil {
		t.Fatal(err)
	}
	conv, err := f.deps.Convs.Load(t.Context(), "music")
	if err != nil {
		t.Fatal(err)
	}
	if conv.Runtime() != enum.RuntimeStudio || conv.Studio() != enum.ModelTypeMusic || conv.ModelID() != "mus" {
		t.Fatalf("stored studio binding = runtime %s kind %s model %s", conv.Runtime(), conv.Studio(), conv.ModelID())
	}
	if conv.Workspace() != filepath.Join(f.root, "music") {
		t.Fatalf("workspace = %q, want the default music root", conv.Workspace())
	}
	if len(f.music.reqs) != 1 {
		t.Fatalf("music calls = %d", len(f.music.reqs))
	}
	req := f.music.reqs[0]
	if req.Prompt != "a lo-fi beat" || req.DurationSeconds != 0 || len(req.ReferenceImage) != 0 {
		t.Fatalf("music request = %+v", req)
	}
	files, err := os.ReadDir(conv.Workspace())
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || !strings.HasSuffix(files[0].Name(), ".wav") {
		t.Fatalf("workspace files = %+v", files)
	}
	msgs := conv.Messages()
	if len(msgs) != 2 || msgs[1].Role() != enum.RoleAssistant || len(msgs[1].Media()) != 1 {
		t.Fatalf("history = %+v", msgs)
	}
	if media := msgs[1].Media()[0]; media.MediaType() != "audio/wav" || !strings.HasPrefix(media.URI(), "file://") {
		t.Fatalf("assistant media = %+v", media)
	}

	im := image.NewRGBA(image.Rect(0, 0, 1, 1))
	im.SetRGBA(0, 0, color.RGBA{R: 1, G: 2, B: 3, A: 255})
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, im); err != nil {
		t.Fatal(err)
	}
	pngBytes := pngBuf.Bytes()
	img, err := valueobject.NewAttachment("data:image/png;base64,"+base64.StdEncoding.EncodeToString(pngBytes), "image/png")
	if err != nil {
		t.Fatal(err)
	}
	if err := sendStudioModel(t, f.deps, "music", "mus", "follow this cover", []valueobject.Attachment{img}, SendOptions{}); err != nil {
		t.Fatal(err)
	}
	if len(f.music.reqs) != 2 {
		t.Fatalf("music calls = %d", len(f.music.reqs))
	}
	if got := f.music.reqs[1]; !bytes.Equal(got.ReferenceImage, pngBytes) || got.ReferenceMediaType != "image/png" {
		t.Fatalf("reference image = %d bytes %q", len(got.ReferenceImage), got.ReferenceMediaType)
	}

	audio, err := valueobject.NewAttachment("data:audio/mpeg;base64,AAA=", "audio/mpeg")
	if err != nil {
		t.Fatal(err)
	}
	j := &Send{Deps: f.deps, Ctx: t.Context(), Receipt: NewPersistenceReceipt(), ProviderID: "gw1", ModelID: "mus", Message: "x", Attachments: []valueobject.Attachment{audio}, Opts: SendOptions{}}
	j.Result = make(chan error, 1)
	j.Bind("music", nil)
	if err := j.Execute(t.Context()); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("audio attachment = %v, want 400", err)
	}
	j = &Send{Deps: f.deps, Ctx: t.Context(), Receipt: NewPersistenceReceipt(), ProviderID: "gw1", ModelID: "mus", Message: "x", Attachments: []valueobject.Attachment{img, img}, Opts: SendOptions{}}
	j.Result = make(chan error, 1)
	j.Bind("music", nil)
	if err := j.Execute(t.Context()); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("two reference images = %v, want 400", err)
	}
}

func TestStudioRefusals(t *testing.T) {
	if _, err := valueobject.NewStudioParams("", "", "", 5, 0, nil); err == nil {
		t.Fatal("count 5 was accepted")
	}
	f := newStudioFixture(t)
	if err := sendStudio(t, f.deps, "chat", nil, SendOptions{Studio: enum.ModelTypeImage, Agent: "claude"}); err == nil {
		t.Fatal("an agent bound on a studio room")
	}
	if err := sendStudio(t, f.deps, "chat", nil, SendOptions{Studio: enum.ModelTypeImage}); err != nil {
		t.Fatal(err)
	}
	j := &Send{Deps: f.deps, Ctx: t.Context(), Receipt: NewPersistenceReceipt(), ProviderID: "gw1", ModelID: "m1", Message: "chat", Opts: SendOptions{}}
	j.Result = make(chan error, 1)
	j.Bind("studio", nil)
	if err := j.Execute(t.Context()); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("wrong model type = %v, want 400", err)
	}
	att, err := valueobject.NewAttachment("data:image/png;base64,cG5n", "image/png")
	if err != nil {
		t.Fatal(err)
	}
	j = &Send{Deps: f.deps, Ctx: t.Context(), Receipt: NewPersistenceReceipt(), ProviderID: "gw1", ModelID: "tts", Message: "say it", Attachments: []valueobject.Attachment{att}, Opts: SendOptions{Studio: enum.ModelTypeSpeech}}
	j.Result = make(chan error, 1)
	j.Bind("speech", nil)
	if err := j.Execute(t.Context()); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("speech attachment = %v, want 400", err)
	}
}

func TestStudioEditRegeneratesAndResumeRefuses(t *testing.T) {
	f := newStudioFixture(t)
	if err := sendStudio(t, f.deps, "first", nil, SendOptions{Studio: enum.ModelTypeImage}); err != nil {
		t.Fatal(err)
	}
	conv, err := f.deps.Convs.Load(t.Context(), "studio")
	if err != nil {
		t.Fatal(err)
	}
	params, err := valueobject.NewStudioParams("1:1", "512x512", "", 1, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	edit := &Edit{Deps: f.deps, Ctx: t.Context(), MsgID: conv.Messages()[0].ID(), Input: valueobject.UserInput{Text: "second"}, ProviderID: "gw1", ModelID: "img", Opts: SendOptions{StudioParams: &params}}
	edit.Result = make(chan error, 1)
	edit.Bind("studio", nil)
	if err := edit.Execute(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(f.images.reqs) != 2 || f.images.reqs[1].Prompt != "second" || f.images.reqs[1].AspectRatio != "1:1" || f.images.reqs[1].Size != "512x512" {
		t.Fatalf("edit regeneration requests = %+v", f.images.reqs)
	}
	conv, err = f.deps.Convs.Load(t.Context(), "studio")
	if err != nil {
		t.Fatal(err)
	}
	if len(conv.Messages()) != 2 || conv.Messages()[0].Content() != "second" {
		t.Fatalf("edited history = %+v", conv.Messages())
	}
	resume := &Resume{Deps: f.deps, Ctx: t.Context(), ProviderID: "gw1", ModelID: "img"}
	resume.Result = make(chan error, 1)
	resume.Bind("studio", nil)
	err = resume.Execute(t.Context())
	if apperror.As(err).StatusCode() != 409 || !strings.Contains(err.Error(), "nothing to resume") {
		t.Fatalf("resume = %v, want the 409 studio refusal", err)
	}
}

// A studio edit regenerates from the rewritten message: keepAttachments
// and the payload's uploads become the reference images the media
// provider sees, in stored order — the dropped file never arrives.
func TestStudioEditKeepAttachmentsReachProvider(t *testing.T) {
	f := newStudioFixture(t)
	pngOf := func(r, g, b uint8) []byte {
		img := image.NewRGBA(image.Rect(0, 0, 1, 1))
		img.SetRGBA(0, 0, color.RGBA{R: r, G: g, B: b, A: 255})
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	keptPNG, dropPNG, uploadPNG := pngOf(255, 0, 0), pngOf(0, 255, 0), pngOf(0, 0, 255)
	att := func(png []byte) valueobject.Attachment {
		a, err := valueobject.NewAttachment("data:image/png;base64,"+base64.StdEncoding.EncodeToString(png), "image/png")
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	kept, dropped, upload := att(keptPNG), att(dropPNG), att(uploadPNG)
	if err := sendStudio(t, f.deps, "first", []valueobject.Attachment{kept, dropped}, SendOptions{Studio: enum.ModelTypeImage}); err != nil {
		t.Fatal(err)
	}
	conv, err := f.deps.Convs.Load(t.Context(), "studio")
	if err != nil {
		t.Fatal(err)
	}
	keep := []int{0}
	edit := &Edit{Deps: f.deps, Ctx: t.Context(), MsgID: conv.Messages()[0].ID(),
		Input:           valueobject.UserInput{Text: "second", Attachments: []valueobject.Attachment{upload}},
		KeepAttachments: &keep,
		ProviderID:      "gw1", ModelID: "img"}
	edit.Result = make(chan error, 1)
	edit.Bind("studio", nil)
	if err := edit.Execute(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(f.images.reqs) != 2 {
		t.Fatalf("image calls = %d, want send + edit", len(f.images.reqs))
	}
	req := f.images.reqs[1]
	if len(req.References) != 2 {
		t.Fatalf("edit references = %+v, want kept file then upload", req.References)
	}
	if !bytes.Equal(req.References[0].Data, keptPNG) || !bytes.Equal(req.References[1].Data, uploadPNG) {
		t.Fatalf("edit references = %d, %d bytes — want kept file then upload in order", len(req.References[0].Data), len(req.References[1].Data))
	}
	conv, err = f.deps.Convs.Load(t.Context(), "studio")
	if err != nil {
		t.Fatal(err)
	}
	atts := conv.Messages()[0].Attachments()
	if len(atts) != 2 || atts[0].URI() != kept.URI() || atts[1].URI() != upload.URI() {
		t.Fatalf("rewritten attachments = %+v", atts)
	}
}

// A scoped contact on a studio room is authorized before resolve touches
// the filesystem: a grant without workspace write is refused at bind, and
// a grant whose folders miss the studio output dir is refused before the
// directory is created. An allowed grant runs the turn.
func TestStudioContactAccessOrdering(t *testing.T) {
	// Missing write: the bind refuses before resolve — no directory, no
	// generation, no quota spend beyond the claim the send already made.
	f := newStudioFixture(t)
	writeLess := contactRules(f.root)
	writeLess.Tools = []valueobject.AccessCategory{
		valueobject.AccessReadWorkspace, valueobject.AccessNetwork,
	}
	writeLess.Runtimes = []enum.Runtime{enum.RuntimeStudio}
	contacts := &fakeContactAccess{adm: admittedContact(writeLess)}
	f.deps.Contacts = contacts
	params := studioParams(t)
	opts := channelOpts()
	opts.Studio, opts.StudioParams = enum.ModelTypeImage, &params
	if err := sendStudioModel(t, f.deps, "studio", "img", "draw", nil, opts); err == nil ||
		apperror.As(err).StatusCode() != 403 || apperror.As(err).Code() != "channel_access" {
		t.Fatalf("missing write = %v, want a channel_access 403", err)
	}
	if entries, _ := os.ReadDir(f.root); len(entries) != 0 {
		t.Fatalf("studio root gained %v on a refused turn", entries)
	}
	if len(f.images.reqs) != 0 {
		t.Fatal("media generated on a refused turn")
	}

	// Disallowed root: write is granted but the grant's folders point
	// elsewhere — refused inside resolve before OpenAnchor/MkdirAll.
	f = newStudioFixture(t)
	elsewhere := contactRules(t.TempDir())
	elsewhere.Runtimes = []enum.Runtime{enum.RuntimeStudio}
	contacts = &fakeContactAccess{adm: admittedContact(elsewhere)}
	f.deps.Contacts = contacts
	opts = channelOpts()
	opts.Studio, opts.StudioParams = enum.ModelTypeImage, &params
	if err := sendStudioModel(t, f.deps, "studio", "img", "draw", nil, opts); err == nil ||
		apperror.As(err).StatusCode() != 403 || apperror.As(err).Code() != "channel_access" {
		t.Fatalf("disallowed root = %v, want a channel_access 403", err)
	}
	if entries, _ := os.ReadDir(f.root); len(entries) != 0 {
		t.Fatalf("studio root gained %v on a refused turn", entries)
	}
	if len(f.images.reqs) != 0 {
		t.Fatal("media generated on a refused turn")
	}

	// Allowed: write plus a folder naming the studio output dir runs the
	// turn — folder grants are exact, so the grant names root/image.
	f = newStudioFixture(t)
	allowed := contactRules(t.TempDir())
	allowed.Folders = []string{filepath.Join(f.root, "image")}
	allowed.Runtimes = []enum.Runtime{enum.RuntimeStudio}
	contacts = &fakeContactAccess{adm: admittedContact(allowed)}
	f.deps.Contacts = contacts
	opts = channelOpts()
	opts.Studio, opts.StudioParams = enum.ModelTypeImage, &params
	if err := sendStudioModel(t, f.deps, "studio", "img", "draw", nil, opts); err != nil {
		t.Fatalf("allowed studio turn = %v", err)
	}
	if len(f.images.reqs) != 1 {
		t.Fatalf("image requests = %d, want 1", len(f.images.reqs))
	}

}
