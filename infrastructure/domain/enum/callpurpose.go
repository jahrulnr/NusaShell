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
	// CallPurposeCritic is one provider leg of a fusion critic's review.
	CallPurposeCritic CallPurpose = "critic"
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
)

// String returns the stored purpose value.
func (p CallPurpose) String() string { return string(p) }

// ParseCallPurpose validates a stored or input purpose.
func ParseCallPurpose(v string) (CallPurpose, bool) {
	switch p := CallPurpose(v); p {
	case CallPurposeTurn, CallPurposeCompact, CallPurposeKeepAlive, CallPurposeTitle, CallPurposeGuard, CallPurposeCritic, CallPurposeUtility,
		CallPurposeImage, CallPurposeVideo, CallPurposeSpeech, CallPurposeTranscription, CallPurposeMusic:
		return p, true
	}
	return "", false
}
