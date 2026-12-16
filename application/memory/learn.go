package appmemory

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	appprofile "github.com/jahrulnr/nusashell/application/profile"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/prompt"
)

// learnOp is one op as the model wrote it for the learn pass.
type learnOp struct {
	Op       string `json:"op"`
	Kind     string `json:"kind"`
	ID       string `json:"id"`
	Text     string `json:"text"`
	Evidence string `json:"evidence"`
}

// learnStep is the pass's third step: it reads the same owner-message
// window the short-memory step just read and asks the utility model once
// what the owner has shown about themselves and how they like to be
// answered. The reply's ops are checked like consolidation's — evidence
// must be an exact owner line — and applied through the learned
// profile's own rules, then saved once. It is skipped when memory.learn
// is off; a generator or parse failure fails the step and saves nothing.
func (a *App) learnStep(ctx context.Context, now time.Time, lastOK time.Time, generate Generator) error {
	if a.learned == nil || !a.learn() {
		return nil
	}
	owners, kept, convID, err := a.ownerWindowLines(ctx, now, lastOK)
	if err != nil {
		return err
	}
	if len(kept) == 0 {
		// Nothing said in the window: nothing new to learn.
		return nil
	}
	profile := aggregate.NewLearnedProfile()
	stored, err := a.learned.List(ctx)
	if err != nil {
		return err
	}
	for _, l := range stored {
		profile.Hydrate(l)
	}
	var in strings.Builder
	in.WriteString("<learned>\n")
	for _, l := range profile.Lines() {
		in.WriteString("[" + l.ID() + "] " + l.Kind().String() + " — " + l.Text() + "\n")
	}
	in.WriteString("</learned>\n\n<owner_messages>\n")
	for _, l := range kept {
		in.WriteString(l.text + "\n")
	}
	in.WriteString("</owner_messages>\n")

	raw, err := generate(ctx, convID, prompt.SystemPrompt("memory-learn"), in.String())
	if err != nil {
		return err
	}
	var reply struct {
		Ops []learnOp `json:"ops"`
	}
	text := strings.TrimSpace(raw)
	if i, j := strings.IndexByte(text, '{'), strings.LastIndexByte(text, '}'); i >= 0 && j > i {
		text = text[i : j+1] // past a code fence or a sentence the model added
	}
	if err := json.Unmarshal([]byte(text), &reply); err != nil {
		return apperror.New(502, "the utility model answered no learned-lines document", err)
	}
	if len(reply.Ops) > aggregate.LearnedOpsMax {
		a.log.Info("memory: dropped learn ops past the limit", "dropped", len(reply.Ops)-aggregate.LearnedOpsMax)
		reply.Ops = reply.Ops[:aggregate.LearnedOpsMax]
	}
	for _, op := range reply.Ops {
		mid, ok := quotedOwnerLine(owners, op.Evidence)
		if !ok {
			a.log.Debug("memory: learn op skipped", "op", op.Op, "id", op.ID, "kind", op.Kind, "why", "the evidence is not an owner line")
			continue
		}
		switch op.Op {
		case "add":
			kind, ok := enum.ParseLearnedKind(op.Kind)
			if !ok {
				a.log.Debug("memory: learn op skipped", "op", op.Op, "kind", op.Kind, "why", "unknown kind")
				continue
			}
			if a.scrub(op.Text) != op.Text {
				a.log.Debug("memory: learn op skipped", "op", op.Op, "kind", op.Kind, "why", "holds a credential")
				continue
			}
			if err := profile.Add(kind, op.Text, op.Evidence, mid, now); err != nil {
				a.log.Debug("memory: learn op skipped", "op", op.Op, "kind", op.Kind, "why", err.Error())
			}
		case "update":
			if a.scrub(op.Text) != op.Text {
				a.log.Debug("memory: learn op skipped", "op", op.Op, "id", op.ID, "why", "holds a credential")
				continue
			}
			if err := profile.Update(op.ID, op.Text, op.Evidence, mid, now); err != nil {
				a.log.Debug("memory: learn op skipped", "op", op.Op, "id", op.ID, "why", err.Error())
			}
		case "drop":
			if !profile.Drop(op.ID) {
				a.log.Debug("memory: learn op skipped", "op", op.Op, "id", op.ID, "why", "no such line")
			}
		default:
			a.log.Debug("memory: learn op skipped", "op", op.Op, "why", "unknown op")
		}
	}
	return a.learned.Save(ctx, profile)
}

// LearnedLineView is one learned line as the owner reads it.
type LearnedLineView struct {
	ID        string    `json:"id"`
	Text      string    `json:"text"`
	Evidence  string    `json:"evidence"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// LearnedView is the owner's learned profile for the settings page: the
// stored lines split by kind, and whether learning is on — memory itself
// on and memory.learn on. Lists stay whatever the switch says.
type LearnedView struct {
	Enabled bool              `json:"enabled"`
	About   []LearnedLineView `json:"about"`
	Style   []LearnedLineView `json:"style"`
}

// Learned answers the stored learned lines for the owner. enabled is
// memory on and memory.learn on; the lists are the stored set either way.
func (a *App) Learned(ctx context.Context) (LearnedView, error) {
	v := LearnedView{
		Enabled: a.enabled() && a.learn(),
		About:   []LearnedLineView{},
		Style:   []LearnedLineView{},
	}
	if a.learned == nil {
		return v, nil
	}
	lines, err := a.learned.List(ctx)
	if err != nil {
		return LearnedView{}, err
	}
	for _, l := range lines {
		view := LearnedLineView{ID: l.ID(), Text: l.Text(), Evidence: l.Evidence(), UpdatedAt: l.UpdatedAt()}
		if l.Kind() == enum.LearnedKindStyle {
			v.Style = append(v.Style, view)
		} else {
			v.About = append(v.About, view)
		}
	}
	return v, nil
}

// ForgetLearned deletes one learned line; it answers false when the id is
// gone.
func (a *App) ForgetLearned(ctx context.Context, id string) (bool, error) {
	if a.learned == nil {
		return false, nil
	}
	return a.learned.Delete(ctx, id)
}

// PromoteLearned moves one learned line into the owner profile — about
// lines to user.md, style lines to soul.md — through the profile write
// path, then deletes the learned line. The line is deleted only after the
// profile write succeeds; a refused write leaves both untouched.
func (a *App) PromoteLearned(ctx context.Context, id string) (appprofile.View, error) {
	if a.learned == nil {
		return appprofile.View{}, apperror.New(404, "no such learned line", nil)
	}
	line, found, err := a.learned.Get(ctx, id)
	if err != nil {
		return appprofile.View{}, err
	}
	if !found {
		return appprofile.View{}, apperror.New(404, "no such learned line", nil)
	}
	if a.profile == nil {
		return appprofile.View{}, errors.New("the owner profile write path is not wired")
	}
	name := valueobject.OwnerUserFile
	if line.Kind() == enum.LearnedKindStyle {
		name = valueobject.OwnerSoulFile
	}
	view, err := a.profile.Append(ctx, name, line.Text())
	if err != nil {
		return appprofile.View{}, err
	}
	if _, err := a.learned.Delete(ctx, id); err != nil {
		return appprofile.View{}, err
	}
	return view, nil
}

// LearnedBlocks renders the learned about and style blocks for room
// delivery; both are "" when memory or learning is off, nothing is
// stored, or the port is unwired. One load feeds both blocks.
func (a *App) LearnedBlocks(ctx context.Context) (about, style string, err error) {
	if a.learned == nil || !a.enabled() || !a.learn() {
		return "", "", nil
	}
	lines, err := a.learned.List(ctx)
	if err != nil {
		return "", "", err
	}
	return aggregate.LearnedAboutBlock(lines), aggregate.LearnedStyleBlock(lines), nil
}
