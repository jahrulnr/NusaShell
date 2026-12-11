package enum

// TicketKind is what a board ticket is for.
type TicketKind string

const (
	TicketKindFeature TicketKind = "feature"
	TicketKindBug     TicketKind = "bug"
	TicketKindTask    TicketKind = "task"
)

func (k TicketKind) String() string { return string(k) }

func ParseTicketKind(v string) (TicketKind, bool) {
	switch k := TicketKind(v); k {
	case TicketKindFeature, TicketKindBug, TicketKindTask:
		return k, true
	}
	return "", false
}

// TicketKinds lists kinds in the order input validation names them.
func TicketKinds() []TicketKind {
	return []TicketKind{TicketKindFeature, TicketKindBug, TicketKindTask}
}

// TicketStatus is a ticket's workflow state. It is a filterable field,
// not a board column with rules of its own. done and canceled are terminal
// — no work is owed — and archiving stays a separate visibility state.
type TicketStatus string

const (
	TicketStatusBacklog    TicketStatus = "backlog"
	TicketStatusTodo       TicketStatus = "todo"
	TicketStatusInProgress TicketStatus = "in_progress"
	TicketStatusReview     TicketStatus = "review"
	TicketStatusDone       TicketStatus = "done"
	TicketStatusCanceled   TicketStatus = "canceled"
)

func (s TicketStatus) String() string { return string(s) }

// Terminal reports a status the ticket's work has ended in. Moving into one
// closes the ticket: nothing waits on it any more, so the transition is not
// news for a watcher — while leaving it (a reopen) is.
func (s TicketStatus) Terminal() bool {
	return s == TicketStatusDone || s == TicketStatusCanceled
}

func ParseTicketStatus(v string) (TicketStatus, bool) {
	switch s := TicketStatus(v); s {
	case TicketStatusBacklog, TicketStatusTodo, TicketStatusInProgress, TicketStatusReview, TicketStatusDone, TicketStatusCanceled:
		return s, true
	}
	return "", false
}

// TicketStatuses lists statuses in workflow order.
func TicketStatuses() []TicketStatus {
	return []TicketStatus{TicketStatusBacklog, TicketStatusTodo, TicketStatusInProgress, TicketStatusReview, TicketStatusDone, TicketStatusCanceled}
}

// TicketPriority is how soon a ticket asks for attention.
type TicketPriority string

const (
	TicketPriorityLow    TicketPriority = "low"
	TicketPriorityMedium TicketPriority = "medium"
	TicketPriorityHigh   TicketPriority = "high"
	TicketPriorityUrgent TicketPriority = "urgent"
)

func (p TicketPriority) String() string { return string(p) }

func ParseTicketPriority(v string) (TicketPriority, bool) {
	switch p := TicketPriority(v); p {
	case TicketPriorityLow, TicketPriorityMedium, TicketPriorityHigh, TicketPriorityUrgent:
		return p, true
	}
	return "", false
}

// TicketPriorities lists priorities from lowest to highest.
func TicketPriorities() []TicketPriority {
	return []TicketPriority{TicketPriorityLow, TicketPriorityMedium, TicketPriorityHigh, TicketPriorityUrgent}
}

// TicketActivityKind is what changed on a ticket.
type TicketActivityKind string

const (
	TicketActivityCreated    TicketActivityKind = "created"
	TicketActivityEdited     TicketActivityKind = "edited"
	TicketActivityStatus     TicketActivityKind = "status"
	TicketActivityPriority   TicketActivityKind = "priority"
	TicketActivityTicketKind TicketActivityKind = "kind"
	TicketActivityLabels     TicketActivityKind = "labels"
	TicketActivityAssigned   TicketActivityKind = "assigned"
	TicketActivityBlocked    TicketActivityKind = "blocked"
	TicketActivityArchived   TicketActivityKind = "archived"
	TicketActivityRestored   TicketActivityKind = "restored"
	TicketActivityCommented  TicketActivityKind = "commented"
	TicketActivityAttached   TicketActivityKind = "attached"
	TicketActivityDetached   TicketActivityKind = "detached"
)

func (k TicketActivityKind) String() string { return string(k) }

func ParseTicketActivityKind(v string) (TicketActivityKind, bool) {
	switch k := TicketActivityKind(v); k {
	case TicketActivityCreated, TicketActivityEdited, TicketActivityStatus, TicketActivityPriority,
		TicketActivityTicketKind, TicketActivityLabels, TicketActivityAssigned, TicketActivityBlocked,
		TicketActivityArchived, TicketActivityRestored, TicketActivityCommented, TicketActivityAttached,
		TicketActivityDetached:
		return k, true
	}
	return "", false
}
