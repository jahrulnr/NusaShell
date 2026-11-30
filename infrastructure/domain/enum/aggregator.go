package enum

// Aggregator names the software a self-hosted provider runs when it
// serves many upstreams behind one OpenAI-shaped API. Its host is the
// owner's, so it cannot be recognized the way a ProviderHost is; the
// provider declares it. Each has its own media and web surfaces, which
// adapters branch on. AggregatorNone is every other provider —
// including OpenRouter, which its host already names.
type Aggregator string

const (
	AggregatorNone       Aggregator = ""
	AggregatorOmniRoute  Aggregator = "omniroute"
	AggregatorNineRouter Aggregator = "9router"
)

func (a Aggregator) String() string {
	return string(a)
}

func ParseAggregator(v string) (Aggregator, bool) {
	switch a := Aggregator(v); a {
	case AggregatorNone, AggregatorOmniRoute, AggregatorNineRouter:
		return a, true
	}
	return "", false
}
