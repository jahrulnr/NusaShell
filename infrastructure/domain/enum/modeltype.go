package enum

// ModelType is the kind of model a provider's catalog declares. Only the
// chat kinds — text and text-speech — serve a chat turn; see
// entity.Model.ServesChat.
type ModelType string

const (
	ModelTypeText          ModelType = "text"
	ModelTypeTextSpeech    ModelType = "text-speech" // text chat plus the provider's speech endpoint
	ModelTypeEmbedding     ModelType = "embedding"
	ModelTypeVideo         ModelType = "video"         // text/image/sound to video
	ModelTypeImage         ModelType = "image"         // text/image to image
	ModelTypeSpeech        ModelType = "speech"        // text to speech (TTS)
	ModelTypeTranscription ModelType = "transcription" // speech/audio to text (STT)
	ModelTypeAudio         ModelType = "audio"         // other audio (audio understanding)
	ModelTypeMusic         ModelType = "music"         // a generated music track, priced per request
	ModelTypeRerank        ModelType = "rerank"
	ModelTypeDecision      ModelType = "decision" // answers only from caller-supplied choices
	ModelTypeRealtime      ModelType = "realtime" // live bidirectional session (voice/text), not a request/response turn
)

func (t ModelType) String() string {
	return string(t)
}

// PerItemBilled reports whether the kind's calls bill per item on a media
// wire instead of per token — image, video, speech, transcription, audio,
// and music. A zero token rate card cannot price such a model: its zeros
// say only "not billed by tokens".
func (t ModelType) PerItemBilled() bool {
	switch t {
	case ModelTypeVideo, ModelTypeImage, ModelTypeSpeech,
		ModelTypeTranscription, ModelTypeAudio, ModelTypeMusic:
		return true
	}
	return false
}

func ParseModelType(v string) (ModelType, bool) {
	switch t := ModelType(v); t {
	case ModelTypeText, ModelTypeTextSpeech, ModelTypeEmbedding, ModelTypeVideo, ModelTypeImage,
		ModelTypeSpeech, ModelTypeTranscription, ModelTypeAudio, ModelTypeMusic,
		ModelTypeRerank, ModelTypeDecision, ModelTypeRealtime:
		return t, true
	}
	return "", false
}
