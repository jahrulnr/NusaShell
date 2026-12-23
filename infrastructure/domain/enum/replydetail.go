package enum

// ReasoningSummary is how detailed an OpenAI model's published thinking
// summary should be. Unset keeps the adapter's default: an automatic summary
// when an effort is set, none asked otherwise.
type ReasoningSummary string

const (
	ReasoningSummaryAuto     ReasoningSummary = "auto"
	ReasoningSummaryConcise  ReasoningSummary = "concise"
	ReasoningSummaryDetailed ReasoningSummary = "detailed"
)

func (s ReasoningSummary) String() string { return string(s) }

// ParseReasoningSummary accepts the wire values; unset is not one of them.
func ParseReasoningSummary(v string) (ReasoningSummary, bool) {
	switch s := ReasoningSummary(v); s {
	case ReasoningSummaryAuto, ReasoningSummaryConcise, ReasoningSummaryDetailed:
		return s, true
	}
	return "", false
}

// Verbosity is how long an OpenAI model's answer runs. It does not change the
// thinking. Unset sends nothing and the provider's default applies.
type Verbosity string

const (
	VerbosityLow    Verbosity = "low"
	VerbosityMedium Verbosity = "medium"
	VerbosityHigh   Verbosity = "high"
)

func (v Verbosity) String() string { return string(v) }

// ParseVerbosity accepts the wire values; unset is not one of them.
func ParseVerbosity(s string) (Verbosity, bool) {
	switch v := Verbosity(s); v {
	case VerbosityLow, VerbosityMedium, VerbosityHigh:
		return v, true
	}
	return "", false
}
