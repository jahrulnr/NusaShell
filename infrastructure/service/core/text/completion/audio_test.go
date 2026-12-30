package textcompletion

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
	coretext "github.com/jahrulnr/nusashell/infrastructure/service/core/text"
)

// reroute sends every request to one test server, whatever host it names —
// the family tests need real provider endpoints (api.openai.com,
// openrouter.ai) without leaving the process.
type reroute struct{ to *url.URL }

func (r reroute) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.URL.Scheme, req.URL.Host = r.to.Scheme, r.to.Host
	return http.DefaultTransport.RoundTrip(req)
}

// audioWAV is a minimal RIFF/WAVE payload — enough for the byte sniffer to
// name it audio/wave.
var audioWAV = []byte("RIFF\x24\x00\x00\x00WAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00\x44\xac\x00\x00\x88\x58\x01\x00\x02\x00\x10\x00data\x00\x00\x00\x00")

// audioOutputs builds a conversation-owned media store under a temp dir
// with room c1 already present — Keep refuses a conversation that has no
// directory.
func audioOutputs(t *testing.T) drepo.ToolOutput {
	t.Helper()
	root := filepath.Join(t.TempDir(), "conversations")
	out, err := repoconversation.NewToolOutputRepository(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "c1"), 0o755); err != nil {
		t.Fatal(err)
	}
	return out
}

// audioService builds a service whose requests reroute to srv and whose
// kept media lands in a temp conversation store.
func audioService(t *testing.T, srv *httptest.Server) *Service {
	t.Helper()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return New(coretext.Options{
		Client:      &http.Client{Transport: reroute{to: u}},
		FileStore:   repoworkspace.NewLocal(),
		ToolOutputs: audioOutputs(t),
	})
}

func audioProvider(t *testing.T, endpoint string, stream bool) *aggregate.Provider {
	t.Helper()
	prov, err := aggregate.NewProvider("test", "t", endpoint, enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	prov.SetCredential(valueobject.NewAPIKeyCredential("sk-test"))
	if stream {
		prov.EnableStream()
	} else {
		prov.DisableStream()
	}
	return &prov
}

func audioModel(t *testing.T) entity.Model {
	t.Helper()
	m, err := entity.NewModel("gpt-audio")
	if err != nil {
		t.Fatal(err)
	}
	m.SetInputModalities([]enum.Modality{enum.ModalityText, enum.ModalityAudio})
	m.SetOutputModalities([]enum.Modality{enum.ModalityText, enum.ModalityAudio})
	return m
}

func audioConv(t *testing.T) *aggregate.Conversation {
	t.Helper()
	conv := newConv(t)
	u, _ := entity.NewMessage(enum.RoleUser, "say something")
	conv.Append(u)
	return conv
}

// keptAudio returns the media event's stored bytes — the turn record's
// file reference, never the payload itself.
func keptAudio(t *testing.T, evs []event.TurnEvent) (valueobject.Attachment, []byte) {
	t.Helper()
	for _, e := range evs {
		if e.Kind() != enum.TurnEventMedia {
			continue
		}
		att := e.Media()
		raw, err := os.ReadFile(strings.TrimPrefix(att.URI(), "file://"))
		if err != nil {
			t.Fatal(err)
		}
		return att, raw
	}
	t.Fatal("no media event on the turn")
	return valueobject.Attachment{}, nil
}

func TestChatAudioOpenAIUnary(t *testing.T) {
	var captured RequestBody
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&captured)
		json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"index": 0, "finish_reason": "stop",
				"message": map[string]any{"role": "assistant", "content": "hello",
					"audio": map[string]any{
						"data":       base64.StdEncoding.EncodeToString(audioWAV),
						"transcript": "hello",
					}}}},
			"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15},
		})
	}))
	defer srv.Close()
	svc := audioService(t, srv)
	prov := audioProvider(t, "https://api.openai.com/v1", false)

	conv := audioConv(t)
	ev, h := events()
	reply, err := svc.Send(t.Context(), conv, prov, "sk-test", "", audioModel(t), h)
	conv.ApplyReply(reply)
	if err != nil {
		t.Fatal(err)
	}

	// OpenAI's shape: text-then-audio modalities, the fixed voice/format.
	if strings.Join(captured.Modalities, ",") != "text,audio" {
		t.Fatalf("modalities = %v", captured.Modalities)
	}
	if captured.Audio == nil || captured.Audio.Voice != "alloy" || captured.Audio.Format != "wav" {
		t.Fatalf("audio option = %+v", captured.Audio)
	}
	if captured.Stream {
		t.Fatal("unary provider sent stream:true")
	}

	att, raw := keptAudio(t, *ev)
	if att.Modality() != enum.ModalityAudio || att.MediaType() != "audio/wav" {
		t.Fatalf("attachment = %s %s", att.MediaType(), att.Modality())
	}
	if string(raw) != string(audioWAV) {
		t.Fatalf("stored audio = %d bytes, want the fixture", len(raw))
	}
	if conv.Last().Content() != "hello" {
		t.Fatalf("content = %q", conv.Last().Content())
	}
}

func TestChatAudioOpenRouterStream(t *testing.T) {
	var captured RequestBody
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/api/v1/chat/completions") {
			t.Errorf("path = %s", r.URL.Path)
		}
		json.NewDecoder(r.Body).Decode(&captured)
		w.Header().Set("Content-Type", "text/event-stream")
		// FakeAgents' shape: the base64 payload split into string
		// fragments — only the concatenation decodes.
		encoded := base64.StdEncoding.EncodeToString(audioWAV)
		mid := len(encoded)/2 + 1 // deliberately off a 4-char boundary
		for _, c := range []string{encoded[:mid], encoded[mid:]} {
			payload, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{
				"index": 0, "delta": map[string]any{"audio": map[string]any{"data": c}}}}})
			w.Write([]byte("data: " + string(payload) + "\n\n"))
		}
		for _, c := range []string{"Hello ", "there."} {
			payload, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{
				"index": 0, "delta": map[string]any{"content": c}}}})
			w.Write([]byte("data: " + string(payload) + "\n\n"))
		}
		for _, c := range []string{"Hello ", "there."} {
			payload, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{
				"index": 0, "delta": map[string]any{"audio": map[string]any{"transcript": c}}}}})
			w.Write([]byte("data: " + string(payload) + "\n\n"))
		}
		w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":5,\"total_tokens\":15}}\n\n"))
		w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()

	// The /api/v1 mount is the OpenRouter surface — no host rename needed,
	// and no reroute client: the endpoint itself is the test server.
	svc := New(coretext.Options{
		FileStore:   repoworkspace.NewLocal(),
		ToolOutputs: audioOutputs(t),
	})
	prov := audioProvider(t, srv.URL+"/api/v1", false) // unary preference — audio forces stream

	conv := audioConv(t)
	ev, h := events()
	reply, err := svc.Send(t.Context(), conv, prov, "sk-test", "", audioModel(t), h)
	conv.ApplyReply(reply)
	if err != nil {
		t.Fatal(err)
	}

	// OpenRouter's shape: audio-then-text modalities, stream forced on.
	if strings.Join(captured.Modalities, ",") != "audio,text" {
		t.Fatalf("modalities = %v", captured.Modalities)
	}
	if !captured.Stream || captured.StreamOptions == nil || !captured.StreamOptions.IncludeUsage {
		t.Fatalf("stream options = %+v stream=%v", captured.StreamOptions, captured.Stream)
	}
	if captured.Audio == nil || captured.Audio.Voice != "alloy" || captured.Audio.Format != "wav" {
		t.Fatalf("audio option = %+v", captured.Audio)
	}

	att, raw := keptAudio(t, *ev)
	if att.Modality() != enum.ModalityAudio {
		t.Fatalf("attachment modality = %s", att.Modality())
	}
	if string(raw) != string(audioWAV) {
		t.Fatalf("stored audio = %d bytes, want the %d-byte fixture", len(raw), len(audioWAV))
	}
	if conv.Last().Content() != "Hello there." {
		t.Fatalf("content = %q", conv.Last().Content())
	}
}

func TestChatAudioPlainTextOnUnknownHost(t *testing.T) {
	var sent map[string]json.RawMessage
	svc, prov, _ := newService(t, false, func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&sent)
		json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"index": 0, "finish_reason": "stop",
				"message": map[string]any{"role": "assistant", "content": "hello"}}},
			"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15},
		})
	})

	// The test server is the endpoint: an unknown host with no verified
	// chat-audio surface, so the audio-capable model chats in plain text.
	conv := audioConv(t)
	ev, h := events()
	reply, err := svc.Send(t.Context(), conv, prov, "sk-test", "", audioModel(t), h)
	conv.ApplyReply(reply)
	if err != nil {
		t.Fatal(err)
	}

	for _, k := range []string{"audio", "modalities"} {
		if v, ok := sent[k]; ok {
			t.Fatalf("request carried %q: %s", k, v)
		}
	}
	for _, e := range *ev {
		if e.Kind() == enum.TurnEventMedia {
			t.Fatal("media event on a plain text reply")
		}
	}
	if conv.Last().Content() != "hello" {
		t.Fatalf("content = %q", conv.Last().Content())
	}
}
