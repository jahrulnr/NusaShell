package enum

import "strings"

// RoomRole is what a room is for. Runtime is who runs its turns,
// TurnOriginKind is who started one, and leading a fusion is a runtime
// choice, so none of those is a role; a new kind of room is added here,
// on the matrix methods, and in valueobject.RoomMarks.Role.
type RoomRole string

const (
	RoomOwner    RoomRole = "owner"
	RoomResident RoomRole = "resident"
	RoomWatch    RoomRole = "watch"
	RoomSidekick RoomRole = "sidekick"
	RoomCritic   RoomRole = "critic"
)

// SideRoles are the roles whose rooms work for a fusion lead. A lead has at
// most one live room of each; whatever walks a lead's side rooms walks this
// list.
func SideRoles() []RoomRole { return []RoomRole{RoomSidekick, RoomCritic} }

func (r RoomRole) String() string { return string(r) }

// Listed reports whether the role's rooms list among the owner's
// threads. Owner and resident rooms always do; watch and side rooms only
// when their parent is gone.
func (r RoomRole) Listed(parentExists bool) bool {
	switch r {
	case RoomOwner, RoomResident:
		return true
	case RoomWatch, RoomSidekick, RoomCritic:
		return !parentExists
	}
	return false
}

// Permanent reports whether the room is cleared, never deleted.
func (r RoomRole) Permanent() bool { return r == RoomResident || r == RoomWatch }

// OwnerFacing reports whether the room's turns answer the owner.
func (r RoomRole) OwnerFacing() bool { return r == RoomOwner || r == RoomResident }

// HeadPrompt is the name of the role prompt the room's turns carry, or
// "" for none. It is a prompt name; the text lives in
// infrastructure/prompt.
func (r RoomRole) HeadPrompt() string {
	if r == RoomResident || r == RoomWatch {
		return "resident"
	}
	return ""
}

// SidePrompt is the name of the prompt a side room's turns carry, or ""
// for none. The critic's review-only rule lives in that prompt alone: no
// tool is withheld from it.
func (r RoomRole) SidePrompt() string {
	switch r {
	case RoomSidekick:
		return "fusion-sidekick"
	case RoomCritic:
		return "fusion-critic"
	}
	return ""
}

// FoldsBriefs reports whether a brief sent while the side room works joins
// that work. A critic takes one review at a time, so its second brief is
// refused until the first one ends.
func (r RoomRole) FoldsBriefs() bool { return r == RoomSidekick }

// TakesCheckpoint reports whether a handoff to the role's room carries the
// checkpoint it reviews — plan or result. Only the critic's brief names
// one; every other role's ignores the field.
func (r RoomRole) TakesCheckpoint() bool { return r == RoomCritic }

// TitlePrefix is the display prefix a side room's title carries —
// "Sidekick · ", "Critic · ". A role that works for no lead has none.
func (r RoomRole) TitlePrefix() string {
	if !r.WorksForLead() {
		return ""
	}
	name := r.String()
	return strings.ToUpper(name[:1]) + name[1:] + " · "
}

// ManagesThreads reports whether the role may open, assign, and close
// the owner's threads and projects.
func (r RoomRole) ManagesThreads() bool { return r == RoomResident }

// LoadsChatTools reports whether the role's turns always carry the chat
// tools: only the resident answers the owner's chats, so its chat tools
// are never deferred.
func (r RoomRole) LoadsChatTools() bool { return r == RoomResident }

// NotifiesOwner reports whether the role's turns may message the owner's
// linked chats: NusaBoss does, from its own thread and from the watch room
// its heartbeats run in.
func (r RoomRole) NotifiesOwner() bool { return r == RoomResident || r == RoomWatch }

// RunsOn reports whether the role's turns may run on rt. Owner rooms run
// anywhere; resident, watch, and side rooms need a conversational runtime.
func (r RoomRole) RunsOn(rt Runtime) bool {
	switch r {
	case RoomOwner:
		return true
	case RoomResident, RoomWatch, RoomSidekick, RoomCritic:
		return rt.IsConversational()
	}
	return false
}

// LeadsFusion reports whether the role's room may lead a fusion.
func (r RoomRole) LeadsFusion() bool {
	return r == RoomOwner || r == RoomResident || r == RoomWatch
}

// LocalOnly reports whether the role's room runs on this machine only.
func (r RoomRole) LocalOnly() bool { return r == RoomResident || r == RoomWatch }

// OwnWorkspace reports whether the room keeps its own folder: it joins
// no project and adopts no chat folder.
func (r RoomRole) OwnWorkspace() bool { return r == RoomResident || r == RoomWatch }

// WorksForLead reports whether the role's room works for a lead room
// rather than for the owner.
func (r RoomRole) WorksForLead() bool { return r == RoomSidekick || r == RoomCritic }

// LearnsSkills reports whether the role's turns may write learned skills:
// the owner's own thread, the resident, and a sidekick do; a critic only
// reports, and the heartbeat watch room's turns are machine work.
func (r RoomRole) LearnsSkills() bool {
	return r == RoomOwner || r == RoomResident || r == RoomSidekick
}
