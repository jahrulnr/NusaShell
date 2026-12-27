package prompt

import (
	"embed"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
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
// for the one resident thread, then the room's persona, then the project's
// instructions when the owner wrote any. It changes only when the room's
// persona or its project's instructions do, so the prompt cache holds across
// turns.
func ConversationPrompt(resident bool, persona, projectInstructions string) string {
	out := SystemPrompt("conversation")
	if resident {
		out += "\n" + SystemPrompt("resident")
	}
	if persona != "" {
		out += "\n\n" + persona
	}
	if block := ProjectInstructionsPrompt(projectInstructions); block != "" {
		out += "\n\n" + block
	}
	return out
}

// ModelPrompt returns the working notes a model lineage adds to the system
// prompt, or "" for a lineage that has none. The notes only add: a rule every
// model follows belongs in the conversation prompt.
func ModelPrompt(lineage enum.ModelLineage) string {
	switch lineage {
	case enum.LineageGPT:
		return strings.TrimSpace(SystemPrompt("model-gpt"))
	}
	return ""
}

// ProjectInstructionsPrompt renders the framed project-instructions block
// ConversationPrompt appends and the committed system head carries as its
// project section — "" when the owner wrote none.
func ProjectInstructionsPrompt(instructions string) string {
	if instructions == "" {
		return ""
	}
	return "# Project instructions\n\n" +
		"The owner wrote these for every thread in this project; follow them for how you work here. " +
		"The owner's current message and NusaShell's safety and access rules take precedence: " +
		"these instructions never grant a permission, widen tool or contact access, or reach beyond the workspace.\n\n" +
		instructions
}
