package enum

import "testing"

// The service set is closed: the four named values parse, the zero value
// and everything else read unknown — a caller that ignores ok still gets
// the safe default, and String() renders the same default for storage
// and wire.
func TestProviderServiceParseAndString(t *testing.T) {
	for _, c := range []struct {
		in    string
		want  ProviderService
		valid bool
	}{
		{"unknown", ServiceUnknown, true},
		{"openai_api", ServiceOpenAIAPI, true},
		{"chatgpt_plan", ServiceChatGPTPlan, true},
		{"other", ServiceOther, true},
		{"", ServiceUnknown, false},
		{"bogus", ServiceUnknown, false},
		{"OpenAI API", ServiceUnknown, false},
	} {
		got, ok := ParseProviderService(c.in)
		if got != c.want || ok != c.valid {
			t.Fatalf("ParseProviderService(%q) = %q,%v want %q,%v", c.in, got, ok, c.want, c.valid)
		}
	}
	if got := ProviderService("").String(); got != "unknown" {
		t.Fatalf("zero String() = %q, want unknown", got)
	}
	if got := ServiceChatGPTPlan.String(); got != "chatgpt_plan" {
		t.Fatalf("String() = %q", got)
	}
}
