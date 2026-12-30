package service

import "github.com/jahrulnr/nusashell/infrastructure/domain/enum"

// SideTools is how a fusion lead reaches one of its sides: the tools it calls,
// and Result, the field of their answers that carries the side's closing text.
// An empty tool name is a tool the side does not have. Missed tells the lead
// what to do when the work failed or was stopped; empty when the answer alone
// is enough.
type SideTools struct {
	Handoff string
	Wait    string
	Stop    string
	Answer  string
	Result  string
	Missed  string
}

// SideToolsOf answers the lead's tools for the side role. A critic has no stop
// and no answer tool: the owner stops a review, and a critic asks nothing.
func SideToolsOf(role enum.RoomRole) SideTools {
	switch role {
	case enum.RoomSidekick:
		return SideTools{Handoff: ToolSidekick, Wait: ToolSidekickWait, Stop: ToolSidekickStop, Answer: ToolSidekickAnswer, Result: "report"}
	case enum.RoomCritic:
		return SideTools{Handoff: ToolCritic, Wait: ToolCriticWait, Result: "critique",
			Missed: "Go on without this review and tell the owner that it did not happen, and why."}
	}
	return SideTools{}
}

// SideOfTool answers the side a lead's tool reaches; ok is false for a tool
// that reaches none. A room is offered the tool only while it leads a fusion
// that has that side.
func SideOfTool(name string) (role enum.RoomRole, ok bool) {
	if name == "" {
		return "", false
	}
	for _, role := range enum.SideRoles() {
		t := SideToolsOf(role)
		if name == t.Handoff || name == t.Wait || name == t.Stop || name == t.Answer {
			return role, true
		}
	}
	return "", false
}
