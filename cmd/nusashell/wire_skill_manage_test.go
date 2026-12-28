package main

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	appskill "github.com/jahrulnr/nusashell/application/skill"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	reposkill "github.com/jahrulnr/nusashell/infrastructure/repository/skill"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
	toolfile "github.com/jahrulnr/nusashell/infrastructure/service/tool/file"
	toolskill "github.com/jahrulnr/nusashell/infrastructure/service/tool/skill"
	"github.com/jahrulnr/nusashell/migration"
)

// The real read_skill → read_file → skill_manage path a review pass takes:
// read_skill records each skill's manifest digest on the turn state, a
// read_file of every manifest file completes the whole-manifest read, and a
// merge built from names alone is proven against that log — no digest ever
// crosses the model's context. The pass itself is driven through
// ReviewTrigger, so the review room's bound facts and turn state are the
// production ones.
func TestSkillManageMergeThroughRealTools(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(tmp, "test.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	home := filepath.Join(tmp, "home")
	learned := filepath.Join(tmp, "nusashell")
	builtin := filepath.Join(tmp, "builtin")
	for _, dir := range []string{home, learned, builtin} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	catalog := reposkill.NewLocal(home, learned, builtin, nil)
	proposals := reposkill.NewProposals(db)
	decisions := reposkill.NewDecisions(db)
	ownership := reposkill.NewOwnership(db)
	states := reposkill.NewReviewStates(db)
	convs := repoconversation.NewConversationRepository(filepath.Join(tmp, "conversations"))
	passes := appskill.NewReviewPasses()

	// Two learned skills at agent level, written through the real apply
	// path — the same state an accepted create leaves. release-digest
	// carries a references/ file, so its whole-manifest read takes a
	// read_file of that file on top of read_skill.
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	apply := func(id, name, desc, body string, files []valueobject.SkillFile) {
		t.Helper()
		p, err := aggregate.NewSkillProposal(id, aggregate.SkillProposalInput{
			Op: enum.SkillProposalCreate, Kind: enum.SkillKindMethod,
			Name: name, Description: desc, Body: body, Files: files,
			Evidence: "write it like the last one", EvidenceKind: enum.SkillEvidenceQuote,
		}, t0)
		if err != nil {
			t.Fatalf("proposal %s: %v", id, err)
		}
		doc := drepo.SkillDocument{Name: p.Name(), Description: p.Description(), Body: p.Body(), Files: p.Files()}
		digest, err := catalog.DigestManifest(doc)
		if err != nil {
			t.Fatal(err)
		}
		if err := p.SetFileState(digest); err != nil {
			t.Fatal(err)
		}
		if err := proposals.Add(ctx, p); err != nil {
			t.Fatalf("add %s: %v", id, err)
		}
		stored, err := proposals.Get(ctx, p.ID())
		if err != nil {
			t.Fatal(err)
		}
		if err := appskill.Apply(ctx, appskill.ApplyDeps{
			Proposals: proposals, Decisions: decisions, Ownership: ownership,
			Catalog: catalog, Writer: catalog, Budget: 1 << 20,
		}, stored, "", t0); err != nil {
			t.Fatalf("apply %s: %v", id, err)
		}
	}
	apply("sprop_seed_notes", "release-notes", "Use when writing release notes",
		"## Steps\n1. read the log\n2. group by area\n\n## Verified\n- verified against the turn", nil)
	apply("sprop_seed_digest", "release-digest", "Use when writing the weekly release digest",
		"## Coverage\nDigests cover merged changes.\n\n## Verified\n- the owner approved the layout.",
		[]valueobject.SkillFile{{Path: "references/layout.md", Content: "A digest groups merged changes by area.",
			Evidence: &valueobject.SkillFileEvidence{Kind: "quote", Quote: "the owner approved the layout"}}})
	apply("sprop_seed_deploy", "deploy-notes", "Use when writing deploy notes",
		"## Steps\n1. read the log\n2. group by service\n\n## Verified\n- verified against the turn", nil)

	// The state a revert must put back byte for byte: every file under the
	// three learned skill directories, and every ownership row.
	learnedFiles := func() map[string][]byte {
		t.Helper()
		out := map[string][]byte{}
		for _, name := range []string{"release-notes", "release-digest", "deploy-notes"} {
			root := filepath.Join(learned, name)
			err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
				if err != nil {
					return err
				}
				if d.IsDir() {
					return nil
				}
				raw, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				rel, err := filepath.Rel(learned, path)
				if err != nil {
					return err
				}
				out[filepath.ToSlash(rel)] = raw
				return nil
			})
			if err != nil {
				t.Fatalf("snapshot %s: %v", name, err)
			}
		}
		return out
	}
	ownershipRows := func() []string {
		t.Helper()
		rows, err := db.QueryContext(ctx, `SELECT name, level, digest FROM skill_ownership WHERE root = 'nusashell' ORDER BY name`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var name, level, digest string
			if err := rows.Scan(&name, &level, &digest); err != nil {
				t.Fatal(err)
			}
			out = append(out, name+"|"+level+"|"+digest)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return out
	}
	beforeFiles, beforeRows := learnedFiles(), ownershipRows()

	// The source room: one finished owner turn — an owner line and an
	// assistant reply carrying a tool call, which is what the cadence
	// counts — so ReviewTrigger opens a pass for it.
	src, err := aggregate.NewConversation("c_src_e2e")
	if err != nil {
		t.Fatal(err)
	}
	owner, err := entity.NewMessage(enum.RoleUser, "please write release notes and the weekly digest")
	if err != nil {
		t.Fatal(err)
	}
	owner.SetCreatedAt(t0)
	reply, err := entity.NewMessage(enum.RoleAssistant, "done")
	if err != nil {
		t.Fatal(err)
	}
	reply.SetCreatedAt(t0.Add(time.Second))
	reply.SetFinishReason(enum.FinishReasonStop)
	step, err := entity.NewToolCall("step-1", "web_fetch", `{"url":"https://example.com"}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	if err := reply.AddToolCall(step); err != nil {
		t.Fatal(err)
	}
	src.Append(owner)
	src.Append(reply)
	if err := convs.Save(ctx, src); err != nil {
		t.Fatal(err)
	}
	// Save writes the room's record; the history lines land through
	// AppendMessage, the same write a turn's messages take.
	for _, m := range []entity.Message{owner, reply} {
		if _, err := convs.AppendMessage(ctx, src.ID(), m); err != nil {
			t.Fatal(err)
		}
	}

	readTool, err := toolskill.NewReadSkillTool(catalog, "python")
	if err != nil {
		t.Fatal(err)
	}
	fileTool, err := toolfile.NewFileReadTool(repoworkspace.NewLocal(), tmp, toolfile.MediaDeps{})
	if err != nil {
		t.Fatal(err)
	}
	manageTool, err := toolskill.NewSkillManageTool(func(ctx context.Context, in toolskill.ManageRequest) (toolskill.ManageResponse, error) {
		res, err := appskill.Manage(ctx, appskill.ManageDeps{
			Convs:     convs,
			Passes:    passes,
			Catalog:   catalog,
			Proposals: proposals,
			Ownership: ownership,
			Decisions: decisions,
			Writer:    catalog,
			Budget:    1 << 20,
		}, appskill.ManageInput{
			Action:      in.Action,
			Kind:        in.Kind,
			Name:        in.Name,
			Description: in.Description,
			Body:        in.Body,
			OldString:   in.OldString,
			NewString:   in.NewString,
			FilePath:    in.FilePath,
			FileContent: in.FileContent,
			Files:       in.Files,
			Sources:     in.Sources,
			Genre:       in.Genre,
			Evidence: appskill.Citation{
				Kind: in.Evidence.Kind, Quote: in.Evidence.Quote, Call: in.Evidence.Call,
				Tool: in.Evidence.Tool, Turns: in.Evidence.Turns, Skill: in.Evidence.Skill,
			},
			Reason:    in.Reason,
			Workspace: dservice.HostFolder(ctx),
			Now:       time.Now(),
		})
		if err != nil {
			return toolskill.ManageResponse{}, err
		}
		out := toolskill.ManageResponse{
			Applied: res.Applied, ChangeID: res.ChangeID, Digest: res.Digest, Notes: res.Notes,
		}
		for _, v := range res.Violations {
			out.Violations = append(out.Violations, toolskill.ManageViolation{Rule: string(v.Rule), Message: v.Message})
		}
		return out, nil
	})
	if err != nil {
		t.Fatal(err)
	}

	type outcome struct {
		brief string
		text  string
		err   error
	}
	done := make(chan outcome, 1)
	deps := appskill.ReviewDeps{
		Convs:   convs,
		State:   states,
		Mode:    func() string { return "suggest" },
		Cadence: func() int { return 1 },
		Launch: func(ctx context.Context, req appskill.ReviewLaunch) (string, error) {
			// The pass's own room: saved with its review mark so the
			// manage call resolves it, then one turn context carries the
			// turn state the read tools mark and skill_manage proves.
			room, err := aggregate.NewConversation(req.ConvID)
			if err != nil {
				done <- outcome{err: err}
				return "", err
			}
			if err := room.SetReviewOf(req.ReviewOf); err != nil {
				done <- outcome{err: err}
				return "", err
			}
			if err := convs.Save(ctx, room); err != nil {
				done <- outcome{err: err}
				return "", err
			}
			turn := dservice.WithTurnState(dservice.WithConversationID(ctx, req.ConvID))
			for _, name := range []string{"release-notes", "release-digest", "deploy-notes"} {
				call, err := entity.NewToolCall("read-"+name, "read_skill", `{"name":"`+name+`"}`, enum.TooltypeOrigin)
				if err != nil {
					done <- outcome{err: err}
					return "", err
				}
				if _, err := readTool.Execute(turn, call, nil); err != nil {
					done <- outcome{err: err}
					return "", err
				}
			}
			// The whole-manifest read: release-digest carries
			// references/layout.md, and the merge is refused unless that
			// file was read this pass too.
			layout := filepath.Join(learned, "release-digest", "references", "layout.md")
			fileCall, err := entity.NewToolCall("read-layout", "read_file", `{"path":"`+layout+`"}`, enum.TooltypeOrigin)
			if err != nil {
				done <- outcome{err: err}
				return "", err
			}
			if _, err := fileTool.Execute(turn, fileCall, nil); err != nil {
				done <- outcome{err: err}
				return "", err
			}
			call, err := entity.NewToolCall("manage-merge", "skill_manage", `{
				"action":"merge","name":"release-notes",
				"description":"Use when writing release notes and the weekly digest",
				"body":"## Steps\n1. Read the log with `+"`journalctl -u app`"+`.\n2. Group the lines by area.\n\n## Verify\n`+"`sort | uniq -c`"+` shows it worked.\n\n## Verified\n- `+"`sort | uniq -c`"+` grouped the lines on 2026-11-26.",
				"sources":["release-digest"],
				"evidence":{"kind":"read","skill":"release-notes"},
				"reason":"the two skills are the same class as a live skill"}`, enum.TooltypeOrigin)
			if err != nil {
				done <- outcome{err: err}
				return "", err
			}
			res, err := manageTool.Execute(turn, call, nil)
			if err != nil {
				done <- outcome{brief: req.Message, err: err}
				return "", err
			}
			text := res.Text
			// The same pass then deletes deploy-notes: the read citation is
			// the read_skill above, and the reason names the quality ground.
			delCall, err := entity.NewToolCall("manage-delete", "skill_manage", `{
				"action":"delete","name":"deploy-notes",
				"evidence":{"kind":"read","skill":"deploy-notes"},
				"reason":"the procedure is stale"}`, enum.TooltypeOrigin)
			if err != nil {
				done <- outcome{brief: req.Message, err: err}
				return "", err
			}
			delRes, err := manageTool.Execute(turn, delCall, nil)
			if err != nil {
				done <- outcome{brief: req.Message, err: err}
				return "", err
			}
			done <- outcome{brief: req.Message, text: text + "\n" + delRes.Text}
			return req.ConvID, nil
		},
		Passes:       passes,
		Catalog:      catalog,
		Ownership:    ownership,
		Budget:       func() int { return 1 << 20 },
		Resolve:      func(context.Context) (string, string, error) { return "prov", "model", nil },
		Instructions: "Review the evidence.\n{{library}}\n{{evidence}}",
		Fallback:     "",
	}

	appskill.ReviewTrigger(ctx, deps, src.ID(), valueobject.TurnOrigin{Kind: enum.TurnOriginWeb})

	select {
	case got := <-done:
		if got.err != nil {
			t.Fatalf("pass launch: %v", got.err)
		}
		if n := strings.Count(got.text, "skill change applied"); n != 2 {
			t.Fatalf("pass applied %d changes, want the merge and the delete:\n%s", n, got.text)
		}
		if !strings.Contains(got.brief, "The learned skills use") {
			t.Fatalf("brief lacks the library line:\n%s", got.brief)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the review pass never reached its launch")
	}

	// The changes surface the handlers read: GET /api/skill-changes is
	// ListChanges and POST /api/skill-changes/{id}/revert is Revert — this
	// engine wires no HTTP layer, so the application functions the handlers
	// call run directly.
	changes, err := appskill.ListChanges(ctx, appskill.ListDeps{
		Catalog: catalog, Ownership: ownership, Proposals: proposals,
		Writer: catalog, Budget: 1 << 20,
	}, "", 10)
	if err != nil {
		t.Fatalf("list changes: %v", err)
	}
	var mergeChange, deleteChange *appskill.SkillChange
	for i := range changes {
		switch {
		case changes[i].Op == "merge" && changes[i].Skill == "release-notes":
			mergeChange = &changes[i]
		case changes[i].Op == "delete" && changes[i].Skill == "deploy-notes":
			deleteChange = &changes[i]
		}
	}
	if mergeChange == nil || deleteChange == nil {
		t.Fatalf("changes = %+v, want the merge and the delete listed", changes)
	}
	for _, c := range []*appskill.SkillChange{mergeChange, deleteChange} {
		if c.Status != appskill.ChangeApplied || !c.Revertable {
			t.Fatalf("change %s (%s) = %s revertable=%v block=%q", c.ID, c.Op, c.Status, c.Revertable, c.RevertBlock)
		}
	}

	applyDeps := appskill.ApplyDeps{
		Proposals: proposals, Decisions: decisions, Ownership: ownership,
		Catalog: catalog, Writer: catalog, Budget: 1 << 20,
	}
	revert := func(id, reason string) {
		t.Helper()
		if err := appskill.Revert(ctx, applyDeps, appskill.RevertInput{
			ID: id, Reason: reason, Workspace: "", Now: time.Now(),
		}); err != nil {
			t.Fatalf("revert %s: %v", id, err)
		}
	}
	assertFiles := func(want map[string][]byte, skip string) {
		t.Helper()
		for rel, bytes := range want {
			if skip != "" && strings.HasPrefix(rel, skip) {
				continue
			}
			got, err := os.ReadFile(filepath.Join(learned, filepath.FromSlash(rel)))
			if err != nil {
				t.Fatalf("%s after revert: %v", rel, err)
			}
			if string(got) != string(bytes) {
				t.Errorf("%s changed across the revert", rel)
			}
		}
	}

	// Reverting the merge restores the survivor's original SKILL.md and
	// puts release-digest back — SKILL.md and references/layout.md —
	// byte for byte.
	revert(mergeChange.ID, "the merge dropped a skill the owner still wants")
	assertFiles(beforeFiles, "deploy-notes/")

	// Reverting the delete writes deploy-notes back from its recorded
	// pre-image.
	revert(deleteChange.ID, "the skill was still useful")
	assertFiles(beforeFiles, "")
	if got := learnedFiles(); !reflect.DeepEqual(got, beforeFiles) {
		t.Fatalf("learned files after both reverts drifted: %v", got)
	}

	// And the ownership rows are back at agent level, digests included.
	if got := ownershipRows(); !reflect.DeepEqual(got, beforeRows) {
		t.Fatalf("ownership rows after reverts = %v, want %v", got, beforeRows)
	}
}
