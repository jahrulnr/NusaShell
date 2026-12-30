package valueobject

import "github.com/jahrulnr/nusashell/infrastructure/domain/enum"

// RoomMarks is the set of stored marks that say what a room is for, in
// one value. Role is the only derivation; the marks themselves are what
// storage keeps.
type RoomMarks struct {
	Resident   bool
	WatchOf    string
	SidekickOf string
	CriticOf   string
	Sandboxed  bool
}

// SideMarks are the marks of the room that works for the lead leadID as
// role; a role that works for no lead has none.
func SideMarks(role enum.RoomRole, leadID string) RoomMarks {
	switch role {
	case enum.RoomSidekick:
		return RoomMarks{SidekickOf: leadID}
	case enum.RoomCritic:
		return RoomMarks{CriticOf: leadID}
	}
	return RoomMarks{}
}

// Role derives what the room is for from its marks. The precedence is
// sidekick, critic, watch, resident, owner: a stored record that carries two
// opens as the most confined one.
func (m RoomMarks) Role() enum.RoomRole {
	switch {
	case m.SidekickOf != "":
		return enum.RoomSidekick
	case m.CriticOf != "":
		return enum.RoomCritic
	case m.WatchOf != "":
		return enum.RoomWatch
	case m.Resident:
		return enum.RoomResident
	}
	return enum.RoomOwner
}

// Parent is the room this one works for: a side room's lead, a watch
// room's resident, "" for the rest.
func (m RoomMarks) Parent() string {
	switch m.Role() {
	case enum.RoomSidekick:
		return m.SidekickOf
	case enum.RoomCritic:
		return m.CriticOf
	case enum.RoomWatch:
		return m.WatchOf
	}
	return ""
}

// Conflict reports whether the marks contradict each other: more than
// one role mark set, or the sandbox mark together with any of them. The
// sandbox mark alone is an owner room, not a conflict.
func (m RoomMarks) Conflict() bool {
	roles := 0
	for _, set := range []bool{m.Resident, m.WatchOf != "", m.SidekickOf != "", m.CriticOf != ""} {
		if set {
			roles++
		}
	}
	return roles > 1 || m.Sandboxed && roles > 0
}

// RunsOn reports whether the marks' room may run on rt: the sandbox
// mark confines every turn to the harness, otherwise the role answers.
func (m RoomMarks) RunsOn(rt enum.Runtime) bool {
	if m.Sandboxed {
		return rt == enum.RuntimeHarness
	}
	return m.Role().RunsOn(rt)
}

// LeadsFusion reports whether the marks' room may lead a fusion; the
// sandbox mark never leads one.
func (m RoomMarks) LeadsFusion() bool {
	if m.Sandboxed {
		return false
	}
	return m.Role().LeadsFusion()
}

// LocalOnly reports whether the marks' room runs on this machine only;
// the sandbox mark always does.
func (m RoomMarks) LocalOnly() bool {
	if m.Sandboxed {
		return true
	}
	return m.Role().LocalOnly()
}

// Confined reports whether the marks' room needs a resolved scope: only
// the sandbox mark confines a room.
func (m RoomMarks) Confined() bool { return m.Sandboxed }

// ImportProtected reports whether an import may never replace the room:
// the sandbox mark, or any role other than the owner's own thread.
func (m RoomMarks) ImportProtected() bool {
	return m.Sandboxed || m.Role() != enum.RoomOwner
}

// AgentPages reports whether the marks' room may have NusaShell open the
// local pages its turns start: the owner's own thread and the resident —
// never a sandboxed room, and never a room working for a lead.
func (m RoomMarks) AgentPages() bool {
	return !m.Sandboxed && m.Role().OwnerFacing()
}

// FeedsMemory reports whether the marks' room feeds memory; a sandboxed
// room keeps strangers' text out of it.
func (m RoomMarks) FeedsMemory() bool { return !m.Sandboxed }

// LearnsSkills reports whether the marks' room may write learned skills:
// never a sandboxed room, and only the roles whose turns carry the rule.
func (m RoomMarks) LearnsSkills() bool {
	return !m.Sandboxed && m.Role().LearnsSkills()
}
