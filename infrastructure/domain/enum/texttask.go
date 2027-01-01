package enum

import "time"

// TextTask is a feature that needs one plain-text answer from a model and
// no thread: one instruction and one user message in, one answer out,
// nothing kept. A new one-shot feature is one value here, with its purpose,
// prompt, and time limit on the methods below; the runner
// (appconversation.ConversationApp.RunText) owns everything else — which
// runtime answers, the utility agent's busy slot, the time limit, the
// cut-answer check, the usage record, and the errors.
type TextTask string

const (
	// TextTaskTitle names a thread after the owner's first line.
	TextTaskTitle TextTask = "title"
	// TextTaskHello is the setup wizard's proof that a model or an agent
	// really answers.
	TextTaskHello TextTask = "hello"
	// TextTaskCommitMessage writes a commit message for staged changes.
	TextTaskCommitMessage TextTask = "commit_message"
	// TextTaskEnhance rewrites one of the owner's instruction texts.
	TextTaskEnhance TextTask = "enhance"
	// TextTaskMemory is a memory step: suggestions after a compaction, or a
	// step of the nightly pass.
	TextTaskMemory TextTask = "memory"
	// TextTaskWebSearch answers one web search on the search agent.
	TextTaskWebSearch TextTask = "web_search"
)

func (t TextTask) String() string { return string(t) }

// Purpose is what the task's calls record in Telemetry: each task has its
// own, so the owner can see what is using the quota.
func (t TextTask) Purpose() CallPurpose {
	switch t {
	case TextTaskTitle:
		return CallPurposeTitle
	case TextTaskHello:
		return CallPurposeHello
	case TextTaskCommitMessage:
		return CallPurposeCommitMessage
	case TextTaskEnhance:
		return CallPurposeEnhance
	case TextTaskMemory:
		return CallPurposeMemory
	case TextTaskWebSearch:
		return CallPurposeAgentSearch
	}
	return CallPurposeUtility
}

// Prompt is the name of the task's system prompt. A task whose prompt
// depends on what it is asked about takes a variant, joined with a hyphen:
// enhance names the field kind ("enhance-persona") and memory the step
// ("memory-learn").
func (t TextTask) Prompt(variant string) string {
	base := ""
	switch t {
	case TextTaskTitle:
		base = "title"
	case TextTaskHello:
		base = "hello"
	case TextTaskCommitMessage:
		base = "commit-message"
	case TextTaskEnhance:
		base = "enhance"
	case TextTaskMemory:
		base = "memory"
	case TextTaskWebSearch:
		base = "websearch-agent"
	}
	if variant != "" {
		return base + "-" + variant
	}
	return base
}

// Timeout is the most one call of the task may take. A caller's own
// deadline still applies when it is shorter (a web search also runs under
// the tool-call ceiling).
func (t TextTask) Timeout() time.Duration {
	switch t {
	case TextTaskHello:
		return 90 * time.Second
	case TextTaskTitle, TextTaskEnhance:
		return 2 * time.Minute
	case TextTaskWebSearch:
		return 4 * time.Minute
	case TextTaskCommitMessage, TextTaskMemory:
		// A commit message reads a large diff; a memory step reads up to a
		// day of the owner's lines.
		return 5 * time.Minute
	}
	return 2 * time.Minute
}

// ServedByUtility reports whether the task runs on the utility role the
// owner assigned in Settings → Models. The others name their runtime on
// each call: hello greets with the model or agent under test, and web
// search runs on the agent Settings → Web search chose.
func (t TextTask) ServedByUtility() bool {
	switch t {
	case TextTaskTitle, TextTaskCommitMessage, TextTaskEnhance, TextTaskMemory:
		return true
	}
	return false
}

// TextTasks is every task, for tests that must cover each one.
var TextTasks = []TextTask{TextTaskTitle, TextTaskHello, TextTaskCommitMessage, TextTaskEnhance, TextTaskMemory, TextTaskWebSearch}
