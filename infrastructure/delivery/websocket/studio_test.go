package websocket_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	httpdelivery "github.com/jahrulnr/nusashell/infrastructure/delivery/http"
	wsconversation "github.com/jahrulnr/nusashell/infrastructure/delivery/websocket/conversation"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	repoprovider "github.com/jahrulnr/nusashell/infrastructure/repository/provider"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
)

type studioMediaFake struct{}

func (studioMediaFake) GenerateImageWith(context.Context, string, string, valueobject.MediaOptions, dservice.ImageRequest) ([]dservice.Media, error) {
	return []dservice.Media{{MediaType: "image/png", Data: []byte("png")}}, nil
}
func (studioMediaFake) GenerateVideoWith(context.Context, string, string, valueobject.MediaOptions, dservice.VideoRequest, dservice.VideoProgress) (dservice.Media, error) {
	return dservice.Media{MediaType: "video/mp4", Data: []byte("mp4")}, nil
}
func (studioMediaFake) SpeakWith(context.Context, string, string, valueobject.MediaOptions, dservice.SpeechRequest) (dservice.Media, error) {
	return dservice.Media{MediaType: "audio/mpeg", Data: []byte("mp3")}, nil
}
func (studioMediaFake) GenerateMusicWith(context.Context, string, string, valueobject.MediaOptions, dservice.MusicRequest) (dservice.MusicResult, error) {
	return dservice.MusicResult{MediaType: "audio/wav", Audio: []byte("wav")}, nil
}

// httptestServerShim hides httptest from the fixture type so helper returns stay compact.
type httptestServerShim struct{ close func() }

func (s *httptestServerShim) Close() { s.close() }

func newStudioWS(t *testing.T) (*httptestServerShim, *wsconversation.Hub, *appconversation.ConversationApp, string) {
	t.Helper()
	prov, err := aggregate.NewProvider("gw1", "stub", "http://unused", enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	img, err := entity.NewModel("img")
	if err != nil {
		t.Fatal(err)
	}
	img.SetModelType(enum.ModelTypeImage)
	prov.SetModels([]entity.Model{img})
	secrets, err := reposecret.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer secrets.Close()
	providers := repoprovider.NewProviderRepository(t.TempDir(), secrets)
	if err := providers.Save(t.Context(), &prov); err != nil {
		t.Fatal(err)
	}
	convs := repoconversation.NewConversationRepository(t.TempDir())
	root := t.TempDir()
	app := appconversation.New(convs, providers,
		map[enum.Environment]appjob.EnvironmentDriver{enum.EnvironmentLocal: appjob.EnvironmentBundle{
			WorkspaceStore: repoworkspace.NewLocal(), DefaultRoot: t.TempDir(),
		}},
		config.NewConfig(), nil, "", nil, nil,
		appconversation.WithMedia(studioMediaFake{}, func() (string, error) { return root, nil }), appconversation.WithCredentials(testCredentials{}))
	hub := wsconversation.NewHub(t.Context(), app)
	srv, authority := wsServer(t, hub, httpdelivery.Deps{Conversations: app})
	return &httptestServerShim{close: srv.Close}, hub, app, "http://" + authority
}

func dialStudioWS(t *testing.T, authority string) *websocket.Conn {
	t.Helper()
	h := http.Header{}
	h.Set("Origin", "http://"+authority)
	ws, _, err := websocket.DefaultDialer.Dial("ws://"+authority+"/api/ws", h)
	if err != nil {
		t.Fatal(err)
	}
	return ws
}

func readStudioFrame(t *testing.T, ws *websocket.Conn) (string, map[string]any) {
	t.Helper()
	_ = ws.SetReadDeadline(time.Now().Add(8 * time.Second))
	_, raw, err := ws.ReadMessage()
	if err != nil {
		t.Fatalf("read frame: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("frame json: %v", err)
	}
	typ, _ := doc["type"].(string)
	return typ, doc
}

func TestStudioSendEndToEndProjectsRoomFields(t *testing.T) {
	srv, hub, app, base := newStudioWS(t)
	defer srv.Close()
	defer hub.Shutdown()
	defer func() { _ = app.Shutdown(context.Background()) }()
	authority := strings.TrimPrefix(base, "http://")
	ws := dialStudioWS(t, authority)
	defer ws.Close()

	payload := `{"type":"turn.send","requestId":"studio1","payload":{"providerId":"gw1","modelId":"img","content":"draw","studio":"image","studioOptions":{"endpoint":"openai","options":{"quality":"high"},"providerOptions":{}},"studioParams":{"aspectRatio":"16:9","size":"1024x1024","resolution":"","count":2,"duration":0,"generateAudio":null}}}`
	if err := ws.WriteMessage(websocket.TextMessage, []byte(payload)); err != nil {
		t.Fatal(err)
	}
	convID := ""
	for {
		typ, frame := readStudioFrame(t, ws)
		if typ == "error" || typ == "turn.failed" {
			t.Fatalf("studio send failed: %+v", frame)
		}
		if typ == "turn.completed" {
			convID, _ = frame["conversationId"].(string)
			break
		}
	}
	if convID == "" {
		t.Fatal("turn completed without a conversation id")
	}
	resp, err := http.Get(base + "/api/conversations/" + convID)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("info status %d", resp.StatusCode)
	}
	var info struct {
		Runtime       string         `json:"runtime"`
		Studio        string         `json:"studio"`
		StudioOptions map[string]any `json:"studioOptions"`
		StudioParams  map[string]any `json:"studioParams"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		t.Fatal(err)
	}
	if info.Runtime != "studio" || info.Studio != "image" {
		t.Fatalf("runtime projection = %+v", info)
	}
	if info.StudioOptions["endpoint"] != "openai" || info.StudioOptions["options"].(map[string]any)["quality"] != "high" {
		t.Fatalf("studioOptions projection = %+v", info.StudioOptions)
	}
	if info.StudioParams["aspectRatio"] != "16:9" || info.StudioParams["count"] != 2.0 {
		t.Fatalf("studioParams projection = %+v", info.StudioParams)
	}
}

func TestStudioPayloadValidation(t *testing.T) {
	hub := wsconversation.NewHub(t.Context(), stubSender{})
	defer hub.Shutdown()
	srv, authority := wsServer(t, hub, httpdelivery.Deps{})
	defer srv.Close()
	ws := dialStudioWS(t, authority)
	defer ws.Close()
	for _, tc := range []struct {
		name    string
		payload string
		want    string
	}{
		{"count five", `{"type":"turn.send","requestId":"bad-count","payload":{"content":"x","studio":"image","studioParams":{"count":5}}}`, "studio image count must be between 0 and 4"},
		{"bad kind", `{"type":"turn.send","requestId":"bad-kind","payload":{"content":"x","studio":"text"}}`, "payload.studio must be image, video, speech, or music"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := ws.WriteMessage(websocket.TextMessage, []byte(tc.payload)); err != nil {
				t.Fatal(err)
			}
			typ, frame := readStudioFrame(t, ws)
			if typ != "error" || frame["code"] != "invalid_argument" || !strings.Contains(frame["message"].(string), tc.want) {
				t.Fatalf("frame = %+v, want invalid_argument containing %q", frame, tc.want)
			}
		})
	}
}

func TestStudioWithAgentFailsAsInvalidTurn(t *testing.T) {
	srv, hub, app, base := newStudioWS(t)
	defer srv.Close()
	defer hub.Shutdown()
	defer func() { _ = app.Shutdown(context.Background()) }()
	ws := dialStudioWS(t, strings.TrimPrefix(base, "http://"))
	defer ws.Close()
	if err := ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"turn.send","requestId":"conflict","payload":{"providerId":"gw1","modelId":"img","content":"draw","studio":"image","agentId":"fake"}}`)); err != nil {
		t.Fatal(err)
	}
	for {
		typ, frame := readStudioFrame(t, ws)
		if typ == "error" {
			t.Fatalf("conflict was rejected before admission instead of surfaced as the job refusal: %+v", frame)
		}
		if typ == "turn.failed" {
			payload, _ := frame["payload"].(map[string]any)
			if payload["code"] != "invalid_argument" || payload["status"] != 400.0 {
				t.Fatalf("terminal = %+v, want status 400 invalid_argument", frame)
			}
			break
		}
		if typ == "turn.completed" {
			t.Fatalf("studio+agent completed: %+v", frame)
		}
	}
}
