package enum

// CallPurpose is why the harness made one model call: the owner's turn,
// a compaction handoff, a generated title, a guard check, or any other
// utility work. It rides the call's context (see
// valueobject.WithCallPurpose) so adapters record it without knowing who
// asked.
type CallPurpose string

const (
	// CallPurposeTurn is one provider leg of a conversation turn.
	CallPurposeTurn CallPurpose = "turn"
	// CallPurposeCompact is a compaction handoff request.
	CallPurposeCompact CallPurpose = "compact"
	// CallPurposeKeepAlive is a request sent only to keep a prompt cache warm.
	CallPurposeKeepAlive CallPurpose = "keepalive"
	// CallPurposeTitle is the utility call that names a thread.
	CallPurposeTitle CallPurpose = "title"
	// CallPurposeGuard is the guard's one judging call (ADR-0015 §4).
	CallPurposeGuard CallPurpose = "guard"
	// CallPurposeUtility is everything else — the default when a call
	// carries no purpose tag.
	CallPurposeUtility CallPurpose = "utility"
	// The media kinds: one generation call each — image, video, speech,
	// transcription, music (migration 0063 widened the stored CHECK).
	CallPurposeImage         CallPurpose = "image"
	CallPurposeVideo         CallPurpose = "video"
	CallPurposeSpeech        CallPurpose = "speech"
	CallPurposeTranscription CallPurpose = "transcription"
	CallPurposeMusic         CallPurpose = "music"
	// CallPurposeEmbedding turns texts into vectors.
	CallPurposeEmbedding CallPurpose = "embedding"
	// CallPurposeRerank scores documents against a query.
	CallPurposeRerank CallPurpose = "rerank"
	// CallPurposeSearch is one web search.
	CallPurposeSearch CallPurpose = "search"
)

// MediaPurposes are the purposes whose answer is a file or a transcript.
// Their price is per image, second, character, or output token, so a count
// of input tokens alone prices none of them.
var MediaPurposes = []CallPurpose{
	CallPurposeImage, CallPurposeVideo, CallPurposeSpeech, CallPurposeTranscription, CallPurposeMusic,
}

// UnitPurposes are the purposes the unit price list covers; every other
// purpose is a text call, priced by the token from the text price list.
var UnitPurposes = append([]CallPurpose{CallPurposeEmbedding, CallPurposeRerank, CallPurposeSearch}, MediaPurposes...)

// String returns the stored purpose value.
func (p CallPurpose) String() string { return string(p) }

// ParseCallPurpose validates a stored or input purpose.
func ParseCallPurpose(v string) (CallPurpose, bool) {
	switch p := CallPurpose(v); p {
	case CallPurposeTurn, CallPurposeCompact, CallPurposeKeepAlive, CallPurposeTitle, CallPurposeGuard, CallPurposeUtility,
		CallPurposeImage, CallPurposeVideo, CallPurposeSpeech, CallPurposeTranscription, CallPurposeMusic,
		CallPurposeEmbedding, CallPurposeRerank, CallPurposeSearch:
		return p, true
	}
	return "", false
}
