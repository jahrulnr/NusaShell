package prompt

import (
	"embed"
	"strings"
)

//go:embed system/*.md user/*.md persona/*.md
var PromptsFS embed.FS

// SystemPrompt returns embedded system prompt text. Names are code
// literals addressing compile-time assets — a failed lookup is a
// programmer error, so it panics rather than silently disabling the
// prompt.
func SystemPrompt(name string) string {
	if len(name) < 3 || name[len(name)-3:] != ".md" {
		name += ".md"
	}
	data, err := PromptsFS.ReadFile("system/" + name)
	if err != nil {
		panic("prompt: missing embedded system prompt " + name + ": " + err.Error())
	}
	return string(data)
}

// UserPrompt returns embedded user prompt text under the same contract
// as SystemPrompt.
func UserPrompt(name string) string {
	if len(name) < 3 || name[len(name)-3:] != ".md" {
		name += ".md"
	}
	data, err := PromptsFS.ReadFile("user/" + name)
	if err != nil {
		panic("prompt: missing embedded user prompt " + name + ": " + err.Error())
	}
	return string(data)
}

// PersonaPrompt returns the shipped instructions of a built-in persona under
// the same contract as SystemPrompt. The default persona ships empty.
func PersonaPrompt(id string) string {
	data, err := PromptsFS.ReadFile("persona/" + id + ".md")
	if err != nil {
		panic("prompt: missing embedded persona prompt " + id + ": " + err.Error())
	}
	return strings.TrimSpace(string(data))
}

// ConversationPrompt is the system prompt of a harness-run thread: the
// NusaShell assistant prompt, with the resident assistant's role appended
// for the one resident thread, then the room's persona. It changes only when
// the room's persona does, so the prompt cache holds across turns.
func ConversationPrompt(resident bool, persona string) string {
	out := SystemPrompt("conversation")
	if resident {
		out += "\n" + SystemPrompt("resident")
	}
	if persona != "" {
		out += "\n\n" + persona
	}
	return out
}
