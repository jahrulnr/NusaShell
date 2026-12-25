package config

import "strings"

// MediaConfig gates the media bridge. Assigning a vision or transcription
// model says who would read a file; this switch says whether files may be
// sent at all — two decisions the owner makes separately. It is off by
// default, and it covers both readings a blind model can ask for: an image
// description and an audio transcript.
type MediaConfig struct {
	// ReadingConsent lets read_media send a file the turn's model cannot take
	// to the model that reads it — models.vision for images,
	// models.transcription for audio. Off: the tool refuses before it reads
	// anything.
	ReadingConsent bool `json:"reading_consent"`
	// STTOfflineModel selects which installed whisper model the offline
	// speech-to-text source uses — a catalog id such as "ggml-small".
	// It runs only when models.transcription assigns no cloud model.
	STTOfflineModel string `json:"stt_offline_model" default:"ggml-small"`
	// STTOfflineLanguage hints whisper's decoding language; "auto"
	// detects it per clip.
	STTOfflineLanguage string `json:"stt_offline_language" default:"auto"`
	// TTSOfflineVoice selects which installed piper voice the offline
	// speech source uses — a catalog id such as
	// "id_ID-news_tts-medium". It runs only when models.speech assigns
	// no cloud model; the owner picks it in Settings → Models, and
	// removing the voice clears it.
	TTSOfflineVoice string `json:"tts_offline_voice"`
}

// Normalize fills the offline speech defaults, then trims them.
func (c *MediaConfig) Normalize() {
	ApplyDefaults(c)
	c.STTOfflineModel = strings.TrimSpace(c.STTOfflineModel)
	c.STTOfflineLanguage = strings.TrimSpace(c.STTOfflineLanguage)
	c.TTSOfflineVoice = strings.TrimSpace(c.TTSOfflineVoice)
}
