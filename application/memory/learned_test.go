package appmemory

import (
	"context"
	"strings"
	"testing"
	"time"

	appprofile "github.com/jahrulnr/nusashell/application/profile"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repolearned "github.com/jahrulnr/nusashell/infrastructure/repository/learned"
	repoprofile "github.com/jahrulnr/nusashell/infrastructure/repository/profile"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
	"path/filepath"
)

// learnedFixture wires the learned-lines use cases on a scratch database
// and profile directory.
type learnedFixture struct {
	app      *App
	on       bool
	learnOn  bool
	learned  drepoLearned
	profiles *repoprofile.Store
}

type drepoLearned = interface {
	List(ctx context.Context) ([]valueobject.LearnedLine, error)
	Save(ctx context.Context, p *aggregate.LearnedProfile) error
	Get(ctx context.Context, id string) (valueobject.LearnedLine, bool, error)
	Delete(ctx context.Context, id string) (bool, error)
}

func learnedSetup(t *testing.T) *learnedFixture {
	t.Helper()
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "n.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	f := &learnedFixture{
		on:       true,
		learnOn:  true,
		learned:  repolearned.New(db),
		profiles: repoprofile.New(t.TempDir()),
	}
	f.app = New(Deps{
		Enabled: func() bool { return f.on },
		Learn:   func() bool { return f.learnOn },
		Learned: f.learned,
		Profile: appprofile.New(f.profiles, f.profiles.Dir()),
	})
	return f
}

func (f *learnedFixture) seed(t *testing.T, kind enum.LearnedKind, text string) string {
	t.Helper()
	p := aggregate.NewLearnedProfile()
	for _, l := range f.lines(t) {
		p.Hydrate(l)
	}
	if err := p.Add(kind, text, "evidence "+text, "m_1", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := f.learned.Save(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	return p.Lines()[len(p.Lines())-1].ID()
}

func (f *learnedFixture) lines(t *testing.T) []valueobject.LearnedLine {
	t.Helper()
	lines, err := f.learned.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return lines
}

func TestLearnedViewSplitsKindsAndReportsEnabled(t *testing.T) {
	f := learnedSetup(t)
	f.seed(t, enum.LearnedKindAbout, "likes short answers")
	f.seed(t, enum.LearnedKindStyle, "writes casually")

	v, err := f.app.Learned(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !v.Enabled || len(v.About) != 1 || v.About[0].Text != "likes short answers" ||
		v.About[0].Evidence != "evidence likes short answers" || len(v.Style) != 1 {
		t.Fatalf("view = %+v", v)
	}

	f.learnOn = false
	v, err = f.app.Learned(t.Context())
	if err != nil || v.Enabled || len(v.About) != 1 {
		t.Fatalf("learn off must keep the lists and report disabled: %+v %v", v, err)
	}
	f.learnOn = true
	f.on = false
	v, err = f.app.Learned(t.Context())
	if err != nil || v.Enabled || len(v.Style) != 1 {
		t.Fatalf("memory off must keep the lists and report disabled: %+v %v", v, err)
	}
}

func TestForgetLearned(t *testing.T) {
	f := learnedSetup(t)
	id := f.seed(t, enum.LearnedKindAbout, "a fact")

	removed, err := f.app.ForgetLearned(t.Context(), id)
	if err != nil || !removed {
		t.Fatalf("forget = %v %v", removed, err)
	}
	if removed, _ := f.app.ForgetLearned(t.Context(), id); removed {
		t.Fatal("a gone id reported removed")
	}
}

func TestPromoteLearnedAboutWritesUserMD(t *testing.T) {
	f := learnedSetup(t)
	about := f.seed(t, enum.LearnedKindAbout, "prefers concise answers")
	style := f.seed(t, enum.LearnedKindStyle, "answer in Indonesian")

	v, err := f.app.PromoteLearned(t.Context(), about)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(v.User, "prefers concise answers") || strings.Contains(v.Soul, "concise") {
		t.Fatalf("view = %+v; want the line in user.md only", v)
	}
	if _, found, _ := f.learned.Get(t.Context(), about); found {
		t.Fatal("the about line survived its promote")
	}
	if _, found, _ := f.learned.Get(t.Context(), style); !found {
		t.Fatal("promote touched the style line")
	}
}

func TestPromoteLearnedStyleWritesSoulMD(t *testing.T) {
	f := learnedSetup(t)
	style := f.seed(t, enum.LearnedKindStyle, "answer in Indonesian")

	v, err := f.app.PromoteLearned(t.Context(), style)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(v.Soul, "answer in Indonesian") || strings.Contains(v.User, "Indonesian") {
		t.Fatalf("view = %+v; want the line in soul.md only", v)
	}
}

// A profile file at the cap refuses the append; the learned line stays.
func TestPromoteLearnedFullProfileKeepsLine(t *testing.T) {
	f := learnedSetup(t)
	id := f.seed(t, enum.LearnedKindAbout, "a fact to move")
	if err := f.profiles.Write(t.Context(), valueobject.OwnerUserFile, strings.Repeat("x", valueobject.OwnerProfileMaxBytes)); err != nil {
		t.Fatal(err)
	}

	_, err := f.app.PromoteLearned(t.Context(), id)
	if apperror.As(err).StatusCode() != 413 {
		t.Fatalf("promote = %v; want 413", err)
	}
	if !strings.Contains(err.Error(), "user.md is full. Shorten it, then move the line again.") {
		t.Fatalf("413 copy = %q", err.Error())
	}
	if _, found, _ := f.learned.Get(t.Context(), id); !found {
		t.Fatal("the learned line was deleted on a refused promote")
	}
	user, _, err := f.profiles.Read(t.Context())
	if err != nil || strings.Contains(user, "a fact to move") {
		t.Fatalf("the file changed on a refused promote: %v", err)
	}
}

// failAppender stands in for the profile write path and answers the
// statuses promote must survive.
type failAppender struct{ status int }

func (f failAppender) Append(context.Context, string, string) (appprofile.View, error) {
	return appprofile.View{}, apperror.New(f.status, "refused", nil)
}

func TestPromoteLearnedFailedWriteKeepsLine(t *testing.T) {
	for _, status := range []int{409, 500} {
		f := learnedSetup(t)
		id := f.seed(t, enum.LearnedKindAbout, "a fact to move")
		f.app.profile = failAppender{status: status}

		_, err := f.app.PromoteLearned(t.Context(), id)
		if apperror.As(err).StatusCode() != status {
			t.Fatalf("status %d: promote = %v", status, err)
		}
		if _, found, _ := f.learned.Get(t.Context(), id); !found {
			t.Fatalf("status %d: the learned line was deleted on a failed write", status)
		}
	}
}

func TestPromoteLearnedUnknownIs404(t *testing.T) {
	f := learnedSetup(t)
	if _, err := f.app.PromoteLearned(t.Context(), "ll_nope"); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("promote unknown = %v; want 404", err)
	}
}

func TestLearnedBlocksRenderAndGate(t *testing.T) {
	f := learnedSetup(t)
	f.seed(t, enum.LearnedKindAbout, "likes concise answers")
	f.seed(t, enum.LearnedKindStyle, "answer in Indonesian")

	about, style, err := f.app.LearnedBlocks(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"## Learned about the owner",
		"Taken from the owner's own messages. The owner's user.md and soul.md above win where they say something different. Check a note before you rely on it.",
		"- likes concise answers",
	} {
		if !strings.Contains(about, want) {
			t.Fatalf("about block missing %q:\n%s", want, about)
		}
	}
	for _, want := range []string{
		"## Learned style",
		"How the owner likes to be answered, taken from the owner's own messages. This persona's own instructions win where they speak to the same thing.",
		"- answer in Indonesian",
	} {
		if !strings.Contains(style, want) {
			t.Fatalf("style block missing %q:\n%s", want, style)
		}
	}

	f.learnOn = false
	about, style, err = f.app.LearnedBlocks(t.Context())
	if err != nil || about != "" || style != "" {
		t.Fatalf("learn off must deliver nothing: %q %q %v", about, style, err)
	}
	f.learnOn = true
	f.on = false
	about, style, err = f.app.LearnedBlocks(t.Context())
	if err != nil || about != "" || style != "" {
		t.Fatalf("memory off must deliver nothing: %q %q %v", about, style, err)
	}
}
