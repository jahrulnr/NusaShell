package prompt

import "testing"

// NEVER test prompts, they may change over time and break the tests.

// TestUsedPromptNamesExist pins only the names the code calls — prompt
// *content* is never asserted. A lookup miss now panics (a name is a
// compile-time asset), so this test is the tripwire for a typo or a
// renamed/deleted file.
func TestUsedPromptNamesExist(t *testing.T) {
	for _, name := range []string{"conversation", "commit-message", "memory-learn",
		"enhance-persona", "enhance-project", "enhance-guard", "enhance-contact-brief", "enhance-automation", "model-gpt"} {
		if SystemPrompt(name) == "" {
			t.Fatalf("system prompt %s is empty", name)
		}
	}
	for _, name := range []string{"compaction", "compacted-continue"} {
		if UserPrompt(name) == "" {
			t.Fatalf("user prompt %s is empty", name)
		}
	}
}
