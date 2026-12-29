package enum

// HookEvent names one fixed point of a turn where the owner's own hook
// commands run (ADR-0023). The set is closed: an event outside it stays in
// the owner's file and is reported as not used.
type HookEvent string

const (
	// HookEventUserPromptSubmit runs before a message is accepted, for a
	// message someone wrote — the owner, a contact, an automation, or
	// another thread.
	HookEventUserPromptSubmit HookEvent = "UserPromptSubmit"
	// HookEventPreToolUse runs before a tool call executes, after the
	// policy, the argument check, and the guard.
	HookEventPreToolUse HookEvent = "PreToolUse"
	// HookEventPostToolUse runs after a tool call that succeeded.
	HookEventPostToolUse HookEvent = "PostToolUse"
	// HookEventStop runs when the model has finished with no call left.
	HookEventStop HookEvent = "Stop"
)

// HookEvents lists the hook events in turn order — the order Settings draws
// them in.
func HookEvents() []HookEvent {
	return []HookEvent{HookEventUserPromptSubmit, HookEventPreToolUse, HookEventPostToolUse, HookEventStop}
}

// ParseHookEvent reads one event name; ok=false for an event NusaShell does
// not run.
func ParseHookEvent(v string) (HookEvent, bool) {
	switch e := HookEvent(v); e {
	case HookEventUserPromptSubmit, HookEventPreToolUse, HookEventPostToolUse, HookEventStop:
		return e, true
	}
	return "", false
}

func (e HookEvent) String() string { return string(e) }

// UsesMatcher reports whether the event's matcher applies: only the tool
// events carry a tool name to match (ADR-0023 §3). Every other event runs
// every group, whatever its matcher says.
func (e HookEvent) UsesMatcher() bool {
	return e == HookEventPreToolUse || e == HookEventPostToolUse
}
