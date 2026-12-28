package enum

// SkillKind is what a learned skill teaches: a tool procedure or a method.
type SkillKind string

const (
	SkillKindTool   SkillKind = "tool"
	SkillKindMethod SkillKind = "method"
)

func (k SkillKind) String() string { return string(k) }

func ParseSkillKind(v string) (SkillKind, bool) {
	switch k := SkillKind(v); k {
	case SkillKindTool, SkillKindMethod:
		return k, true
	}
	return "", false
}

// SkillEvidenceKind is what a learned skill rests on: the owner's words, a
// rewrite of an owner message, two owner turns, a tool call that worked, or —
// for a merge or a delete, which write no new skill content — the review
// pass's own full read of the skills it consolidates or removes.
type SkillEvidenceKind string

const (
	SkillEvidenceQuote   SkillEvidenceKind = "quote"
	SkillEvidenceRewrite SkillEvidenceKind = "rewrite"
	SkillEvidenceRepeat  SkillEvidenceKind = "repeat"
	SkillEvidenceCall    SkillEvidenceKind = "call"
	SkillEvidenceRead    SkillEvidenceKind = "read"
)

func (k SkillEvidenceKind) String() string { return string(k) }

func ParseSkillEvidenceKind(v string) (SkillEvidenceKind, bool) {
	switch k := SkillEvidenceKind(v); k {
	case SkillEvidenceQuote, SkillEvidenceRewrite, SkillEvidenceRepeat, SkillEvidenceCall, SkillEvidenceRead:
		return k, true
	}
	return "", false
}

// SkillGenre is the contract a learned skill's body answers to: ordered
// steps with a check for a procedure, routed reference sections for a
// manual. It is declared on the draft and inferred from the body for a
// file read back from disk; the body itself decides which rules hold.
type SkillGenre string

const (
	SkillGenreProcedure SkillGenre = "procedure"
	SkillGenreManual    SkillGenre = "manual"
)

func (g SkillGenre) String() string { return string(g) }

func ParseSkillGenre(v string) (SkillGenre, bool) {
	switch g := SkillGenre(v); g {
	case SkillGenreProcedure, SkillGenreManual:
		return g, true
	}
	return "", false
}

// SkillProposalOp is what a skill proposal would do to the library.
type SkillProposalOp string

const (
	SkillProposalCreate SkillProposalOp = "create"
	SkillProposalPatch  SkillProposalOp = "patch"
	// SkillProposalMerge rewrites one of its sources — the survivor the
	// proposal names — with the merged content and removes every other
	// source, in one apply.
	SkillProposalMerge SkillProposalOp = "merge"
	// SkillProposalDelete removes one learned skill outright; it writes no
	// new content, so its evidence is the pass's read of the skill.
	SkillProposalDelete SkillProposalOp = "delete"
)

func (o SkillProposalOp) String() string { return string(o) }

func ParseSkillProposalOp(v string) (SkillProposalOp, bool) {
	switch o := SkillProposalOp(v); o {
	case SkillProposalCreate, SkillProposalPatch, SkillProposalMerge, SkillProposalDelete:
		return o, true
	}
	return "", false
}

// SkillProposalStatus is where a learned-skill change stands. pending is a
// change the pass admitted and is about to apply; applying is one whose
// pre-image is recorded and whose filesystem write is in flight or was
// interrupted — startup recovery settles it; accepted is applied;
// dismissed is retired by the pass without being applied; reverted is applied
// and then reverted by the owner.
type SkillProposalStatus string

const (
	SkillProposalPending   SkillProposalStatus = "pending"
	SkillProposalApplying  SkillProposalStatus = "applying"
	SkillProposalAccepted  SkillProposalStatus = "accepted"
	SkillProposalDismissed SkillProposalStatus = "dismissed"
	SkillProposalReverted  SkillProposalStatus = "reverted"
)

func (s SkillProposalStatus) String() string { return string(s) }

func ParseSkillProposalStatus(v string) (SkillProposalStatus, bool) {
	switch s := SkillProposalStatus(v); s {
	case SkillProposalPending, SkillProposalApplying, SkillProposalAccepted, SkillProposalDismissed, SkillProposalReverted:
		return s, true
	}
	return "", false
}

// SkillLevel is who a learned skill answers to: the loop, or the owner.
type SkillLevel string

const (
	SkillLevelUser  SkillLevel = "user"
	SkillLevelAgent SkillLevel = "agent"
)

func (l SkillLevel) String() string { return string(l) }

func ParseSkillLevel(v string) (SkillLevel, bool) {
	switch l := SkillLevel(v); l {
	case SkillLevelUser, SkillLevelAgent:
		return l, true
	}
	return "", false
}

// SkillRoot names where a skill lives. Learned skills are written only to the
// nusashell root; the other roots are read-only sources.
type SkillRoot string

const (
	SkillRootBuiltin   SkillRoot = "builtin"
	SkillRootPlugin    SkillRoot = "plugin"
	SkillRootNusashell SkillRoot = "nusashell"
	SkillRootGlobal    SkillRoot = "global"
	SkillRootWorkspace SkillRoot = "workspace"
)

func (r SkillRoot) String() string { return string(r) }

func ParseSkillRoot(v string) (SkillRoot, bool) {
	switch r := SkillRoot(v); r {
	case SkillRootBuiltin, SkillRootPlugin, SkillRootNusashell, SkillRootGlobal, SkillRootWorkspace:
		return r, true
	}
	return "", false
}

// Group is the catalog display group a root belongs to: learned is the
// loop's own nusashell root; owner is the owner's folders — global and
// workspace — whose files the loop may not write; builtin and plugin are
// the read-only sources. The learned/owner split is the same rule the
// level move and the delete enforce, so the group is a fact of what the
// skill is, not a presentation label.
func (r SkillRoot) Group() SkillGroup {
	switch r {
	case SkillRootNusashell:
		return SkillGroupLearned
	case SkillRootGlobal, SkillRootWorkspace:
		return SkillGroupOwner
	case SkillRootBuiltin:
		return SkillGroupBuiltin
	case SkillRootPlugin:
		return SkillGroupPlugin
	}
	return ""
}

// SkillGroup is the closed set of catalog display groups, in the order
// the page lists them: Rank is that order, so a page sorts by group then
// name and never mixes groups.
type SkillGroup string

const (
	SkillGroupLearned SkillGroup = "learned"
	SkillGroupOwner   SkillGroup = "owner"
	SkillGroupBuiltin SkillGroup = "builtin"
	SkillGroupPlugin  SkillGroup = "plugin"
)

func (g SkillGroup) String() string { return string(g) }

func ParseSkillGroup(v string) (SkillGroup, bool) {
	switch g := SkillGroup(v); g {
	case SkillGroupLearned, SkillGroupOwner, SkillGroupBuiltin, SkillGroupPlugin:
		return g, true
	}
	return "", false
}

// Rank is the group's place in the catalog order; an unknown group sorts
// last rather than fail, though the catalog only ever produces the four.
func (g SkillGroup) Rank() int {
	switch g {
	case SkillGroupLearned:
		return 0
	case SkillGroupOwner:
		return 1
	case SkillGroupBuiltin:
		return 2
	case SkillGroupPlugin:
		return 3
	}
	return 4
}

// SkillBuildResult is what a skill builder room's submissions came to: the
// skill was installed, or the create was refused and the reason says why.
type SkillBuildResult string

const (
	SkillBuildInstalled SkillBuildResult = "installed"
	SkillBuildRefused   SkillBuildResult = "refused"
)

func (r SkillBuildResult) String() string { return string(r) }

func ParseSkillBuildResult(v string) (SkillBuildResult, bool) {
	switch r := SkillBuildResult(v); r {
	case SkillBuildInstalled, SkillBuildRefused:
		return r, true
	}
	return "", false
}
