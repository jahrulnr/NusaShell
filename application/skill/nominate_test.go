package skill

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// nominateConvs is the review room's store: Load answers the room. The
// facts a nomination cites come from the bound pass, not from LoadAt.
type nominateConvs struct {
	drepo.Conversation
	conv *aggregate.Conversation
}

func (f *nominateConvs) Load(context.Context, string) (*aggregate.Conversation, error) {
	return f.conv, nil
}

// nominateRoom is a review room with a bound pass: the source window's
// owner line and model call are what its citations prove against.
func nominateRoom(t *testing.T) (*aggregate.Conversation, *ReviewPasses) {
	t.Helper()
	conv, err := aggregate.NewConversation("c_review1")
	if err != nil {
		t.Fatal(err)
	}
	if err := conv.SetReviewOf("conv:c_src"); err != nil {
		t.Fatal(err)
	}
	if err := conv.SetProject("p_ref"); err != nil {
		t.Fatal(err)
	}
	passes := NewReviewPasses()
	passes.bind(conv.ID(), passFacts(manageSource(t)))
	return conv, passes
}

func nominateCtx(convID string) context.Context {
	ctx := dservice.WithConversationID(context.Background(), convID)
	return dservice.WithTurnState(ctx)
}

func nominateDeps(t *testing.T, conv *aggregate.Conversation, passes *ReviewPasses, limit int, recent int) (NominateDeps, *buildDeps) {
	t.Helper()
	bd := newBuildDeps(t)
	bd.staging = func(roomID string) (string, error) { return "/store/" + roomID, nil }
	p, err := aggregate.NewProject("p_ref", "Reference", []string{"/ref/a"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	bd.projects = buildProjects{p: p}
	return NominateDeps{
		Build: bd.deps(),
		Manage: ManageDeps{
			Convs:  &nominateConvs{conv: conv},
			Passes: passes,
		},
		Limit:  func() int { return limit },
		Recent: func(context.Context, time.Time) (int, error) { return recent, nil },
	}, bd
}

func nominateNow() time.Time { return manageNow() }

// A review pass's nomination proves its citation against the bound pass
// facts, then starts a build whose source is the review room and whose
// brief ends with the nominated-by line naming the citation.
func TestNominateStartsABuildFromTheReviewRoom(t *testing.T) {
	conv, passes := nominateRoom(t)
	deps, bd := nominateDeps(t, conv, passes, 2, 0)
	roomID, err := Nominate(nominateCtx(conv.ID()), deps, NominateInput{
		Topic: "convert markdown tables to CSV",
		Brief: "the owner pasted three tables and converted each by hand",
		Evidence: Citation{
			Kind: "quote", Quote: "add a deploy checklist",
		},
		Now: nominateNow(),
	})
	if err != nil {
		t.Fatalf("nominate: %v", err)
	}
	if roomID != "c_build1" {
		t.Fatalf("room id = %q", roomID)
	}
	waitLaunch(t, bd.launch, 1)
	l := bd.launch.last()
	if l.Build.Source != conv.ID() {
		t.Fatalf("build source = %q, want the review room %q", l.Build.Source, conv.ID())
	}
	if l.Build.Project != "p_ref" {
		t.Fatalf("build project = %q, want the review room's project", l.Build.Project)
	}
	if !strings.Contains(l.Message, "the owner pasted three tables and converted each by hand\n\nNominated by the skill review pass. The evidence it cited: add a deploy checklist") {
		t.Fatalf("message does not carry the brief and nominated-by line:\n%s", l.Message)
	}
}

// A citation the pass cannot prove is a 400 before any build starts.
func TestNominateUnprovenEvidence(t *testing.T) {
	conv, passes := nominateRoom(t)
	deps, bd := nominateDeps(t, conv, passes, 2, 0)
	_, err := Nominate(nominateCtx(conv.ID()), deps, NominateInput{
		Topic:    "t",
		Brief:    "b",
		Evidence: Citation{Kind: "quote", Quote: "words nobody said"},
		Now:      nominateNow(),
	})
	ae := apperror.As(err)
	if ae == nil || ae.StatusCode() != 400 || !strings.Contains(ae.Error(), "the nomination's evidence") {
		t.Fatalf("err = %v, want 400 evidence refusal", err)
	}
	if bd.launch.count() != 0 {
		t.Fatal("an unproven nomination launched a build")
	}
}

// A daily cap of 0 is the owner's "nominations off".
func TestNominateNominationsOff(t *testing.T) {
	conv, passes := nominateRoom(t)
	deps, _ := nominateDeps(t, conv, passes, 0, 0)
	_, err := Nominate(nominateCtx(conv.ID()), deps, NominateInput{
		Topic: "t", Brief: "b",
		Evidence: Citation{Kind: "quote", Quote: "add a deploy checklist"},
		Now:      nominateNow(),
	})
	ae := apperror.As(err)
	if ae == nil || ae.StatusCode() != 409 || ae.Code() != "nominations_off" {
		t.Fatalf("err = %v, want 409 nominations_off", err)
	}
}

// Today's nominations spent is its own 409, distinct from the gate's busy.
func TestNominateNominationsSpent(t *testing.T) {
	conv, passes := nominateRoom(t)
	deps, _ := nominateDeps(t, conv, passes, 2, 2)
	_, err := Nominate(nominateCtx(conv.ID()), deps, NominateInput{
		Topic: "t", Brief: "b",
		Evidence: Citation{Kind: "quote", Quote: "add a deploy checklist"},
		Now:      nominateNow(),
	})
	ae := apperror.As(err)
	if ae == nil || ae.StatusCode() != 409 || ae.Code() != "nominations_spent" {
		t.Fatalf("err = %v, want 409 nominations_spent", err)
	}
	if !strings.Contains(ae.Error(), "2") {
		t.Fatalf("spent message %q does not name the limit", ae.Error())
	}
}

// A build already running refuses the nomination with the gate's busy.
func TestNominateGateBusyPassesThrough(t *testing.T) {
	conv, passes := nominateRoom(t)
	deps, bd := nominateDeps(t, conv, passes, 2, 0)
	bd.launch.block = make(chan struct{})
	// Occupy the shared gate the way an owner-started build would: the
	// Build deps carry their own gate, so start one through the same deps.
	if _, err := StartBuild(nominateCtx(""), deps.Build, BuildRequest{Topic: "owner build", Source: "owner"}); err != nil {
		t.Fatal(err)
	}
	waitLaunch(t, bd.launch, 1)
	defer close(bd.launch.block)

	_, err := Nominate(nominateCtx(conv.ID()), deps, NominateInput{
		Topic: "t", Brief: "b",
		Evidence: Citation{Kind: "quote", Quote: "add a deploy checklist"},
		Now:      nominateNow(),
	})
	ae := apperror.As(err)
	if ae == nil || ae.StatusCode() != 409 || ae.Code() != "busy" {
		t.Fatalf("err = %v, want 409 busy passed through", err)
	}
}

// A learned library with no room refuses the nomination before a build
// starts — and the refusal spends none of today's nominations: the next
// call, once room exists, starts.
func TestNominateLibraryFull(t *testing.T) {
	conv, passes := nominateRoom(t)
	deps, bd := nominateDeps(t, conv, passes, 2, 0)
	full := true
	bd.library = func(context.Context) (int, int, error) {
		if full {
			return 1 << 20, 1 << 20, nil
		}
		return 0, 1 << 20, nil
	}
	in := NominateInput{
		Topic: "t", Brief: "b",
		Evidence: Citation{Kind: "quote", Quote: "add a deploy checklist"},
		Now:      nominateNow(),
	}
	_, err := Nominate(nominateCtx(conv.ID()), deps, in)
	ae := apperror.As(err)
	if ae == nil || ae.StatusCode() != 409 || ae.Code() != "library_full" {
		t.Fatalf("err = %v, want 409 library_full", err)
	}
	if bd.launch.count() != 0 {
		t.Fatal("a full library launched a build")
	}
	full = false
	roomID, err := Nominate(nominateCtx(conv.ID()), deps, in)
	if err != nil {
		t.Fatalf("nomination after room freed: %v", err)
	}
	if roomID == "" {
		t.Fatal("no room id answered")
	}
	waitLaunch(t, bd.launch, 1)
}

// A room with no bound pass — ordinary or builder — cannot nominate: the
// manage facts path answers its 409 before anything else runs.
func TestNominateWithoutAPassIsAnError(t *testing.T) {
	conv, _ := nominateRoom(t)
	deps, _ := nominateDeps(t, conv, NewReviewPasses(), 2, 0)
	_, err := Nominate(nominateCtx(conv.ID()), deps, NominateInput{
		Topic: "t", Brief: "b",
		Evidence: Citation{Kind: "quote", Quote: "add a deploy checklist"},
		Now:      nominateNow(),
	})
	if err == nil || !strings.Contains(err.Error(), "no review pass is running") {
		t.Fatalf("err = %v, want the no-pass 409", err)
	}
}

// The cited-line rendering names each citation shape for the brief.
func TestCitedLineRendersEachKind(t *testing.T) {
	if got := citedLine(Citation{Kind: "quote", Quote: "add a deploy checklist"}); got != "add a deploy checklist" {
		t.Fatalf("quote = %q", got)
	}
	if got := citedLine(Citation{Kind: "call", Call: "#12", Tool: "read_file"}); got != "call #12 (read_file)" {
		t.Fatalf("call = %q", got)
	}
	if got := citedLine(Citation{Kind: "repeat", Turns: []string{"m1", "m2"}}); got != "owner turns m1, m2" {
		t.Fatalf("repeat = %q", got)
	}
}
