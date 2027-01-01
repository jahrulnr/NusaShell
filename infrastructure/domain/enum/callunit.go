package enum

// CallUnit is what a provider counts when it does not bill by the token.
type CallUnit string

const (
	// CallUnitImage is one generated image.
	CallUnitImage CallUnit = "image"
	// CallUnitCharacter is one character of text read aloud.
	CallUnitCharacter CallUnit = "character"
	// CallUnitSecond is one second of audio or video.
	CallUnitSecond CallUnit = "second"
	// CallUnitSearch is one search or rerank query.
	CallUnitSearch CallUnit = "search"
	// CallUnitCall is the call itself, whatever it returned.
	CallUnitCall CallUnit = "call"
)
