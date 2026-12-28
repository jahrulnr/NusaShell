package skill

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

// seedLearned writes one nusashell skill into the fake world at the given
// ownership level, with the ownership digest matching the catalog digest —
// the standing the loop's own accepted writes leave.
func seedLearned(t *testing.T, w *decideWorld, name, desc string, level enum.SkillLevel) {
	t.Helper()
	if w.files == nil {
		w.files = map[string]string{}
	}
	if w.support == nil {
		w.support = map[string]map[string]string{}
	}
	if w.rows == nil {
		w.rows = map[string]*aggregate.SkillOwnership{}
	}
	content := decideRender(drepo.SkillDocument{
		Name: name, Description: desc, Body: "## Steps\n1. do the work\n\n## Verify\nit worked",
	})
	w.files["nusashell/"+name] = content
	digest := decideManifestDigest(content, w.support["nusashell/"+name])
	row, err := aggregate.NewSkillOwnership(enum.SkillRootNusashell, name, level, digest)
	if err != nil {
		t.Fatal(err)
	}
	w.rows["nusashell/"+name] = row
}

// learnedBytes is the budget the seeded skills use, so a test sets the
// budget to it for a library with no room.
func learnedBytes(skills map[string]string) int {
	used := 0
	for name, desc := range skills {
		used += aggregate.LearnedCatalogBytes(enum.SkillRootNusashell, name, desc)
	}
	return used
}

// triageFixture wires one due review trigger over a fake world: a source
// room at cadence, the review fakes, and the triage instructions set.
func triageFixture(t *testing.T, w *decideWorld, budget int, instructions string) (*reviewConvs, *reviewStates, *reviewLaunch, ReviewDeps, *aggregate.Conversation) {
	t.Helper()
	convs, states := newReviewConvs(), newReviewStates()
	launch := &reviewLaunch{convs: convs, states: states}
	conv := workRoom(t, "", "", 15, time.Now())
	convs.add(conv)
	deps := reviewDeps(convs, states, launch.launch, cadence15)
	deps.Catalog = decideCatalog{w}
	deps.Ownership = decideOwnership{w}
	deps.Budget = func() int { return budget }
	deps.TriageInstructions = instructions
	return convs, states, launch, deps, conv
}

func waitLaunchCount(t *testing.T, l *reviewLaunch, n int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for l.count() < n {
		if time.Now().After(deadline) {
			t.Fatalf("launch %d never arrived (have %d)", n, l.count())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// A full library with two loop-owned skills and no triage on record: the
// due review's place goes to the triage pass — its own room, mark, title,
// and brief — and the finished room's count and mark stay for its own
// review on the next turn.
func TestTriageTakesTheDueReviewsPlace(t *testing.T) {
	w := &decideWorld{}
	seedLearned(t, w, "release-notes", "Use when writing release notes", enum.SkillLevelAgent)
	seedLearned(t, w, "deploy-checklist", "Use when checking a deploy", enum.SkillLevelAgent)
	used := learnedBytes(map[string]string{
		"release-notes":    "Use when writing release notes",
		"deploy-checklist": "Use when checking a deploy",
	})
	_, states, launch, deps, conv := triageFixture(t, w, used, "Triage.\nLibrary: {{library}}\nFree: {{target}}\nIndex:\n{{index}}")

	ReviewTrigger(context.Background(), deps, conv.ID(), webTurn)
	st := waitPass(t, states, triageScope)

	if st.LastResult != reviewResultNone {
		t.Fatalf("library row result = %q, want none", st.LastResult)
	}
	waitLaunchCount(t, launch, 1)
	req := launch.last()
	if req.ReviewOf != triageScope {
		t.Fatalf("reviewOf = %q, want %q", req.ReviewOf, triageScope)
	}
	if req.Project != "" {
		t.Fatalf("project = %q, want none", req.Project)
	}
	if req.Workspace != "/fallback" {
		t.Fatalf("workspace = %q, want the fallback", req.Workspace)
	}
	if !strings.HasPrefix(req.Title, "Skill triage · ") {
		t.Fatalf("title = %q", req.Title)
	}
	if req.LabelBase != "skill-triage" {
		t.Fatalf("label base = %q, want skill-triage", req.LabelBase)
	}
	for _, want := range []string{
		"learned skills use " + strconv.Itoa(used) + " of " + strconv.Itoa(used) + " bytes",
		// target = used - (budget - budget/10) = used/10
		"Free: " + strconv.Itoa(used/10),
		"- deploy-checklist (" + strconv.Itoa(len("deploy-checklist")+len("Use when checking a deploy")) + " bytes): Use when checking a deploy",
		"- release-notes (" + strconv.Itoa(len("release-notes")+len("Use when writing release notes")) + " bytes): Use when writing release notes",
	} {
		if !strings.Contains(req.Message, want) {
			t.Fatalf("brief lacks %q:\n%s", want, req.Message)
		}
	}
	if strings.Contains(req.Message, "{{") {
		t.Fatalf("a placeholder survived:\n%s", req.Message)
	}
	// The source room's own review was not touched: its counter still
	// holds the counted calls and no pass marked its window.
	room, ok, err := states.RoomIterations(context.Background(), "conv:"+conv.ID(), conv.ID())
	if err != nil || !ok {
		t.Fatalf("room counter missing: ok=%v err=%v", ok, err)
	}
	if room.Iterations != 15 || !room.LastReviewedAt.IsZero() {
		t.Fatalf("room mark moved: %+v", room)
	}
	if scope := states.row("conv:" + conv.ID()); scope.LastResult != "" {
		t.Fatalf("the room's own scope recorded %q — the triage took its review", scope.LastResult)
	}
}

// Within the cooldown the ordinary review runs; at exactly 24 hours the
// triage takes the place again.
func TestTriageCooldown(t *testing.T) {
	w := &decideWorld{}
	seedLearned(t, w, "alpha-skill", "Use when doing alpha", enum.SkillLevelAgent)
	seedLearned(t, w, "beta-skill", "Use when doing beta", enum.SkillLevelAgent)
	used := learnedBytes(map[string]string{
		"alpha-skill": "Use when doing alpha",
		"beta-skill":  "Use when doing beta",
	})
	_, states, launch, deps, conv := triageFixture(t, w, used, "Triage {{index}}")
	now := time.Now()
	deps.Now = func() time.Time { return now }
	scope := "conv:" + conv.ID()

	ReviewTrigger(context.Background(), deps, conv.ID(), webTurn)
	waitPass(t, states, triageScope)
	waitLaunchCount(t, launch, 1)
	if got := launch.last().ReviewOf; got != triageScope {
		t.Fatalf("first launch reviewOf = %q, want triage", got)
	}

	// 23 hours later the library row is inside its cooldown: the due
	// review launches as an ordinary review of the source room.
	now = now.Add(23 * time.Hour)
	ReviewTrigger(context.Background(), deps, conv.ID(), webTurn)
	waitPass(t, states, scope)
	waitLaunchCount(t, launch, 2)
	if got := launch.last().ReviewOf; got != scope {
		t.Fatalf("second launch reviewOf = %q, want the room's review scope %q", got, scope)
	}

	// Exactly 24 hours after the triage pass, its place is due again.
	now = now.Add(time.Hour)
	ReviewTrigger(context.Background(), deps, conv.ID(), webTurn)
	waitLaunchCount(t, launch, 3)
	if got := launch.last().ReviewOf; got != triageScope {
		t.Fatalf("third launch reviewOf = %q, want triage again", got)
	}
}

// No triage when the library has room, when fewer than two learned skills
// are the loop's, when no budget is set, or when the instructions are not
// configured — the ordinary review path answers in every case.
func TestTriageStaysOff(t *testing.T) {
	t.Run("library has room", func(t *testing.T) {
		w := &decideWorld{}
		seedLearned(t, w, "alpha-skill", "Use when doing alpha", enum.SkillLevelAgent)
		seedLearned(t, w, "beta-skill", "Use when doing beta", enum.SkillLevelAgent)
		_, _, launch, deps, conv := triageFixture(t, w, 1<<20, "Triage {{index}}")
		ReviewTrigger(context.Background(), deps, conv.ID(), webTurn)
		waitLaunchCount(t, launch, 1)
		if got := launch.last().ReviewOf; got == triageScope {
			t.Fatal("a library with room ran a triage pass")
		}
	})
	t.Run("one owned skill", func(t *testing.T) {
		w := &decideWorld{}
		seedLearned(t, w, "alpha-skill", "Use when doing alpha", enum.SkillLevelAgent)
		seedLearned(t, w, "beta-skill", "Use when doing beta", enum.SkillLevelUser)
		used := learnedBytes(map[string]string{
			"alpha-skill": "Use when doing alpha",
			"beta-skill":  "Use when doing beta",
		})
		_, _, launch, deps, conv := triageFixture(t, w, used, "Triage {{index}}")
		ReviewTrigger(context.Background(), deps, conv.ID(), webTurn)
		waitLaunchCount(t, launch, 1)
		if got := launch.last().ReviewOf; got == triageScope {
			t.Fatal("one loop-owned skill ran a triage pass")
		}
	})
	t.Run("no budget", func(t *testing.T) {
		w := &decideWorld{}
		seedLearned(t, w, "alpha-skill", "Use when doing alpha", enum.SkillLevelAgent)
		seedLearned(t, w, "beta-skill", "Use when doing beta", enum.SkillLevelAgent)
		_, _, launch, deps, conv := triageFixture(t, w, 0, "Triage {{index}}")
		ReviewTrigger(context.Background(), deps, conv.ID(), webTurn)
		// Budget zero freezes the review too, so nothing may launch at all.
		deadline := time.Now().Add(500 * time.Millisecond)
		for launch.count() != 0 && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		if launch.count() != 0 {
			t.Fatalf("launched %d passes with no budget", launch.count())
		}
	})
	t.Run("no instructions", func(t *testing.T) {
		w := &decideWorld{}
		seedLearned(t, w, "alpha-skill", "Use when doing alpha", enum.SkillLevelAgent)
		seedLearned(t, w, "beta-skill", "Use when doing beta", enum.SkillLevelAgent)
		used := learnedBytes(map[string]string{
			"alpha-skill": "Use when doing alpha",
			"beta-skill":  "Use when doing beta",
		})
		_, _, launch, deps, conv := triageFixture(t, w, used, "")
		ReviewTrigger(context.Background(), deps, conv.ID(), webTurn)
		waitLaunchCount(t, launch, 1)
		if got := launch.last().ReviewOf; got == triageScope {
			t.Fatal("empty triage instructions ran a triage pass")
		}
	})
}

// A skill the owner owns is neither counted toward the two a triage needs
// nor listed in the index — the merge may touch only what the loop wrote.
func TestTriageIndexListsOnlyLoopSkills(t *testing.T) {
	w := &decideWorld{}
	seedLearned(t, w, "alpha-skill", "Use when doing alpha", enum.SkillLevelAgent)
	seedLearned(t, w, "beta-skill", "Use when doing beta", enum.SkillLevelAgent)
	seedLearned(t, w, "owner-skill", "Use when doing owner work", enum.SkillLevelUser)
	used := learnedBytes(map[string]string{
		"alpha-skill": "Use when doing alpha",
		"beta-skill":  "Use when doing beta",
		"owner-skill": "Use when doing owner work",
	})
	_, _, launch, deps, conv := triageFixture(t, w, used, "Index:\n{{index}}")

	ReviewTrigger(context.Background(), deps, conv.ID(), webTurn)
	waitLaunchCount(t, launch, 1)
	req := launch.last()
	if req.ReviewOf != triageScope {
		t.Fatalf("reviewOf = %q, want triage", req.ReviewOf)
	}
	if !strings.Contains(req.Message, "- alpha-skill (") || !strings.Contains(req.Message, "- beta-skill (") {
		t.Fatalf("index lacks the loop's skills:\n%s", req.Message)
	}
	if strings.Contains(req.Message, "owner-skill") {
		t.Fatalf("the owner's skill entered the triage index:\n%s", req.Message)
	}
}

// A merge the triage room applied records the same outcome a review pass's
// does: applied, with the change id, on the library row.
func TestTriageAppliedMergeRecordsOnLibraryRow(t *testing.T) {
	w := &decideWorld{}
	seedLearned(t, w, "alpha-skill", "Use when doing alpha", enum.SkillLevelAgent)
	seedLearned(t, w, "beta-skill", "Use when doing beta", enum.SkillLevelAgent)
	used := learnedBytes(map[string]string{
		"alpha-skill": "Use when doing alpha",
		"beta-skill":  "Use when doing beta",
	})
	convs, states := newReviewConvs(), newReviewStates()
	manageOut := callRound(t, "rm1", "skill_manage", "skill change applied: alpha-skill (merge)\nchange: sprop_tri\ndigest: d1", false)
	launch := &reviewLaunch{convs: convs, states: states, roomMsgs: []entity.Message{manageOut}}
	conv := workRoom(t, "", "", 15, time.Now())
	convs.add(conv)
	deps := reviewDeps(convs, states, launch.launch, cadence15)
	deps.Catalog = decideCatalog{w}
	deps.Ownership = decideOwnership{w}
	deps.Budget = func() int { return used }
	deps.TriageInstructions = "Triage {{index}}"

	ReviewTrigger(context.Background(), deps, conv.ID(), webTurn)
	st := waitPass(t, states, triageScope)

	if st.LastResult != reviewResultApplied || st.LastChangeID != "sprop_tri" {
		t.Fatalf("library row = result %q change %q, want applied sprop_tri", st.LastResult, st.LastChangeID)
	}
}

// errCatalog fails every list — the due check's read error.
type errCatalog struct{ drepo.Skills }

func (errCatalog) List(context.Context, string) (drepo.SkillCatalog, error) {
	return drepo.SkillCatalog{}, errors.New("catalog store gone")
}

// A live in-flight claim on the library row held by another pass keeps the
// triage home: the due review launches as the ordinary review instead.
func TestTriageClaimHeldElsewhereRunsTheReview(t *testing.T) {
	w := &decideWorld{}
	seedLearned(t, w, "alpha-skill", "Use when doing alpha", enum.SkillLevelAgent)
	seedLearned(t, w, "beta-skill", "Use when doing beta", enum.SkillLevelAgent)
	used := learnedBytes(map[string]string{
		"alpha-skill": "Use when doing alpha",
		"beta-skill":  "Use when doing beta",
	})
	_, states, launch, deps, conv := triageFixture(t, w, used, "Triage {{index}}")
	if err := states.Save(context.Background(), drepo.SkillReviewState{
		Scope:         triageScope,
		InFlightUntil: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}

	ReviewTrigger(context.Background(), deps, conv.ID(), webTurn)
	waitLaunchCount(t, launch, 1)
	if got := launch.last().ReviewOf; got != "conv:"+conv.ID() {
		t.Fatalf("reviewOf = %q, want the room's review scope — the held claim must not run triage", got)
	}
	if row := states.row(triageScope); row.LastResult != "" {
		t.Fatalf("triage recorded %q while its claim was held elsewhere", row.LastResult)
	}
}

// A catalog read error in the due check logs skill_triage at WARN and the
// ordinary review path is followed — here it meets the same read failure
// and records the pass unavailable, with no triage claimed.
func TestTriageCatalogErrorFallsThroughToReview(t *testing.T) {
	convs, states := newReviewConvs(), newReviewStates()
	launch := &reviewLaunch{convs: convs, states: states}
	conv := workRoom(t, "", "", 15, time.Now())
	convs.add(conv)
	var logBuf bytes.Buffer
	deps := reviewDeps(convs, states, launch.launch, cadence15)
	deps.Catalog = errCatalog{}
	deps.TriageInstructions = "Triage {{index}}"
	deps.Log = slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn}))

	ReviewTrigger(context.Background(), deps, conv.ID(), webTurn)
	st := waitPass(t, states, "conv:"+conv.ID())

	if !strings.Contains(logBuf.String(), "skill_triage") {
		t.Fatalf("no skill_triage warning logged:\n%s", logBuf.String())
	}
	if st.LastResult != reviewResultUnavailable {
		t.Fatalf("review result = %q, want unavailable after the catalog error", st.LastResult)
	}
	if row := states.row(triageScope); row.LastResult != "" || !row.InFlightUntil.IsZero() {
		// The claim may hold its TTL, but no outcome may be recorded.
		if row.LastResult != "" {
			t.Fatalf("triage recorded %q on a failed due check", row.LastResult)
		}
	}
	for _, req := range launch.reqs {
		if req.ReviewOf == triageScope {
			t.Fatal("a triage pass launched despite the catalog error")
		}
	}
}
