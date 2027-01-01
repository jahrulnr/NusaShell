package media

import (
	"context"
	"net/http"

	"github.com/gin-gonic/gin"

	appmedia "github.com/jahrulnr/nusashell/application/media"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
)

// OfflineService is the offline speech surface — install status, the
// STT and TTS install/cancel/remove verbs, and the progress events the
// app emits. *appmedia.Offline satisfies it.
type OfflineService interface {
	Status(ctx context.Context) (appmedia.OfflineStatus, error)
	InstallSTT(ctx context.Context, modelID string) error
	CancelSTT(ctx context.Context) error
	RemoveSTT(ctx context.Context) error
	InstallTTS(ctx context.Context, voiceID string, consent bool) error
	CancelTTS()
	RemoveTTS() error
}

// RegisterOffline mounts the offline speech routes under /api. A nil
// service registers nothing.
func RegisterOffline(api *gin.RouterGroup, svc OfflineService) {
	if svc == nil {
		return
	}
	s := &offlineServer{svc: svc}
	api.GET("/media/offline", s.status)
	api.POST("/media/offline/stt/install", s.installSTT)
	api.POST("/media/offline/stt/cancel", s.cancelSTT)
	api.DELETE("/media/offline/stt", s.removeSTT)
	api.POST("/media/offline/tts/install", s.installTTS)
	api.POST("/media/offline/tts/cancel", s.cancelTTS)
	api.DELETE("/media/offline/tts", s.removeTTS)
}

type offlineServer struct{ svc OfflineService }

// offlineStatusResponse is the GET /api/media/offline wire shape.
type offlineStatusResponse struct {
	Platform string             `json:"platform"`
	STT      offlineSTTResponse `json:"stt"`
	TTS      offlineTTSResponse `json:"tts"`
}

type offlineSTTResponse struct {
	Supported       bool                   `json:"supported"`
	EngineInstalled bool                   `json:"engineInstalled"`
	EngineUsable    bool                   `json:"engineUsable"`
	EnginePath      string                 `json:"enginePath"`
	EngineReason    string                 `json:"engineReason"`
	Models          []offlineModelResponse `json:"models"`
	SelectedModel   string                 `json:"selectedModel"`
	Language        string                 `json:"language"`
	Ready           bool                   `json:"ready"`
	Installing      bool                   `json:"installing"`
}

type offlineModelResponse struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	SizeBytes int64  `json:"sizeBytes"`
	Installed bool   `json:"installed"`
}

type offlineTTSResponse struct {
	Supported       bool                   `json:"supported"`
	EngineInstalled bool                   `json:"engineInstalled"`
	EngineUsable    bool                   `json:"engineUsable"`
	EngineReason    string                 `json:"engineReason"`
	PythonFound     bool                   `json:"pythonFound"`
	PythonVersion   string                 `json:"pythonVersion"`
	Voices          []offlineVoiceResponse `json:"voices"`
	SelectedVoice   string                 `json:"selectedVoice"`
	Ready           bool                   `json:"ready"`
	Installing      bool                   `json:"installing"`
}

type offlineVoiceLicenceResponse struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

type offlineVoiceResponse struct {
	ID        string                       `json:"id"`
	Label     string                       `json:"label"`
	Language  string                       `json:"language"`
	SizeBytes int64                        `json:"sizeBytes"`
	Installed bool                         `json:"installed"`
	Licence   *offlineVoiceLicenceResponse `json:"licence"`
}

func (s *offlineServer) status(c *gin.Context) {
	st, err := s.svc.Status(c.Request.Context())
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	out := offlineStatusResponse{
		Platform: st.Platform,
		STT: offlineSTTResponse{
			Supported:       st.STT.Supported,
			EngineInstalled: st.STT.EngineInstalled,
			EngineUsable:    st.STT.Engine.Usable(),
			EnginePath:      st.STT.Engine.Path,
			EngineReason:    st.STT.Engine.Reason,
			SelectedModel:   st.STT.SelectedModel,
			Language:        st.STT.Language,
			Ready:           st.STT.Ready,
			Installing:      st.STT.Installing,
			Models:          make([]offlineModelResponse, 0, len(st.STT.Models)),
		},
		TTS: offlineTTSResponse{
			Supported:       st.TTS.Supported,
			EngineInstalled: st.TTS.EngineInstalled,
			EngineUsable:    st.TTS.Engine.Usable(),
			EngineReason:    st.TTS.Engine.Reason,
			PythonFound:     st.TTS.PythonFound,
			PythonVersion:   st.TTS.PythonVersion,
			SelectedVoice:   st.TTS.SelectedVoice,
			Ready:           st.TTS.Ready,
			Installing:      st.TTS.Installing,
			Voices:          make([]offlineVoiceResponse, 0, len(st.TTS.Voices)),
		},
	}
	for _, m := range st.STT.Models {
		out.STT.Models = append(out.STT.Models, offlineModelResponse{
			ID: m.ID, Label: m.Label, SizeBytes: m.SizeBytes, Installed: m.Installed,
		})
	}
	for _, v := range st.TTS.Voices {
		voice := offlineVoiceResponse{
			ID: v.ID, Label: v.Label, Language: v.Language, SizeBytes: v.SizeBytes, Installed: v.Installed,
		}
		if v.Licence != nil {
			voice.Licence = &offlineVoiceLicenceResponse{Name: v.Licence.Name, URL: v.Licence.URL}
		}
		out.TTS.Voices = append(out.TTS.Voices, voice)
	}
	c.JSON(http.StatusOK, out)
}

// installSTT takes {"model": "<catalog id>"} and answers 202 {"kind":"stt"}
// — the work runs in the background and progress rides the WebSocket.
func (s *offlineServer) installSTT(c *gin.Context) {
	var body struct {
		Model string `json:"model"`
	}
	if !transport.DecodeJSON(c, &body) {
		return
	}
	if err := s.svc.InstallSTT(c.Request.Context(), body.Model); err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"kind": "stt"})
}

// cancelSTT stops the in-flight install; 204 whether or not one ran.
func (s *offlineServer) cancelSTT(c *gin.Context) {
	if err := s.svc.CancelSTT(c.Request.Context()); err != nil {
		transport.RespondError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// removeSTT deletes the engine and every STT model; 409 while an install
// runs.
func (s *offlineServer) removeSTT(c *gin.Context) {
	if err := s.svc.RemoveSTT(c.Request.Context()); err != nil {
		transport.RespondError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// installTTS takes {"voice": "<catalog id>", "consent": bool} and answers
// 202 {"kind":"tts"} — the work runs in the background and progress rides
// the WebSocket.
func (s *offlineServer) installTTS(c *gin.Context) {
	var body struct {
		Voice   string `json:"voice"`
		Consent bool   `json:"consent"`
	}
	if !transport.DecodeJSON(c, &body) {
		return
	}
	if err := s.svc.InstallTTS(c.Request.Context(), body.Voice, body.Consent); err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"kind": "tts"})
}

// cancelTTS stops the in-flight TTS install; 204 whether or not one ran.
func (s *offlineServer) cancelTTS(c *gin.Context) {
	s.svc.CancelTTS()
	c.Status(http.StatusNoContent)
}

// removeTTS deletes the piper engine and every voice; 409 while an
// install runs.
func (s *offlineServer) removeTTS(c *gin.Context) {
	if err := s.svc.RemoveTTS(); err != nil {
		transport.RespondError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
