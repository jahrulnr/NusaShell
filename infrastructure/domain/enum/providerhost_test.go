package enum

import "testing"

func TestChatGPTProviderHost(t *testing.T) {
	if h, ok := ParseProviderHost("chatgpt.com"); !ok || h != ChatGPT {
		t.Fatalf("ParseProviderHost(chatgpt.com) = %q, %v; want ChatGPT, true", h, ok)
	}
	if !ChatGPT.MatchesEndpoint("https://CHATGPT.COM/backend-api/codex") {
		t.Fatal("ChatGPT.MatchesEndpoint rejected the ChatGPT backend host")
	}
	if ChatGPT.MatchesEndpoint("https://chatgpt.com.evil.example/x") {
		t.Fatal("ChatGPT.MatchesEndpoint accepted a lookalike host")
	}
}
