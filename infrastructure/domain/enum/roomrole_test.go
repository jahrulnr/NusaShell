package enum

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strconv"
	"testing"
)

// The role matrix is the whole policy: every role answers every method,
// and the table below is the whole set of roles, checked against the
// constants roomrole.go declares, so a new kind of room fails here until
// someone says what it does.
func TestEveryRoomRoleIsClassified(t *testing.T) {
	for _, r := range []RoomRole{RoomOwner, RoomResident, RoomWatch, RoomSidekick, RoomCritic} {
		if r.String() == "" {
			t.Fatalf("room role %q has an empty name", r)
		}
	}

	file, err := parser.ParseFile(token.NewFileSet(), "roomrole.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	declared := map[string]bool{}
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		for _, spec := range gen.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			ident, ok := vs.Type.(*ast.Ident)
			if !ok || ident.Name != "RoomRole" {
				continue
			}
			for _, expr := range vs.Values {
				lit, ok := expr.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					continue
				}
				v, err := strconv.Unquote(lit.Value)
				if err != nil {
					t.Fatal(err)
				}
				declared[v] = true
			}
		}
	}
	roles := []RoomRole{RoomOwner, RoomResident, RoomWatch, RoomSidekick, RoomCritic}
	for _, r := range roles {
		if !declared[r.String()] {
			t.Fatalf("table role %q names no declared RoomRole constant", r)
		}
	}
	for v := range declared {
		found := false
		for _, r := range roles {
			if r.String() == v {
				found = true
			}
		}
		if !found {
			t.Fatalf("room role %q has no row in the matrix — add it", v)
		}
	}
}

// Every role answers every matrix method; the table is the contract a
// call site reads instead of re-listing the marks.
func TestRoomRoleMatrix(t *testing.T) {
	type want struct {
		listedOrphan, listedParent bool
		permanent, ownerFacing     bool
		headPrompt, sidePrompt     string
		managesThreads             bool
		runsHarness, runsAgent     bool
		runsStudio                 bool
		leadsFusion, localOnly     bool
		ownWorkspace, worksForLead bool
		learnsSkills               bool
		loadsChatTools             bool
		notifiesOwner              bool
		titlePrefix                string
		takesCheckpoint            bool
	}
	for _, tc := range []struct {
		role RoomRole
		want want
	}{
		{RoomOwner, want{
			listedOrphan: true, listedParent: true,
			ownerFacing: true,
			runsHarness: true, runsAgent: true, runsStudio: true,
			leadsFusion:  true,
			learnsSkills: true,
		}},
		{RoomResident, want{
			listedOrphan: true, listedParent: true,
			permanent: true, ownerFacing: true,
			headPrompt:     "resident",
			managesThreads: true,
			runsHarness:    true, runsAgent: true,
			leadsFusion: true, localOnly: true,
			ownWorkspace:   true,
			learnsSkills:   true,
			loadsChatTools: true,
			notifiesOwner:  true,
		}},
		{RoomWatch, want{
			listedOrphan:  true,
			permanent:     true,
			notifiesOwner: true,
			headPrompt:    "resident",
			runsHarness:   true, runsAgent: true,
			leadsFusion: true, localOnly: true,
			ownWorkspace: true,
		}},
		{RoomSidekick, want{
			listedOrphan: true,
			sidePrompt:   "fusion-sidekick",
			runsHarness:  true, runsAgent: true,
			worksForLead: true,
			learnsSkills: true,
			titlePrefix:  "Sidekick · ",
		}},
		{RoomCritic, want{
			listedOrphan: true,
			sidePrompt:   "fusion-critic",
			runsHarness:  true, runsAgent: true,
			worksForLead:    true,
			titlePrefix:     "Critic · ",
			takesCheckpoint: true,
		}},
	} {
		t.Run(tc.role.String(), func(t *testing.T) {
			r := tc.role
			w := tc.want
			if got := r.Listed(false); got != w.listedOrphan {
				t.Errorf("Listed(false) = %v, want %v", got, w.listedOrphan)
			}
			if got := r.Listed(true); got != w.listedParent {
				t.Errorf("Listed(true) = %v, want %v", got, w.listedParent)
			}
			if got := r.Permanent(); got != w.permanent {
				t.Errorf("Permanent() = %v, want %v", got, w.permanent)
			}
			if got := r.OwnerFacing(); got != w.ownerFacing {
				t.Errorf("OwnerFacing() = %v, want %v", got, w.ownerFacing)
			}
			if got := r.HeadPrompt(); got != w.headPrompt {
				t.Errorf("HeadPrompt() = %q, want %q", got, w.headPrompt)
			}
			if got := r.SidePrompt(); got != w.sidePrompt {
				t.Errorf("SidePrompt() = %q, want %q", got, w.sidePrompt)
			}
			if got := r.ManagesThreads(); got != w.managesThreads {
				t.Errorf("ManagesThreads() = %v, want %v", got, w.managesThreads)
			}
			if got := r.RunsOn(RuntimeHarness); got != w.runsHarness {
				t.Errorf("RunsOn(harness) = %v, want %v", got, w.runsHarness)
			}
			if got := r.RunsOn(RuntimeAgent); got != w.runsAgent {
				t.Errorf("RunsOn(agent) = %v, want %v", got, w.runsAgent)
			}
			if got := r.RunsOn(RuntimeStudio); got != w.runsStudio {
				t.Errorf("RunsOn(studio) = %v, want %v", got, w.runsStudio)
			}
			if got := r.LeadsFusion(); got != w.leadsFusion {
				t.Errorf("LeadsFusion() = %v, want %v", got, w.leadsFusion)
			}
			if got := r.LocalOnly(); got != w.localOnly {
				t.Errorf("LocalOnly() = %v, want %v", got, w.localOnly)
			}
			if got := r.OwnWorkspace(); got != w.ownWorkspace {
				t.Errorf("OwnWorkspace() = %v, want %v", got, w.ownWorkspace)
			}
			if got := r.WorksForLead(); got != w.worksForLead {
				t.Errorf("WorksForLead() = %v, want %v", got, w.worksForLead)
			}
			if got := r.LearnsSkills(); got != w.learnsSkills {
				t.Errorf("LearnsSkills() = %v, want %v", got, w.learnsSkills)
			}
			if got := r.LoadsChatTools(); got != w.loadsChatTools {
				t.Errorf("LoadsChatTools() = %v, want %v", got, w.loadsChatTools)
			}
			if got := r.NotifiesOwner(); got != w.notifiesOwner {
				t.Errorf("NotifiesOwner() = %v, want %v", got, w.notifiesOwner)
			}
			if got := r.TitlePrefix(); got != w.titlePrefix {
				t.Errorf("TitlePrefix() = %q, want %q", got, w.titlePrefix)
			}
			if got := r.TakesCheckpoint(); got != w.takesCheckpoint {
				t.Errorf("TakesCheckpoint() = %v, want %v", got, w.takesCheckpoint)
			}
		})
	}
}
