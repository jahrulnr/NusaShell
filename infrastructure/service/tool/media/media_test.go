package toolmedia

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
)

var png = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")

type models struct {
	image dservice.ImageRequest
	video dservice.VideoRequest
	audio dservice.TranscriptionRequest
	music dservice.MusicRequest
}

func (m *models) GenerateImage(_ context.Context, req dservice.ImageRequest) ([]dservice.Media, error) {
	m.image = req
	return []dservice.Media{{MediaType: "image/png", Data: png}, {MediaType: "image/png", Data: png}}, nil
}

func (m *models) Speak(context.Context, dservice.SpeechRequest) (dservice.Media, error) {
	return dservice.Media{MediaType: "audio/mpeg", Data: []byte("ID3")}, nil
}

func (m *models) Transcribe(_ context.Context, req dservice.TranscriptionRequest) (string, error) {
	m.audio = req
	return "halo", nil
}

func (m *models) GenerateVideo(_ context.Context, req dservice.VideoRequest, progress dservice.VideoProgress) (dservice.Media, error) {
	m.video = req
	progress("in_progress")
	return dservice.Media{MediaType: "video/mp4", Data: []byte("mp4")}, nil
}

func (m *models) GenerateMusic(_ context.Context, req dservice.MusicRequest) (dservice.MusicResult, error) {
	m.music = req
	return dservice.MusicResult{Audio: []byte("mp3"), MediaType: "audio/mpeg"}, nil
}

func (m *models) Roster(context.Context) ([]dservice.MediaRole, error) {
	lo, hi := 1.0, 4.0
	caps := valueobject.MediaCapabilities{Aggregated: true, Endpoints: []valueobject.MediaEndpoint{
		{Slug: "fal", Name: "Fal", Options: []valueobject.MediaOptionDescriptor{{Key: "aspect_ratio", Kind: valueobject.MediaOptionEnum, Values: []string{"1:1", "16:9"}}}},
		{Slug: "google", Name: "Google", Options: []valueobject.MediaOptionDescriptor{{Key: "n", Kind: valueobject.MediaOptionInteger, Min: &lo, Max: &hi}}},
	}}
	pinned, _ := valueobject.NewMediaOptions("google", map[string]any{"quality": "high"}, nil)
	return []dservice.MediaRole{
		{Role: enum.ModelTypeImage, ProviderID: "router", ModelID: "img", Name: "Img", Inputs: []enum.Modality{enum.ModalityText, enum.ModalityImage}, Defaults: pinned, Capabilities: &caps},
		{Role: enum.ModelTypeVideo, ProviderID: "router", ModelID: "vid", Name: "Vid", CapabilitiesProblem: "the provider did not answer"},
		{Role: enum.ModelTypeSpeech, Problem: "no speech model is set — the owner chooses one in Settings → Models"},
		{Role: enum.ModelTypeMusic, ProviderID: "router", ModelID: "lyria", Name: "Lyria", Inputs: []enum.Modality{enum.ModalityText, enum.ModalityImage}},
	}, nil
}

// media_models answers each role as a request would find it: the pinned
// upstream's options only, the saved options, and why a role cannot run.
func TestMediaModelsReportsTheRoles(t *testing.T) {
	tools, _, _, ctx := setup(t)
	res, err := tools[MediaModelsToolName].Execute(ctx, call(t, MediaModelsToolName, `{}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	var rows []struct {
		Role      string         `json:"role"`
		Ready     bool           `json:"ready"`
		Problem   string         `json:"problem"`
		Pinned    string         `json:"pinnedUpstream"`
		Saved     map[string]any `json:"savedOptions"`
		Upstreams []struct {
			Name    string `json:"name"`
			Options []struct {
				Key string `json:"key"`
			} `json:"options"`
		} `json:"options"`
		Note string `json:"optionsNote"`
	}
	if err := json.Unmarshal([]byte(res.Text), &rows); err != nil || len(rows) != 4 {
		t.Fatalf("result = %s, %v", res.Text, err)
	}
	img := rows[0]
	if !img.Ready || img.Pinned != "google" || img.Saved["quality"] != "high" || len(img.Upstreams) != 1 || img.Upstreams[0].Options[0].Key != "n" {
		t.Fatalf("image row = %+v, want only the pinned upstream", img)
	}
	if rows[1].Note == "" || rows[2].Ready || !strings.Contains(rows[2].Problem, "no speech model") {
		t.Fatalf("video/speech rows = %+v", rows[1:])
	}
	res, err = tools[MediaModelsToolName].Execute(ctx, call(t, MediaModelsToolName, `{"role":"video"}`), nil)
	if err != nil || !strings.Contains(res.Text, `"vid"`) || strings.Contains(res.Text, `"img"`) {
		t.Fatalf("role filter = %s, %v", res.Text, err)
	}
	res, err = tools[MediaModelsToolName].Execute(ctx, call(t, MediaModelsToolName, `{"role":"music"}`), nil)
	if err != nil || !strings.Contains(res.Text, `"lyria"`) || strings.Contains(res.Text, `"img"`) {
		t.Fatalf("music role filter = %s, %v", res.Text, err)
	}
}

func setup(t *testing.T) (map[string]dservice.Tool, *models, string, context.Context) {
	t.Helper()
	store := t.TempDir()
	if err := os.Mkdir(filepath.Join(store, "c1"), 0o700); err != nil {
		t.Fatal(err)
	}
	outputs, err := repoconversation.NewToolOutputRepository(store)
	if err != nil {
		t.Fatal(err)
	}
	ws := t.TempDir()
	m := &models{}
	tools, err := Tools(Deps{Models: m, Outputs: outputs, Workspace: repoworkspace.NewLocal(), Root: ws})
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]dservice.Tool{}
	for _, tool := range tools {
		if !tool.Schema().CallableByAgent() {
			t.Fatalf("%s is not offered to the model", tool.Schema().Name())
		}
		byName[tool.Schema().Name()] = tool
	}
	ctx := dservice.WithConversationID(dservice.WithWorkspaceDir(context.Background(), ws), "c1")
	return byName, m, ws, ctx
}

func call(t *testing.T, name, input string) entity.ToolCall {
	t.Helper()
	c, err := entity.NewToolCall("call_1", name, input, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestGenerateImageKeepsAndAttaches(t *testing.T) {
	tools, m, ws, ctx := setup(t)
	if err := os.WriteFile(filepath.Join(ws, "ref.png"), png, 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := tools["generate_image"].Execute(ctx, call(t, "generate_image", `{"prompt":"a fox","references":["ref.png"],"aspect_ratio":"1:1","count":2}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if m.image.Prompt != "a fox" || m.image.AspectRatio != "1:1" || len(m.image.References) != 1 || m.image.References[0].MediaType != "image/png" {
		t.Fatalf("request = %+v", m.image)
	}
	if len(res.Attachments) != 2 || res.Attachments[0].URI() == res.Attachments[1].URI() {
		t.Fatalf("attachments = %v", res.Attachments)
	}
	for _, a := range res.Attachments {
		path := strings.TrimPrefix(a.URI(), "file://")
		if !strings.Contains(res.Text, path) || a.SHA256() == "" || filepath.Ext(path) != ".png" {
			t.Fatalf("result %q does not name %s (pin %q)", res.Text, path, a.SHA256())
		}
		// The saved path works as a reference in a later call.
		if _, err := tools["generate_image"].Execute(ctx, call(t, "generate_image", `{"prompt":"again","references":["`+path+`"]}`), nil); err != nil {
			t.Fatalf("saved image as reference: %v", err)
		}
	}
}

func TestMediaInputsAreChecked(t *testing.T) {
	tools, _, ws, ctx := setup(t)
	if err := os.WriteFile(filepath.Join(ws, "notes.txt"), []byte("just text"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, input := range map[string]string{
		"generate_image": `{"prompt":"p","references":["notes.txt"]}`,
		"transcribe":     `{"path":"notes.txt"}`,
		"generate_video": `{"prompt":"p","first_frame":"../escape.png"}`,
	} {
		if _, err := tools[name].Execute(ctx, call(t, name, input), nil); err == nil {
			t.Errorf("%s accepted %s", name, input)
		}
	}
	if _, err := tools["generate_image"].Execute(ctx, call(t, "generate_image", `{}`), nil); err == nil {
		t.Error("generate_image accepted no prompt")
	}
	if _, err := tools["generate_video"].Execute(ctx, call(t, "generate_video", `{}`), nil); err == nil {
		t.Error("generate_video accepted neither prompt nor frame")
	}
}

func TestTranscribeVoiceNote(t *testing.T) {
	tools, m, ws, ctx := setup(t)
	ogg := append([]byte("OggS\x00\x02"), make([]byte, 64)...)
	if err := os.WriteFile(filepath.Join(ws, "note.ogg"), ogg, 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := tools["transcribe"].Execute(ctx, call(t, "transcribe", `{"path":"note.ogg","language":"id"}`), nil)
	if err != nil || res.Text != "halo" {
		t.Fatalf("res = %+v, %v", res, err)
	}
	if m.audio.Audio.MediaType != "audio/ogg" || m.audio.Language != "id" {
		t.Fatalf("request = %s %s", m.audio.Audio.MediaType, m.audio.Language)
	}
}

// generate_music carries the request through, reads the reference image
// from the workspace, and keeps the track as a thread file the result
// names. Its inputs are checked like the other media tools'.
func TestGenerateMusicKeepsAndAttaches(t *testing.T) {
	tools, m, ws, ctx := setup(t)
	if err := os.WriteFile(filepath.Join(ws, "cover.png"), png, 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := tools["generate_music"].Execute(ctx, call(t, "generate_music",
		`{"prompt":"chiptune loop","lyrics":"na na","duration_seconds":30,"reference_image":"cover.png"}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if m.music.Prompt != "chiptune loop" || m.music.Lyrics != "na na" || m.music.DurationSeconds != 30 ||
		m.music.ReferenceMediaType != "image/png" || len(m.music.ReferenceImage) == 0 {
		t.Fatalf("request = %+v", m.music)
	}
	if len(res.Attachments) != 1 || res.Attachments[0].Modality() != enum.ModalityAudio {
		t.Fatalf("attachments = %v", res.Attachments)
	}
	path := strings.TrimPrefix(res.Attachments[0].URI(), "file://")
	if !strings.Contains(res.Text, path) || !strings.Contains(res.Text, "track") {
		t.Fatalf("result %q does not name the saved track", res.Text)
	}

	for _, input := range []string{
		`{"lyrics":"la"}`,
		`{"prompt":"p","duration_seconds":200}`,
		`{"prompt":"p","reference_image":"notes.txt"}`,
	} {
		if _, err := tools["generate_music"].Execute(ctx, call(t, "generate_music", input), nil); err == nil {
			t.Errorf("generate_music accepted %s", input)
		}
	}
	if err := os.WriteFile(filepath.Join(ws, "notes.txt"), []byte("just text"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestSpeakAndVideoAttach(t *testing.T) {
	tools, m, ws, ctx := setup(t)
	res, err := tools["speak"].Execute(ctx, call(t, "speak", `{"text":"halo"}`), nil)
	if err != nil || len(res.Attachments) != 1 || res.Attachments[0].Modality() != enum.ModalityAudio {
		t.Fatalf("speak = %+v, %v", res, err)
	}
	if err := os.WriteFile(filepath.Join(ws, "first.png"), png, 0o600); err != nil {
		t.Fatal(err)
	}
	var streamed []string
	res, err = tools["generate_video"].Execute(ctx, call(t, "generate_video", `{"prompt":"p","first_frame":"first.png","duration":5}`),
		func(chunk string) { streamed = append(streamed, chunk) })
	if err != nil || len(res.Attachments) != 1 || res.Attachments[0].MediaType() != "video/mp4" {
		t.Fatalf("video = %+v, %v", res, err)
	}
	if m.video.FirstFrame == nil || m.video.Duration != 5 || len(streamed) == 0 {
		t.Fatalf("request = %+v, streamed %q", m.video, streamed)
	}
}

// A ~/… path a model writes reaches the owner's home for every media tool's
// input, instead of becoming a "./~" folder in the workspace.
func TestMediaInputsExpandHome(t *testing.T) {
	tools, m, ws, ctx := setup(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.WriteFile(filepath.Join(home, "ref.png"), png, 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := tools["generate_image"].Execute(ctx, call(t, "generate_image", `{"prompt":"a fox","references":["~/ref.png"]}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.image.References) != 1 || m.image.References[0].MediaType != "image/png" {
		t.Fatalf("references = %+v", m.image.References)
	}
	if len(res.Attachments) == 0 {
		t.Fatalf("result = %+v", res)
	}
	if _, err := os.Stat(filepath.Join(ws, "~")); err == nil {
		t.Fatal(`the media tool treated ~/… as a workspace path`)
	}

	if err := os.WriteFile(filepath.Join(home, "clip.txt"), []byte("halo"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := tools["transcribe"].Execute(ctx, call(t, "transcribe", `{"path":"~/clip.txt"}`), nil); err != nil {
		// The fixture is text, not audio: the point is that the path resolved
		// in the home folder, which the error names.
		if !strings.Contains(err.Error(), "clip.txt") || strings.Contains(err.Error(), "no such file") {
			t.Fatalf("transcribe ~/clip.txt = %v", err)
		}
	}
	if _, err := os.Stat(filepath.Join(ws, "~")); err == nil {
		t.Fatal(`transcribe treated ~/… as a workspace path`)
	}
}

// The Windows %VAR% rule is the helper's, not the media tool's: on this host
// %APPDATA% stays a literal folder name.
func TestMediaInputPathExpandsLikeFileTools(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a literal %APPDATA% folder is the non-Windows policy")
	}
	tools, _, ws, ctx := setup(t)
	dir := filepath.Join(ws, "%APPDATA%")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ref.png"), png, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := tools["generate_image"].Execute(ctx, call(t, "generate_image", `{"prompt":"a fox","references":["%APPDATA%/ref.png"]}`), nil); err != nil {
		t.Fatalf("generate_image %%APPDATA%%/ref.png: %v", err)
	}
}
