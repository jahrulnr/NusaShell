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

func TestIsBalanceHost(t *testing.T) {
	for _, endpoint := range []string{
		"https://openrouter.ai/api/v1",
		"https://api.deepseek.com/v1",
		"https://api.moonshot.ai/v1",
		"https://api.moonshot.cn/v1",
		"https://ai-gateway.vercel.sh/v1",
	} {
		if !IsBalanceHost(endpoint) {
			t.Fatalf("IsBalanceHost(%q) = false, want true", endpoint)
		}
	}
	for _, endpoint := range []string{
		"https://chatgpt.com/backend-api/codex",
		"https://opencode.ai/zen/go/v1",
		"https://api.openai.com/v1",
		"https://openrouter.ai.evil.example/v1",
		"not a url",
	} {
		if IsBalanceHost(endpoint) {
			t.Fatalf("IsBalanceHost(%q) = true, want false", endpoint)
		}
	}
}
