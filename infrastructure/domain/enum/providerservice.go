package enum

// ProviderService is the billing service a provider endpoint belongs to —
// "OpenAI" the API and "OpenAI" the ChatGPT plan share a name but bill
// differently. A model call captures it at dispatch so telemetry keeps the
// two apart even after the provider's endpoint is edited; rows written
// before the column existed, and agent calls that have no provider
// endpoint, read unknown. The set is closed: a service this enum does not
// name is other, never a guess.
type ProviderService string

const (
	ServiceUnknown     ProviderService = "unknown"
	ServiceOpenAIAPI   ProviderService = "openai_api"
	ServiceChatGPTPlan ProviderService = "chatgpt_plan"
	ServiceOther       ProviderService = "other"
)

func (s ProviderService) String() string {
	// The zero value reads as unknown, matching the column default a
	// writer that never classified its call leaves behind.
	if s == "" {
		return string(ServiceUnknown)
	}
	return string(s)
}

// ParseProviderService reads a stored or wire service value. Anything
// outside the closed set — including the empty string — answers
// ServiceUnknown with ok=false, so a caller that wants the safe default
// can ignore ok.
func ParseProviderService(v string) (ProviderService, bool) {
	switch s := ProviderService(v); s {
	case ServiceUnknown, ServiceOpenAIAPI, ServiceChatGPTPlan, ServiceOther:
		return s, true
	}
	return ServiceUnknown, false
}
