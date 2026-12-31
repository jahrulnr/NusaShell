package job

import (
	"context"
	"slices"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// stepAnnouncedKeys are announced baselines the step boundary owns outside
// the head — the turn's origin. They are never head sections, so the removal
// pass must not read them as vanished ones.
var stepAnnouncedKeys = map[string]bool{"origin": true}

// syncContext is the step boundary's one announcement pass, run before
// each provider call on unconfined turns. Every standing section re-renders
// under the room's canonical view and each that differs from its announced
// text contributes one block — the skills catalog's line delta, a
// Delta-declaring record's own notice, the full text otherwise — then
// vanished sections report their removal in head order, the turn's origin
// lands when it differs from the last announced one, and pending completions
// close the bundle when the caller hands this boundary a non-empty set.
// All of it persists as ONE harness message:
// the model reads the boundary's whole context delta at once. Announced
// baselines advance only for what was written, so a section the pass could
// not evaluate keeps its baseline; announced keys this binary no longer
// recognizes — the retired name+input record keys — drop silently. A
// boundary with nothing to say writes nothing.
//
// Completions are events the turn chooses when to read, not standing state:
// the caller passes the exact records this boundary may spend — the first
// boundary passes only what the turn-start snapshot still finds pending, a
// boundary that folds an accepted owner steer passes everything pending,
// and every other boundary passes none — so the store is never read here
// and an occurrence the boundary did not render is never acknowledged.
func (d Deps) syncContext(ctx context.Context, convID string, conv *aggregate.Conversation, driver EnvironmentDriver, origin valueobject.TurnOrigin, completions []dservice.Completion) error {
	// Retired record keys — name+"\x00"+input — are dropped without a
	// word: the model was never told a section by that name, so there is
	// nothing to announce as removed.
	dirty := false
	for key := range conv.Announced() {
		if strings.Contains(key, "\x00") {
			conv.Unannounce(key)
			dirty = true
		}
	}

	var blocks []string
	announces := map[string]string{}
	// Section diffs need the committed baseline they compare against —
	// head and announced clear together on a fold, and the next turn's
	// recommit carries the rebuilt sections in the prompt itself, so a
	// boundary on an uncommitted room announces none of them.
	if conv.HeadCommitted() {
		sections, failed, err := d.headSections(d.headCanonCtx(ctx, conv, driver), conv, driver)
		if err != nil {
			return err
		}
		announced := conv.Announced()
		current := make(map[string]bool, len(sections))
		for _, s := range sections {
			current[s.name] = true
			prior, ok := announced[s.name]
			if body, changed := s.changeBody(prior, ok); changed {
				blocks = append(blocks, "Head section \""+s.name+"\" changed:\n\n"+body)
				announces[s.name] = s.text
			}
		}

		// Removals land in head order after every change; a section this
		// pass could not evaluate keeps its announced baseline.
		var removed []string
		for name, prior := range announced {
			if current[name] || stepAnnouncedKeys[name] || prior == "" || failed[name] {
				continue
			}
			removed = append(removed, name)
		}
		slices.SortFunc(removed, func(a, b string) int {
			if ra, rb := sectionRank(a), sectionRank(b); ra != rb {
				return ra - rb
			}
			return strings.Compare(a, b)
		})
		for _, name := range removed {
			blocks = append(blocks, "Head section \""+name+"\" was removed.")
			announces[name] = ""
		}
	}
	announced := conv.Announced()

	if o, ok := origin.Normalized(); ok {
		baseline := "turn origin: " + o.Description()
		if announced["origin"] != baseline {
			blocks = append(blocks, entity.RecordReminder("origin", baseline))
			announces["origin"] = baseline
		}
	}

	// Completions are events, not state: they never join the announced
	// map, each is delivered once by its key, and the clear runs only
	// after the record persisted — a failed write leaves them pending
	// for the next boundary. The caller's set is the whole spend: what it
	// did not hand over stays durable.
	if len(completions) > 0 {
		blocks = append(blocks, entity.RecordReminder(CompletionRecord, RenderCompletions(completions)))
	}

	if len(blocks) > 0 {
		var b strings.Builder
		for i, inner := range blocks {
			if i > 0 {
				b.WriteString("\n\n")
			}
			b.WriteString(entity.ReminderText(inner))
		}
		user, err := entity.NewUserMessage(valueobject.UserInput{Text: b.String()})
		if err != nil {
			return err
		}
		user.SetUserType(enum.LLMUserTypeHarness)
		if len(completions) > 0 {
			user.SetCompletionReceipts(completionReceipts(completions))
		}
		conv.Append(user)
		if _, err := d.Convs.AppendMessage(ctx, convID, user); err != nil {
			return err
		}
		if len(completions) > 0 && d.Completions != nil {
			d.Completions.AcknowledgeCompletions(convID, completions)
		}
	}
	for name, text := range announces {
		conv.Announce(name, text)
	}
	if dirty || len(announces) > 0 {
		return d.Convs.Save(ctx, conv)
	}
	return nil
}
