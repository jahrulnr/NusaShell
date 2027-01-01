package appmemory

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// ShortMemory answers the owner's short memory for the owner's settings
// page and the index. Read path only.
func (a *App) ShortMemory(ctx context.Context) (*aggregate.ShortMemory, error) {
	if a.short == nil {
		return aggregate.NewShortMemory(), nil
	}
	return a.short.Load(ctx)
}

// ForgetTopic deletes one topic. It waits for a running pass to finish
// (the pass lock), so a pass cannot save the topic back. Answers false
// when the topic is gone.
func (a *App) ForgetTopic(ctx context.Context, id string) (bool, error) {
	if a.short == nil {
		return false, nil
	}
	a.maintMu.Lock()
	defer a.maintMu.Unlock()
	return a.short.Forget(ctx, id)
}

// passOwnerLine is one owner message inside the pass window, stamped and
// already clipped and scrubbed the way the model sees it, with the thread
// it was written in — the learn step reads its project from there.
type passOwnerLine struct {
	at     time.Time
	id     string
	convID string
	text   string
}

// ownerWindowLines reads the pass's owner-message window — the same one
// the short-memory and learn steps share: the first pass looks back a
// day, a later one resumes at the last ok but never further than a
// week. It answers every owner line's text (for the evidence check) and
// the kept lines, newest-budget-clipped and oldest-first, for the
// prompt, plus the newest touched thread's id for the utility call.
// Threads with memory off are never read.
func (a *App) ownerWindowLines(ctx context.Context, now time.Time, lastOK time.Time) (owners map[string]string, kept []passOwnerLine, convID string, err error) {
	// The window is [start, now): the first pass ever looks back a day,
	// a later one resumes at the last ok but never further than a week.
	start := now.Add(-aggregate.ShortMemoryFirstWindow)
	if !lastOK.IsZero() {
		start = lastOK
		if floor := now.Add(-aggregate.ShortMemoryWindowMax); start.Before(floor) {
			start = floor
		}
	}
	// Threads touched inside the window, memory-off ones excluded before
	// a line is read. Only these rooms have their history opened.
	ids, err := a.rooms.UpdatedSince(ctx, start)
	if err != nil {
		return nil, nil, "", err
	}
	owners = map[string]string{} // message id → its text as the model saw it
	var lines []passOwnerLine
	for _, id := range ids {
		info, err := a.rooms.Info(ctx, id)
		if err != nil {
			return nil, nil, "", err
		}
		if !info.FeedsMemory() {
			continue
		}
		// A room in a local-models-only project stays out of the pass:
		// its lines would reach the global short memory and learned
		// profile every thread reads (ADR-0021 point 5). A sandboxed
		// room's lines stay out for the same reason (#395): they are not
		// the owner's.
		local, err := a.roomLocalOnly(ctx, info)
		if err != nil {
			return nil, nil, "", err
		}
		if local {
			continue
		}
		if convID == "" {
			convID = id // UpdatedSince answers newest first
		}
		msgs, err := a.rooms.LoadAt(ctx, id, 0, 0)
		if err != nil {
			return nil, nil, "", err
		}
		for _, m := range msgs {
			if !m.OwnerChat() {
				continue
			}
			at := m.CreatedAt()
			if at.Before(start) || !at.Before(now) {
				continue
			}
			text := a.scrub(clipRunes(m.Content(), consolidateOwnerMax))
			if strings.TrimSpace(text) == "" {
				continue
			}
			owners[m.ID()] = text
			lines = append(lines, passOwnerLine{at: at, id: m.ID(), convID: id, text: text})
		}
	}
	// Over the budget the newest owner lines stay, as consolidation keeps.
	keep := make([]bool, len(lines))
	budget := consolidateInputMax
	slices.SortStableFunc(lines, func(x, y passOwnerLine) int { return x.at.Compare(y.at) })
	for i := len(lines) - 1; i >= 0; i-- {
		if n := len([]rune(lines[i].text)); n <= budget {
			keep[i], budget = true, budget-n
		}
	}
	for i, l := range lines {
		if keep[i] {
			kept = append(kept, l)
		}
	}
	return owners, kept, convID, nil
}

// shortOp is one op as the model wrote it for the short-memory pass.
type shortOp struct {
	Op       string `json:"op"`
	ID       string `json:"id"`
	Label    string `json:"label"`
	Summary  string `json:"summary"`
	Evidence string `json:"evidence"`
}

// shortStep is the pass's second step: it reads the owner's lines since
// the last successful pass — the first pass looks back a day, later ones
// at most a week — and asks the utility model once which known topics
// came up and which are new. The whole window goes in one call; the
// reply's ops are checked like consolidation's and applied through the
// aggregate's own rules. A generator or parse failure fails the step and
// saves nothing.
func (a *App) shortStep(ctx context.Context, now time.Time, lastOK time.Time, generate Generator) error {
	if a.short == nil {
		return nil
	}
	owners, kept, convID, err := a.ownerWindowLines(ctx, now, lastOK)
	if err != nil {
		return err
	}
	// Whole local days since the last ok pass, capped; a first pass
	// decays by the maximum.
	elapsed := aggregate.ShortMemoryElapsedMax
	if !lastOK.IsZero() {
		elapsed = int(now.Sub(lastOK).Hours() / 24)
		elapsed = min(max(elapsed, 0), aggregate.ShortMemoryElapsedMax)
	}
	sm, err := a.short.Load(ctx)
	if err != nil {
		return err
	}
	if len(kept) == 0 {
		// Nothing said in the window: decay and prune still run.
		if err := sm.Maintain(now, elapsed, nil, nil); err != nil {
			return err
		}
		return a.short.Save(ctx, sm)
	}
	var in strings.Builder
	in.WriteString("<topics>\n")
	for _, t := range sm.Top(aggregate.ShortMemoryMaxTopics) {
		in.WriteString("[" + t.ID() + "] " + t.Label() + " — " + t.Summary() + "\n")
	}
	in.WriteString("</topics>\n\n<owner_messages>\n")
	for _, l := range kept {
		in.WriteString("[owner #" + l.id + "] " + l.text + "\n")
	}
	in.WriteString("</owner_messages>\n")

	answer, err := generate(ctx, appconversation.TextCall{Task: enum.TextTaskMemory, Variant: "short", ConversationID: convID, User: in.String()})
	raw := answer.Text
	if err != nil {
		return err
	}
	var reply struct {
		Ops []shortOp `json:"ops"`
	}
	text := strings.TrimSpace(raw)
	if i, j := strings.IndexByte(text, '{'), strings.LastIndexByte(text, '}'); i >= 0 && j > i {
		text = text[i : j+1] // past a code fence or a sentence the model added
	}
	if err := json.Unmarshal([]byte(text), &reply); err != nil {
		return apperror.New(502, "the utility model answered no topics document", err)
	}
	if len(reply.Ops) > aggregate.ShortMemoryOpsMax {
		a.log.Info("memory: dropped short-memory ops past the limit", "dropped", len(reply.Ops)-aggregate.ShortMemoryOpsMax)
		reply.Ops = reply.Ops[:aggregate.ShortMemoryOpsMax]
	}
	known := make(map[string]bool, len(sm.Topics()))
	for _, t := range sm.Topics() {
		known[t.ID()] = true
	}
	var seen []string
	var adds []aggregate.ShortTopicAdd
	for _, op := range reply.Ops {
		if _, ok := quotedOwnerLine(owners, op.Evidence); !ok {
			a.log.Debug("memory: short-memory op skipped", "op", op.Op, "id", op.ID, "label", op.Label, "why", "the evidence is not an owner line")
			continue
		}
		switch op.Op {
		case "seen":
			if !known[op.ID] {
				a.log.Debug("memory: short-memory op skipped", "op", op.Op, "id", op.ID, "why", "no such topic")
				continue
			}
			seen = append(seen, op.ID)
		case "add":
			if a.scrub(op.Label) != op.Label || a.scrub(op.Summary) != op.Summary {
				a.log.Debug("memory: short-memory op skipped", "op", op.Op, "label", op.Label, "why", "holds a credential")
				continue
			}
			// The aggregate refuses the whole pass over one bad add, so a
			// topic it would refuse (a summary past the limit) is left out
			// here and the night's other topics still land.
			if _, err := entity.NewShortTopic("", op.Label, op.Summary, "", now); err != nil {
				a.log.Info("memory: short-memory op skipped", "op", op.Op, "label", op.Label, "why", err.Error())
				continue
			}
			adds = append(adds, aggregate.ShortTopicAdd{Label: op.Label, Summary: op.Summary})
		default:
			a.log.Debug("memory: short-memory op skipped", "op", op.Op, "why", "unknown op")
		}
	}
	if err := sm.Maintain(now, elapsed, seen, adds); err != nil {
		return err
	}
	return a.short.Save(ctx, sm)
}
