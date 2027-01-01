package appmemory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"

	appprofile "github.com/jahrulnr/nusashell/application/profile"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// learnOpProject suggests a memory for one project: what the owner showed
// there and only there. It is not an op on the learned profile, which
// rides every thread.
const learnOpProject = "project"

// learnProjectMemoryMax bounds how many of a project's memories, and how
// many earlier suggestions, the learn prompt lists.
const learnProjectMemoryMax = 40

// learnOp is one op as the model wrote it for the learn pass. Message and
// the embedded memory fields belong to a project op.
type learnOp struct {
	Op       string `json:"op"`
	Kind     string `json:"kind"`
	ID       string `json:"id"`
	From     string `json:"from"`
	Text     string `json:"text"`
	Evidence string `json:"evidence"`

	Message     string `json:"message"`
	Type        string `json:"type"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Body        string `json:"body"`
}

// ownerActivity scans the rooms the activity window can touch and notes
// every owner-chat line — the first chat of each chat day, in the owner's
// own time zone. Memory-off rooms are never read; the step's own gates
// (memory on, memory.learn) cover this scan with them.
func (a *App) ownerActivity(ctx context.Context, now time.Time) (*aggregate.OwnerActivity, error) {
	tz := "UTC"
	if a.timezone != nil {
		if v := strings.TrimSpace(a.timezone()); v != "" {
			tz = v
		}
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		loc = time.UTC
	}
	activity := aggregate.NewOwnerActivity(now, loc)
	ids, err := a.rooms.UpdatedSince(ctx, activity.Start())
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		info, err := a.rooms.Info(ctx, id)
		if err != nil {
			return nil, err
		}
		if !info.FeedsMemory() {
			continue
		}
		// Local-models-only rooms stay out of the learned profile too —
		// even their activity timestamps feed a block every thread's
		// learn step reads (ADR-0021 point 5). Sandboxed rooms stay out
		// the same way (#395).
		local, err := a.roomLocalOnly(ctx, info)
		if err != nil {
			return nil, err
		}
		if local {
			continue
		}
		msgs, err := a.rooms.LoadAt(ctx, id, 0, 0)
		if err != nil {
			return nil, err
		}
		for _, m := range msgs {
			if m.OwnerChat() {
				activity.Note(m.CreatedAt(), m.ID())
			}
		}
	}
	return activity, nil
}

// learnStep is the pass's third step: it reads the same owner-message
// window the short-memory step just read, notes the owner's first chat of
// each recent chat day, and asks the utility model once what the owner
// has shown about themselves and how they like to be answered. The
// reply's ops are checked like consolidation's — evidence must be an
// exact owner line, or for an about line one exact activity line — and
// applied through the learned profile's own rules in one Apply, then
// saved once. A message from a project's thread carries the project's
// name, and what holds only there comes back as a project op: it goes to
// the owner as a suggestion for that project's memory, through the same
// checks and queue as consolidation's. The project is the one the quoted
// message was written in, never one the model names. It answers how many
// suggestions it stored. It is skipped when memory.learn is off; a
// generator or parse failure fails the step and saves nothing.
func (a *App) learnStep(ctx context.Context, now time.Time, lastOK time.Time, generate Generator) (int, error) {
	if a.learned == nil || !a.learn() {
		return 0, nil
	}
	owners, kept, convID, err := a.ownerWindowLines(ctx, now, lastOK)
	if err != nil {
		return 0, err
	}
	if len(kept) == 0 {
		// Nothing said in the window: nothing new to learn.
		return 0, nil
	}
	activity, err := a.ownerActivity(ctx, now)
	if err != nil {
		return 0, err
	}
	// Where each kept message was written: its thread's place, and the
	// name of each project that has a line in the window.
	places := map[string]place{} // thread id → its place
	from := map[string]place{}   // message id → its thread's place
	projects := map[string]string{}
	for _, l := range kept {
		p, ok := places[l.convID]
		if !ok {
			if p, err = a.place(ctx, l.convID); err != nil {
				return 0, err
			}
			places[l.convID] = p
		}
		from[l.id] = p
		if p.project == "" || projects[p.project] != "" {
			continue
		}
		project, err := a.projects.Get(ctx, p.project)
		if err != nil {
			return 0, err
		}
		projects[p.project] = project.Name()
	}
	suggests := a.consolidation() == "suggest" && a.proposals != nil
	profile := aggregate.NewLearnedProfile()
	lines, err := a.learned.List(ctx)
	if err != nil {
		return 0, err
	}
	for _, l := range lines {
		profile.Hydrate(l)
	}
	var in strings.Builder
	fmt.Fprintf(&in, "<learned about=\"%d/%d\" style=\"%d/%d\">\n",
		profile.Used(enum.LearnedKindAbout), aggregate.LearnedProfileMaxPerKind,
		profile.Used(enum.LearnedKindStyle), aggregate.LearnedProfileMaxPerKind)
	for _, l := range profile.Lines() {
		in.WriteString("[" + l.ID() + "] " + l.Kind().String() + " — " + l.Text() + "\n")
	}
	in.WriteString("</learned>\n")
	if block := activity.Block(); block != "" {
		in.WriteString("\n" + block + "\n")
	}
	if suggests && len(projects) > 0 {
		block, err := a.projectMemoryBlock(ctx, projects)
		if err != nil {
			return 0, err
		}
		in.WriteString("\n" + block)
	}
	in.WriteString("\n<owner_messages>\n")
	for _, l := range kept {
		in.WriteString("[owner #" + l.id)
		if name := projects[from[l.id].project]; name != "" {
			fmt.Fprintf(&in, " project=%q", name)
		}
		in.WriteString("] " + l.text + "\n")
	}
	in.WriteString("</owner_messages>\n")

	answer, err := generate(ctx, appconversation.TextCall{Task: enum.TextTaskMemory, Variant: "learn", ConversationID: convID, User: in.String()})
	raw := answer.Text
	if err != nil {
		return 0, err
	}
	var reply struct {
		Ops []learnOp `json:"ops"`
	}
	text := strings.TrimSpace(raw)
	if i, j := strings.IndexByte(text, '{'), strings.LastIndexByte(text, '}'); i >= 0 && j > i {
		text = text[i : j+1] // past a code fence or a sentence the model added
	}
	if err := json.Unmarshal([]byte(text), &reply); err != nil {
		return 0, apperror.New(502, "the utility model answered no learned-lines document", err)
	}
	if len(reply.Ops) > aggregate.LearnedOpsMax {
		a.log.Info("memory: dropped learn ops past the limit", "dropped", len(reply.Ops)-aggregate.LearnedOpsMax)
		reply.Ops = reply.Ops[:aggregate.LearnedOpsMax]
	}
	var projectOps []learnOp
	reply.Ops = slices.DeleteFunc(reply.Ops, func(op learnOp) bool {
		if op.Op == learnOpProject {
			projectOps = append(projectOps, op)
			return true
		}
		return false
	})
	ops := make([]aggregate.LearnedOp, 0, len(reply.Ops))
	for _, op := range reply.Ops {
		kind, _ := enum.ParseLearnedOpKind(op.Op)
		ops = append(ops, aggregate.LearnedOp{
			Op: kind, Kind: learnedOpKind(op.Kind), ID: op.ID, From: op.From, Text: op.Text,
			Refused: a.learnOpRefusal(op),
		})
	}
	// Evidence resolves only for ops the caller did not already refuse —
	// a refused op never reaches the profile, so its evidence is moot.
	for i, op := range reply.Ops {
		if ops[i].Refused != nil {
			continue
		}
		mid, ok := a.learnOpEvidence(profile, activity, owners, op)
		if !ok {
			ops[i].Refused = errors.New("the evidence is not an owner line")
			continue
		}
		ops[i].EvidenceMessageID = mid
		ops[i].Evidence = op.Evidence
	}
	for i, res := range profile.Apply(ops, now) {
		if res != nil {
			a.log.Debug("memory: learn op refused", "op", reply.Ops[i].Op, "id", reply.Ops[i].ID, "kind", reply.Ops[i].Kind, "why", res.Error())
		}
	}
	if err := a.learned.Save(ctx, profile); err != nil {
		return 0, err
	}
	if !suggests {
		return 0, nil
	}
	stored := 0
	for _, op := range projectOps {
		// Only the named message is evidence: the same words said in
		// another project must not move the memory there.
		p, ok := from[op.Message]
		if !ok {
			a.log.Debug("memory: suggestion skipped", "op", op.Op, "name", op.Name, "why", "no such owner message")
			continue
		}
		prop, why := a.suggest(ctx, p, map[string]string{op.Message: owners[op.Message]}, suggestion{
			Op: string(enum.MemoryProposalAdd), Type: op.Type, Scope: "project", Name: op.Name,
			Description: op.Description, Body: op.Body, Evidence: op.Evidence,
		})
		if prop == nil {
			a.log.Debug("memory: suggestion skipped", "conversation", p.convID, "op", op.Op, "name", op.Name, "why", why)
			continue
		}
		if err := a.proposals.Add(ctx, prop); err != nil {
			a.log.Warn("memory: could not store a suggestion", "conversation", p.convID, "err", err)
			continue
		}
		stored++
	}
	return stored, nil
}

// projectMemoryBlock lists what each project in the window already
// remembers and what was already suggested for it — waiting or dismissed —
// so the model does not suggest the same thing under another name.
func (a *App) projectMemoryBlock(ctx context.Context, projects map[string]string) (string, error) {
	suggested, _, err := a.proposals.List(ctx, []enum.MemoryProposalStatus{enum.MemoryProposalPending, enum.MemoryProposalDismissed}, 0, 200)
	if err != nil {
		return "", err
	}
	ids := make([]string, 0, len(projects))
	for id := range projects {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	var b strings.Builder
	for _, id := range ids {
		scope, err := valueobject.ProjectMemoryScope(id)
		if err != nil {
			return "", err
		}
		hits, _, err := a.repo.List(ctx, drepo.MemoryFilter{Scopes: []valueobject.MemoryScope{scope}, Limit: learnProjectMemoryMax})
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&b, "<project_memory project=%q>\n", projects[id])
		for _, h := range hits {
			b.WriteString("- " + h.Memory.Name() + " — " + h.Memory.Description() + "\n")
		}
		listed := 0
		for _, s := range suggested {
			if s.Scope() == scope && s.Op() == enum.MemoryProposalAdd && listed < learnProjectMemoryMax {
				b.WriteString("- (suggested) " + s.Name() + " — " + s.Description() + "\n")
				listed++
			}
		}
		b.WriteString("</project_memory>\n")
	}
	return b.String(), nil
}

// learnedOpKind parses the op's kind field; an unparsable kind stays ""
// and counts for no kind in the put-back rule.
func learnedOpKind(v string) enum.LearnedKind {
	kind, _ := enum.ParseLearnedKind(v)
	return kind
}

// learnOpRefusal is the caller's own refusal of one op — a credential in
// the text — checked before any evidence work.
func (a *App) learnOpRefusal(op learnOp) error {
	if a.scrub(op.Text) != op.Text {
		return errors.New("holds a credential")
	}
	return nil
}

// learnOpEvidence resolves an op's evidence to the stored message it
// quotes: an exact owner line first — the rule consolidation shares —
// and for an about op only, an exact line of the activity block. merge
// needs no evidence. It answers the message id and whether either check
// held.
func (a *App) learnOpEvidence(profile *aggregate.LearnedProfile, activity *aggregate.OwnerActivity, owners map[string]string, op learnOp) (string, bool) {
	if op.Op == "merge" {
		return "", true
	}
	if mid, ok := quotedOwnerLine(owners, op.Evidence); ok {
		return mid, true
	}
	if !a.aboutOp(profile, op) {
		return "", false
	}
	return activity.Quoted(op.Evidence)
}

// aboutOp reports whether the op writes an about line: an add whose kind
// is about, or an update/drop whose stored line is about. Only about
// ops may quote the activity block — a style line never comes from when
// the owner was around.
func (a *App) aboutOp(profile *aggregate.LearnedProfile, op learnOp) bool {
	if op.Op == "add" {
		return learnedOpKind(op.Kind) == enum.LearnedKindAbout
	}
	for _, l := range profile.Lines() {
		if l.ID() == op.ID {
			return l.Kind() == enum.LearnedKindAbout
		}
	}
	return false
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
