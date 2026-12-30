package job

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// Built-in conversation writes offered only to the resident room. The
// control use cases recheck residency at execution.
const (
	conversationDeleteTool        = "conversation_delete"
	conversationEditProjectTool   = "conversation_edit_project"
	conversationDeleteProjectTool = "conversation_delete_project"
)

// DetachSidesForFusionChange retires every side room a fusion change
// leaves behind while keeping its files readable for the retention
// window. A side room's context belongs to the fusion that opened it, not
// to whatever fusion the lead picks next; keeping it live would silently
// answer as the new fusion while running the old one. Re-picking the same
// fusion is not a change and keeps the context.
func DetachSidesForFusionChange(ctx context.Context, d Deps, conv *aggregate.Conversation, before, after string) error {
	if before == after {
		return nil
	}
	return d.detachSides(ctx, conv, enum.SideRoles())
}

// detachSides retires the lead's side rooms of roles and records on the
// lead where each one stays readable. A role without a room is skipped.
func (d Deps) detachSides(ctx context.Context, conv *aggregate.Conversation, roles []enum.RoomRole) error {
	if d.Sides == nil {
		return fmt.Errorf("fusion side lifecycle is unavailable")
	}
	for _, role := range roles {
		info, err := d.Sides.DetachSide(ctx, conv.ID(), role)
		if err != nil {
			return err
		}
		if info.ID != "" && !info.SideDetachedAt.IsZero() {
			if err := conv.SetRetainedSide(role, info.ID, valueobject.SideRetentionDeadline(info.SideDetachedAt)); err != nil {
				return fmt.Errorf("old %s detached but the lead's retained pointer is invalid: %w", role, err)
			}
		}
	}
	return nil
}

// reconcileFusion brings a lead in line with its fusion as it is now, on a
// job path: the owner can take a side out of the fusion, or delete it, while
// the lead is idle. A side the fusion no longer has leaves the lead; a
// deleted fusion takes every side and the lead's own pick with it. Rendering
// paths only read the fusion role; this worker-owned step is what commits
// the change on the lead aggregate.
func (d Deps) reconcileFusion(ctx context.Context, conv *aggregate.Conversation) error {
	if conv.LedFusion() == "" || d.Fusions == nil {
		return nil
	}
	f, err := d.roomFusion(ctx, conv.FusionID(), conv.Marks())
	if err != nil {
		return err
	}
	gone := enum.SideRoles()
	if f != nil {
		gone = nil
		for _, role := range enum.SideRoles() {
			if _, has := f.Side(role); has {
				continue
			}
			_, live, err := d.Convs.SideRoom(ctx, conv.ID(), role)
			if err != nil {
				return err
			}
			if live {
				gone = append(gone, role)
			}
		}
		if len(gone) == 0 {
			return nil
		}
	}
	before := retainedSidesSnapshot(conv)
	if err := d.detachSides(ctx, conv, gone); err != nil {
		return err
	}
	if f == nil {
		if err := conv.SetFusion(""); err != nil {
			return fmt.Errorf("old side detached but the dead fusion could not be cleared: %w", err)
		}
	}
	if err := d.Convs.Save(ctx, conv); err != nil {
		if !retainedSidesEqual(conv, before) {
			return fmt.Errorf("old side detached but the lead state could not be saved: %w", err)
		}
		return err
	}
	return nil
}

// retainedSidesSnapshot copies the lead's retained side pointers so a
// failed save can tell whether a detach committed before it.
func retainedSidesSnapshot(conv *aggregate.Conversation) map[enum.RoomRole]valueobject.RetainedSide {
	out := make(map[enum.RoomRole]valueobject.RetainedSide, len(enum.SideRoles()))
	for _, role := range enum.SideRoles() {
		out[role] = conv.RetainedSide(role)
	}
	return out
}

func retainedSidesEqual(conv *aggregate.Conversation, before map[enum.RoomRole]valueobject.RetainedSide) bool {
	for role, was := range before {
		if conv.RetainedSide(role) != was {
			return false
		}
	}
	return true
}

// FusionHasCritic reports whether the room leads a fusion that has a
// critic: the critic tools are offered only then. A room outside a fusion, a
// side room, and a fusion deleted or unreadable answer false.
func (d Deps) FusionHasCritic(ctx context.Context, conv *aggregate.Conversation) bool {
	if conv == nil || conv.LedFusion() == "" || d.Fusions == nil {
		return false
	}
	f, err := d.roomFusion(ctx, conv.FusionID(), conv.Marks())
	if err != nil || f == nil {
		return false
	}
	_, ok := f.Critic()
	return ok
}

// roomAdmitsTool is the structural half of a room's call surface — the
// catalog rules that decide whether a schema may ride tools[] at all,
// independent of the deferred-family partition and the per-turn policy
// gate. RoomTools applies it to the whole catalog; the direct-call
// branch and the builtin inventory read the same predicate, so a tool a
// room could never be offered is never activated for it or listed to it.
// hasCritic says whether the room's fusion has a critic: the critic tool
// is offered to a lead only, and only then.
func roomAdmitsTool(conv *aggregate.Conversation, s valueobject.ToolSchema, hasCritic bool) bool {
	if role, isSide := dservice.SideOfTool(s.Name()); isSide {
		// A side's tools are its lead's: the room must lead a fusion, and
		// the critic's pair only while that fusion has a critic.
		if conv.LedFusion() == "" || (role == enum.RoomCritic && !hasCritic) {
			return false
		}
	}
	if s.Name() == dservice.ToolAskOwner {
		return false
	}
	if !conv.Role().ManagesThreads() && (s.Name() == conversationDeleteTool || s.Name() == conversationEditProjectTool ||
		s.Name() == conversationDeleteProjectTool) {
		return false
	}
	if conv.ProjectID() == "" && strings.HasPrefix(s.Name(), dservice.BoardToolPrefix) {
		return false
	}
	return true
}

// RoomTools is the call surface a harness room is offered on the wire:
// the driver's fixed tools, without the fusion tools unless the room
// leads a fusion and without the critic tool unless that fusion has a
// critic, without the board tools while the room is outside a
// project, and without the members of each deferred built-in family the
// room has not activated — plus the harness-owned schemas: ask_owner,
// the deferred-catalog pair mcp_search/mcp_call that stand in for the
// driver's reloadable Extra tools, which never ride tools[], and the
// tool_load family loader. A same-name harness schema replaces any
// same-name driver schema because the turn intercepts the call before
// an executor could run. tools[] is a pure function of (room policy,
// active family set): the core list keeps driver order, active family
// members append in table order with members in driver order, and
// roomToolSchemas lands the summary schema last. A turn and the context
// meter read it here, so they agree on what the model sees.
func RoomTools(conv *aggregate.Conversation, driver EnvironmentDriver, hasCritic bool) []valueobject.ToolSchema {
	all := slices.DeleteFunc(driver.CoreToolSchemas(), func(s valueobject.ToolSchema) bool {
		return !roomAdmitsTool(conv, s, hasCritic)
	})
	// Deferred built-in families: a member of an inactive family leaves
	// the core list here and rejoins — in table order, members in driver
	// order — once the room activated the family. The chat exemption is
	// decided inside deferredFamily.
	role := conv.Role()
	active := make(map[string]bool, len(conv.ToolFamilies()))
	for _, name := range conv.ToolFamilies() {
		active[name] = true
	}
	familyTools := map[string][]valueobject.ToolSchema{}
	kept := make([]valueobject.ToolSchema, 0, len(all))
	for _, s := range all {
		if fam := deferredFamily(s.Name(), role); fam != "" {
			familyTools[fam] = append(familyTools[fam], s)
			continue
		}
		kept = append(kept, s)
	}
	out := append(kept, askOwnerSchema, mcpSearchSchema, mcpCallSchema, toolLoadSchema)
	for _, f := range toolFamilies {
		if active[f.name] {
			out = append(out, familyTools[f.name]...)
		}
	}
	return out
}

// roomToolSet is a room's call surface split by source: wire is the
// exact tools[] the provider request carries — the fixed catalog plus
// the harness-owned schemas, summary last — while deferred is the
// policy-filtered external MCP catalog the room reaches through
// mcp_search/mcp_call instead of declarations.
type roomToolSet struct {
	wire     []valueobject.ToolSchema
	deferred []valueobject.ToolSchema
}

// roomToolSchemas is the exact call surface a room's request carries: the
// driver catalog with the fusion/ask-owner rules, the compaction summary
// schema last, and the per-room allowlist applied. The turn and the fold
// build their request from this one function, so the provider sees the same
// tool array in both and the fold's first chunk shares the turn's prefix
// instead of paying it cold. The summary schema replaces any same-name
// external one for the same reason ask_owner does — execution is
// intercepted: only the fold runs it, and a turn's call is refused in
// dispatch. The deferred catalog gets the same restrictedToolAllowed
// filter as the wire list, so a name a room may not call is never
// advertised to it.
func roomToolSchemas(ctx context.Context, conv *aggregate.Conversation, driver EnvironmentDriver, summary dservice.Tool, hasCritic bool) roomToolSet {
	all := RoomTools(conv, driver, hasCritic)
	reserved := map[string]bool{
		dservice.ToolAskOwner:  true,
		dservice.ToolMCPSearch: true,
		dservice.ToolMCPCall:   true,
		toolLoadTool:           true,
	}
	if summary != nil {
		name := summary.Schema().Name()
		reserved[name] = true
		all = slices.DeleteFunc(all, func(s valueobject.ToolSchema) bool { return s.Name() == name })
		all = append(all, summary.Schema())
	}
	wire := slices.DeleteFunc(all, func(s valueobject.ToolSchema) bool {
		return !restrictedToolAllowed(ctx, s)
	})
	return roomToolSet{wire: wire, deferred: deferredToolSchemas(ctx, driver, reserved)}
}
