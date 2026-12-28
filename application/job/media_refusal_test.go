package job

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// probeStep scripts one provider call's outcome for probeSvc.
type probeStep struct {
	// refuse fails the call with a 400 invalid_argument when the request
	// would carry one of these modalities as media — the provider that
	// cannot take that input. alwaysRefuse fails every call, media or not.
	refuse       []enum.Modality
	alwaysRefuse bool
	// status fails every call with this HTTP status — for errors that are
	// not content refusals, like a 500 that rides the retry path.
	status int
	// tool emits this tool call; text is the plain assistant reply.
	tool  string
	input string
	text  string
}

// probeCall records what one Send was handed: the model — with the room's
// learned refusals and any probe's — and the media modalities the request
// would carry, the same gate the encoders apply.
type probeCall struct {
	model   entity.Model
	carried []enum.Modality
}

// probeSvc is a scripted TextModelService for the media-refusal probes.
// Scratch conversations (a fold's) are recorded on folds, not calls.
type probeSvc struct {
	live  *aggregate.Conversation
	steps []probeStep
	calls []probeCall
	folds []probeCall
}

func (s *probeSvc) Send(_ context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ string, _ string, model entity.Model, _ event.TurnEventHandler) (entity.TextReply, error) {
	if s.live != nil && conv != s.live {
		s.folds = append(s.folds, probeCall{model: model, carried: carriedModalities(conv, model)})
		m, _ := entity.NewMessage(enum.RoleAssistant, "handoff: earlier history summarized")
		return entity.TextReply{Message: &m}, nil
	}
	carried := carriedModalities(conv, model)
	s.calls = append(s.calls, probeCall{model: model, carried: carried})
	step := s.steps[min(len(s.calls)-1, len(s.steps)-1)]
	if step.alwaysRefuse || slices.ContainsFunc(step.refuse, func(mod enum.Modality) bool {
		return slices.Contains(carried, mod)
	}) {
		return entity.TextReply{}, apperror.New(400, fmt.Sprintf("upstream refused attempt %d: invalid media input", len(s.calls)), errors.New("invalid_argument"))
	}
	if step.status != 0 {
		return entity.TextReply{}, apperror.New(step.status, fmt.Sprintf("upstream unavailable attempt %d", len(s.calls)), errors.New("server_error"))
	}
	m, _ := entity.NewMessage(enum.RoleAssistant, step.text)
	if step.tool != "" {
		tc, err := entity.NewToolCall(fmt.Sprintf("call_%d", len(s.calls)), step.tool, step.input, enum.TooltypeOrigin)
		if err != nil {
			return entity.TextReply{}, err
		}
		m.AddToolCall(tc)
		m.SetFinishReason(enum.FinishReasonToolCalls)
	} else {
		m.SetFinishReason(enum.FinishReasonStop)
	}
	return entity.TextReply{Message: &m}, nil
}

// carriedModalities lists the media modalities a request for conv would
// carry under model: user attachments and tool outputs the model accepts,
// deduplicated — the provider's view the encoders produce.
func carriedModalities(conv *aggregate.Conversation, model entity.Model) []enum.Modality {
	var out []enum.Modality
	seen := map[enum.Modality]bool{}
	add := func(a valueobject.Attachment) {
		mod := a.Modality()
		switch mod {
		case enum.ModalityImage, enum.ModalityAudio, enum.ModalityVideo, enum.ModalityFile:
		default:
			return
		}
		if seen[mod] || !model.AcceptsInput(mod) {
			return
		}
		seen[mod] = true
		out = append(out, mod)
	}
	for _, m := range conv.ModelReplay() {
		for _, a := range m.Attachments() {
			add(a)
		}
		for _, tc := range m.ToolCalls() {
			for _, a := range tc.OutputAttachments() {
				add(a)
			}
		}
	}
	return out
}

// acceptVerdict is what the turn's model answered ModelAccepts for one call.
type acceptVerdict struct {
	accepted, known bool
}

// readMediaStub stands in for read_media: it attaches the audio while the
// turn's model takes it and answers text once the model refuses — the same
// contract the real tool keeps through ModelAccepts. Every call's verdict
// is recorded.
type readMediaStub struct {
	calls []acceptVerdict
}

func (t *readMediaStub) Schema() valueobject.ToolSchema {
	s, _ := valueobject.NewToolSchema("read_media", "read a media file for the model", nil, true, enum.ToolPermissionAgent)
	return s
}

func (t *readMediaStub) Execute(ctx context.Context, _ entity.ToolCall, _ dservice.ToolEmitter) (dservice.ToolResult, error) {
	accepted, known := dservice.ModelAccepts(ctx, enum.ModalityAudio)
	t.calls = append(t.calls, acceptVerdict{accepted: accepted, known: known})
	if known && !accepted {
		return dservice.ToolResult{Text: "transcript: tone.wav says the meeting is at nine"}, nil
	}
	a, err := valueobject.NewAttachment("file:///tmp/tone.wav", "audio/wav")
	if err != nil {
		return dservice.ToolResult{}, err
	}
	a.SetName("tone.wav")
	return dservice.ToolResult{Text: "loaded audio tone.wav", Attachments: []valueobject.Attachment{a}}, nil
}

func mediaAttachment(t *testing.T, uri, mediaType, name string) valueobject.Attachment {
	t.Helper()
	a, err := valueobject.NewAttachment(uri, mediaType)
	if err != nil {
		t.Fatal(err)
	}
	a.SetName(name)
	return a
}

// refusalRoom seeds a room holding msgs and persists it — meta and message
// lines alike — the way a stored conversation with media already in history
// looks to a new turn.
func refusalRoom(t *testing.T, d Deps, msgs ...entity.Message) *aggregate.Conversation {
	t.Helper()
	conv, err := aggregate.NewConversation("room")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range msgs {
		conv.Append(m)
	}
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	for _, m := range msgs {
		if _, err := d.Convs.AppendMessage(t.Context(), "room", m); err != nil {
			t.Fatal(err)
		}
	}
	return conv
}

func roomModel(t *testing.T, mods ...enum.Modality) entity.Model {
	t.Helper()
	m, err := entity.NewModel("m1")
	if err != nil {
		t.Fatal(err)
	}
	if len(mods) > 0 {
		m.SetInputModalities(mods)
	}
	return m
}

// refused reports whether got holds mod.
func refused(got []enum.Modality, mod enum.Modality) bool {
	return slices.Contains(got, mod)
}

// A model that declares nothing still gets probed: the provider's 400 on a
// request carrying audio proves the refusal, the resend without it lands,
// the room remembers in meta — and the next turn's first request already
// omits the audio.
func TestMediaRefusalLearnsAndHealsNextTurn(t *testing.T) {
	d := mediaDeps(t, 100)
	user, _ := entity.NewMessage(enum.RoleUser, "what does the recording say")
	conv := refusalRoom(t, d, user)
	tool := &readMediaStub{}
	svc := &probeSvc{live: conv, steps: []probeStep{
		{tool: "read_media", input: `{"path":"tone.wav"}`},
		{refuse: []enum.Modality{enum.ModalityAudio}},
		{text: "the meeting is at nine"},
	}}
	driver := EnvironmentBundle{Tools: map[string]dservice.Tool{"read_media": tool}}
	if err := d.runTurn(t.Context(), "room", conv, driver, nil, roomModel(t), svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	// Call 0 asked for the file, call 1 carried the audio and was refused,
	// call 2 is the probe that resent without it and landed.
	if len(svc.calls) != 3 {
		t.Fatalf("provider calls = %d, want 3 (tool ask, refused send, probe)", len(svc.calls))
	}
	if !refused(svc.calls[1].carried, enum.ModalityAudio) {
		t.Fatalf("refused send carried %v, want audio", svc.calls[1].carried)
	}
	if !svc.calls[2].model.RefusesInput(enum.ModalityAudio) {
		t.Fatal("the probe model does not refuse audio")
	}
	if refused(svc.calls[2].carried, enum.ModalityAudio) {
		t.Fatalf("probe carried %v, want no audio", svc.calls[2].carried)
	}
	// The room learned it, in memory and on disk.
	if got := conv.RefusedInputs("", "m1"); !slices.Equal(got, []enum.Modality{enum.ModalityAudio}) {
		t.Fatalf("RefusedInputs = %v, want [audio]", got)
	}
	reloaded, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded.RefusedInputs("", "m1"); !slices.Equal(got, []enum.Modality{enum.ModalityAudio}) {
		t.Fatalf("persisted RefusedInputs = %v, want [audio]", got)
	}
	// The tool attached while the model took audio — the undeclared list
	// fails open, exactly the pre-probe behaviour.
	if len(tool.calls) != 1 || tool.calls[0] != (acceptVerdict{accepted: true, known: false}) {
		t.Fatalf("tool verdicts = %+v, want one fail-open attach", tool.calls)
	}
	// The next turn's first request already encodes the refusal.
	next, _ := entity.NewMessage(enum.RoleUser, "and the second file?")
	conv.Append(next)
	if err := d.runTurn(t.Context(), "room", conv, driver, nil, roomModel(t), svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	last := svc.calls[len(svc.calls)-1]
	if !last.model.RefusesInput(enum.ModalityAudio) {
		t.Fatal("the next turn's first send did not carry the learned refusal")
	}
	if refused(last.carried, enum.ModalityAudio) {
		t.Fatalf("next turn carried %v, want no audio on the first request", last.carried)
	}
}

// The same learning when the catalog declared audio: the declaration said
// yes, the provider's refusal overrides it — and keeps overriding it.
func TestMediaRefusalLearnsDeclaredButRefusedAudio(t *testing.T) {
	d := mediaDeps(t, 100)
	user, _ := entity.NewMessage(enum.RoleUser, "what does the recording say")
	conv := refusalRoom(t, d, user)
	tool := &readMediaStub{}
	svc := &probeSvc{live: conv, steps: []probeStep{
		{tool: "read_media", input: `{"path":"tone.wav"}`},
		{refuse: []enum.Modality{enum.ModalityAudio}},
		{text: "done"},
	}}
	driver := EnvironmentBundle{Tools: map[string]dservice.Tool{"read_media": tool}}
	model := roomModel(t, enum.ModalityText, enum.ModalityAudio)
	if err := d.runTurn(t.Context(), "room", conv, driver, nil, model, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	if len(svc.calls) != 3 {
		t.Fatalf("provider calls = %d, want 3", len(svc.calls))
	}
	if got := conv.RefusedInputs("", "m1"); !slices.Equal(got, []enum.Modality{enum.ModalityAudio}) {
		t.Fatalf("RefusedInputs = %v, want [audio]", got)
	}
	// Declared audio attached on the first call — the tool saw a definite yes.
	if len(tool.calls) != 1 || tool.calls[0] != (acceptVerdict{accepted: true, known: true}) {
		t.Fatalf("tool verdicts = %+v, want one declared accept", tool.calls)
	}
}

// An earlier accepted image plus a new refused audio: only the modality the
// provider refused is learned — the image still rides every request.
func TestMediaRefusalRefusesOnlyTheRejectedModality(t *testing.T) {
	d := mediaDeps(t, 100)
	user, _ := entity.NewMessage(enum.RoleUser, "look at this and listen")
	user.AddAttachment(mediaAttachment(t, "file:///tmp/shot.png", "image/png", "shot.png"))
	conv := refusalRoom(t, d, user)
	tool := &readMediaStub{}
	svc := &probeSvc{live: conv, steps: []probeStep{
		{tool: "read_media", input: `{"path":"tone.wav"}`},
		{refuse: []enum.Modality{enum.ModalityAudio}},
		{text: "done"},
	}}
	driver := EnvironmentBundle{Tools: map[string]dservice.Tool{"read_media": tool}}
	model := roomModel(t, enum.ModalityText, enum.ModalityImage, enum.ModalityAudio)
	if err := d.runTurn(t.Context(), "room", conv, driver, nil, model, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	if len(svc.calls) != 3 {
		t.Fatalf("provider calls = %d, want 3", len(svc.calls))
	}
	// The refused send carried both; the probe resent with only audio
	// refused — the image is still media on the wire.
	if !refused(svc.calls[1].carried, enum.ModalityAudio) || !refused(svc.calls[1].carried, enum.ModalityImage) {
		t.Fatalf("refused send carried %v, want audio and image", svc.calls[1].carried)
	}
	if refused(svc.calls[2].carried, enum.ModalityAudio) || !refused(svc.calls[2].carried, enum.ModalityImage) {
		t.Fatalf("probe carried %v, want image without audio", svc.calls[2].carried)
	}
	if got := conv.RefusedInputs("", "m1"); !slices.Equal(got, []enum.Modality{enum.ModalityAudio}) {
		t.Fatalf("RefusedInputs = %v, want only [audio]", got)
	}
	if svc.calls[2].model.RefusesInput(enum.ModalityImage) {
		t.Fatal("the image was refused too — only audio was proven bad")
	}
}

// When every single-modality probe fails, one last probe refuses them all
// together: the provider that rejects each kind alone but accepts a request
// carrying none lands it, and the room learns both refusals at once.
func TestMediaRefusalCombinedProbeLearnsBothModalities(t *testing.T) {
	d := mediaDeps(t, 100)
	user, _ := entity.NewMessage(enum.RoleUser, "look and listen")
	user.AddAttachment(mediaAttachment(t, "file:///tmp/shot.png", "image/png", "shot.png"))
	conv := refusalRoom(t, d, user)
	later, _ := entity.NewMessage(enum.RoleUser, "and the recording")
	later.AddAttachment(mediaAttachment(t, "file:///tmp/tone.wav", "audio/wav", "tone.wav"))
	conv.Append(later)
	if _, err := d.Convs.AppendMessage(t.Context(), "room", later); err != nil {
		t.Fatal(err)
	}
	svc := &probeSvc{live: conv, steps: []probeStep{
		{refuse: []enum.Modality{enum.ModalityImage, enum.ModalityAudio}},
		{refuse: []enum.Modality{enum.ModalityImage, enum.ModalityAudio}},
		{refuse: []enum.Modality{enum.ModalityImage, enum.ModalityAudio}},
		{text: "done"},
	}}
	model := roomModel(t, enum.ModalityText, enum.ModalityImage, enum.ModalityAudio)
	if err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, model, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	// Original + two single probes + the combined one.
	if len(svc.calls) != 4 {
		t.Fatalf("provider calls = %d, want 4 (send + 2 singles + combined)", len(svc.calls))
	}
	last := svc.calls[len(svc.calls)-1]
	if !last.model.RefusesInput(enum.ModalityAudio) || !last.model.RefusesInput(enum.ModalityImage) {
		t.Fatal("the combined probe did not refuse both modalities")
	}
	if len(last.carried) != 0 {
		t.Fatalf("combined probe carried %v, want no media", last.carried)
	}
	got := conv.RefusedInputs("", "m1")
	if !refused(got, enum.ModalityAudio) || !refused(got, enum.ModalityImage) || len(got) != 2 {
		t.Fatalf("RefusedInputs = %v, want [audio image]", got)
	}
}

// A provider that 400s with and without media teaches nothing: every probe
// fails the same way, the turn surfaces the ORIGINAL refusal — not the last
// probe's — and the room learns nothing, so the next turn probes again.
func TestMediaRefusalAllProbesFailSurfacesOriginal(t *testing.T) {
	d := mediaDeps(t, 100)
	user, _ := entity.NewMessage(enum.RoleUser, "listen to this")
	user.AddAttachment(mediaAttachment(t, "file:///tmp/tone.wav", "audio/wav", "tone.wav"))
	conv := refusalRoom(t, d, user)
	svc := &probeSvc{live: conv, steps: []probeStep{{alwaysRefuse: true}}}
	err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, roomModel(t), svc, nil, nil, valueobject.TurnOrigin{})
	if err == nil {
		t.Fatal("the turn succeeded against a provider that refuses everything")
	}
	// One original send plus the single [audio] probe — the request without
	// media was refused too, so there is nothing left to learn.
	if len(svc.calls) != 2 {
		t.Fatalf("provider calls = %d, want 2 (send + one probe)", len(svc.calls))
	}
	if ae := apperror.As(err); ae.StatusCode() != 400 || !strings.Contains(ae.Error(), "attempt 1") {
		t.Fatalf("surfaced error = %v, want the original 400 (attempt 1), not a probe's", err)
	}
	if got := conv.RefusedInputs("", "m1"); len(got) != 0 {
		t.Fatalf("RefusedInputs = %v, want nothing learned", got)
	}
}

// A 400 with no media in history is not a media refusal: exactly one
// request goes out and the error surfaces as before.
func TestMediaRefusalNoMediaIsOneRequest(t *testing.T) {
	d := mediaDeps(t, 100)
	user, _ := entity.NewMessage(enum.RoleUser, "hello")
	conv := refusalRoom(t, d, user)
	svc := &probeSvc{live: conv, steps: []probeStep{{alwaysRefuse: true}}}
	err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, roomModel(t), svc, nil, nil, valueobject.TurnOrigin{})
	if err == nil {
		t.Fatal("the turn succeeded against a refusing provider")
	}
	if len(svc.calls) != 1 {
		t.Fatalf("provider calls = %d, want exactly 1", len(svc.calls))
	}
}

// A room already stuck — refused media sitting in history from before the
// learning existed — heals on the next turn: the probe resends without it,
// the room records the refusal, and the turn completes.
func TestMediaRefusalHealsAlreadyStuckRoom(t *testing.T) {
	d := mediaDeps(t, 100)
	user, _ := entity.NewMessage(enum.RoleUser, "what does the recording say")
	user.AddAttachment(mediaAttachment(t, "file:///tmp/tone.wav", "audio/wav", "tone.wav"))
	conv := refusalRoom(t, d, user)
	svc := &probeSvc{live: conv, steps: []probeStep{
		{refuse: []enum.Modality{enum.ModalityAudio}},
		{text: "the meeting is at nine"},
	}}
	if err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, roomModel(t), svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	if len(svc.calls) != 2 {
		t.Fatalf("provider calls = %d, want 2 (refused send + probe)", len(svc.calls))
	}
	if got := conv.RefusedInputs("", "m1"); !slices.Equal(got, []enum.Modality{enum.ModalityAudio}) {
		t.Fatalf("RefusedInputs = %v, want [audio]", got)
	}
	if conv.Last().Content() != "the meeting is at nine" {
		t.Fatalf("reply = %q, want the probe's answer", conv.Last().Content())
	}
}

// After the refusal lands, read_media in the SAME turn sees it through the
// rebound context: the stub's second call gets a definite no and answers
// text — the transcript path the real tool takes — while the turn's later
// sends keep the probe model.
func TestMediaRefusalReadMediaTranscribesAfterLearning(t *testing.T) {
	d := mediaDeps(t, 100)
	user, _ := entity.NewMessage(enum.RoleUser, "what does the recording say")
	conv := refusalRoom(t, d, user)
	tool := &readMediaStub{}
	svc := &probeSvc{live: conv, steps: []probeStep{
		{tool: "read_media", input: `{"path":"tone.wav"}`},
		{refuse: []enum.Modality{enum.ModalityAudio}},
		{tool: "read_media", input: `{"path":"tone.wav"}`},
		{text: "done"},
	}}
	driver := EnvironmentBundle{Tools: map[string]dservice.Tool{"read_media": tool}}
	if err := d.runTurn(t.Context(), "room", conv, driver, nil, roomModel(t), svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	// calls: 0 tool ask, 1 refused send, 2 probe (emits the second tool
	// call), 3 final answer.
	if len(svc.calls) != 4 {
		t.Fatalf("provider calls = %d, want 4", len(svc.calls))
	}
	if len(tool.calls) != 2 {
		t.Fatalf("read_media calls = %d, want 2", len(tool.calls))
	}
	if tool.calls[1] != (acceptVerdict{accepted: false, known: true}) {
		t.Fatalf("second tool verdict = %+v, want refused (false, true)", tool.calls[1])
	}
	// The probe model stays for the rest of the turn — the post-tool send
	// still refuses audio, so no refused media re-enters the request.
	if !svc.calls[3].model.RefusesInput(enum.ModalityAudio) {
		t.Fatal("the send after the tool lost the probe model's refusal")
	}
	if refused(svc.calls[3].carried, enum.ModalityAudio) {
		t.Fatalf("post-tool send carried %v, want no audio", svc.calls[3].carried)
	}
	// The transcript text reached history as the tool's answer.
	found := false
	for _, m := range conv.Messages() {
		for _, tc := range m.ToolCalls() {
			if strings.Contains(tc.Output(), "meeting is at nine") {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("the transcript never reached the recorded tool output")
	}
}

// A fold encodes the room's history exactly as the turn does: with the
// refusal learned, the compaction request carries the placeholder, not the
// refused media.
func TestCompactionEncodesRefusedMediaAsPlaceholder(t *testing.T) {
	d := mediaDeps(t, 100)
	user, _ := entity.NewMessage(enum.RoleUser, "listen to this")
	user.AddAttachment(mediaAttachment(t, "file:///tmp/tone.wav", "audio/wav", "tone.wav"))
	reply, _ := entity.NewMessage(enum.RoleAssistant, "heard it")
	follow, _ := entity.NewMessage(enum.RoleUser, "and now?")
	conv := refusalRoom(t, d, user, reply, follow)
	conv.RefuseInput("", "m1", enum.ModalityAudio)
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	svc := &probeSvc{live: conv, steps: []probeStep{{text: "checkpoint"}}}
	if err := d.compact(t.Context(), "room", conv, EnvironmentBundle{}, nil, roomModel(t), svc, 1, nil); err != nil {
		t.Fatal(err)
	}
	if len(svc.folds) == 0 {
		t.Fatal("compaction never sent its scratch request")
	}
	fold := svc.folds[0]
	if !fold.model.RefusesInput(enum.ModalityAudio) {
		t.Fatal("the fold's model does not carry the room's refusal")
	}
	if refused(fold.carried, enum.ModalityAudio) {
		t.Fatalf("fold carried %v, want no refused audio", fold.carried)
	}
	// The learning survives the fold's own meta write.
	reloaded, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded.RefusedInputs("", "m1"); !slices.Equal(got, []enum.Modality{enum.ModalityAudio}) {
		t.Fatalf("persisted RefusedInputs after fold = %v, want [audio]", got)
	}
}

// A probe that fails for a reason that is not a content refusal — a 500
// that burned its retries — proves nothing about the media: probing stops
// there instead of trying the remaining sets, the probe's own error is
// what surfaces (not the original refusal), and nothing is learned.
func TestMediaRefusalProbeServerErrorStopsProbing(t *testing.T) {
	d := mediaDeps(t, 100)
	user, _ := entity.NewMessage(enum.RoleUser, "look at this")
	user.AddAttachment(mediaAttachment(t, "file:///tmp/shot.png", "image/png", "shot.png"))
	later, _ := entity.NewMessage(enum.RoleUser, "and listen")
	later.AddAttachment(mediaAttachment(t, "file:///tmp/tone.wav", "audio/wav", "tone.wav"))
	conv := refusalRoom(t, d, user)
	conv.Append(later)
	if _, err := d.Convs.AppendMessage(t.Context(), "room", later); err != nil {
		t.Fatal(err)
	}
	svc := &probeSvc{live: conv, steps: []probeStep{
		{refuse: []enum.Modality{enum.ModalityImage, enum.ModalityAudio}},
		{status: 500}, {status: 500}, {status: 500},
	}}
	err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, roomModel(t), svc, nil, nil, valueobject.TurnOrigin{})
	if err == nil {
		t.Fatal("the turn succeeded against a provider that never answers")
	}
	// The original send plus the first probe's three attempts (a 500 is
	// transient, so it rides the retry path to exhaustion). The [image]
	// and [audio image] sets never went out.
	if len(svc.calls) != 4 {
		t.Fatalf("provider calls = %d, want 4 (send + one probe's retries), probing continued past a non-refusal", len(svc.calls))
	}
	if !svc.calls[1].model.RefusesInput(enum.ModalityAudio) {
		t.Fatal("the first probe did not refuse audio alone")
	}
	if ae := apperror.As(err); ae.StatusCode() != 500 {
		t.Fatalf("surfaced error = %v, want the probe's 500, not the original 400", err)
	}
	if got := conv.RefusedInputs("", "m1"); len(got) != 0 {
		t.Fatalf("RefusedInputs = %v, want nothing learned", got)
	}
}
