package job

import (
	"context"
	"strings"

	"github.com/jahrulnr/nusashell/application/skill"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/prompt"
)

// The committed system head is the room's standing context delivered once,
// inside the system prompt, instead of re-injected as records every step.
// Its sections are fixed and named; the base prompt — the conversation
// template plus the resident role — is code, never announced, and joins the
// head unheaded. What changes after the commit reaches the model as one
// harness reminder per changed section, and the announced texts — never
// the head string — are the baseline those reminders diff against.
const (
	headPersona   = "persona"
	headProject   = "project"
	headSkills    = "skills" // the section name is also the catalog tool's
	headWorkspace = "workspace"
)

// headSectionOrder fixes the order sections join the head and the order
// change and removal reminders land in.
var headSectionOrder = []string{headPersona, headProject, headSkills, headWorkspace}

// headSection is one named slice of the committed head: the text the head
// carries and the announced baseline diffs against. Empty text never
// reaches the head — an absent section is omitted, not rendered blank.
type headSection struct {
	name string
	text string
}

// syncSystemHead maintains the room's committed head for this turn. The
// committed state — the head string and the announced baselines — belongs
// to unconfined turns only: a confined contact's turn renders a fresh
// prompt of just the sections its grant allows and returns before any
// commit, announce, or reminder, so owner context never reaches it
// through the shared head and its turn never moves the baseline the
// owner's next turn diffs against. Unconfined turns read the frozen head
// itself — byte-identical every turn, changes arriving as reminders —
// computed under the room's own unscoped view.
//
// First commit (!HeadCommitted) stores the canonical join and announces
// every section silently. Later turns diff each canonical section against
// its announced text: a difference appends one harness reminder and
// advances the baseline; a vanished section announces its removal unless
// this turn could not evaluate it. The head string itself is never
// rewritten — a fold is what discards it, and the next turn commits anew
// without announcing what the rebuilt head already covers.
func (d Deps) syncSystemHead(ctx context.Context, convID string, conv *aggregate.Conversation, driver EnvironmentDriver) error {
	base := prompt.ConversationPrompt(conv.Resident() || conv.WatchOf() != "", "", "")
	if dservice.ConfinedWorkspace(ctx) {
		wire, _, err := d.headSections(ctx, conv, driver)
		if err != nil {
			return err
		}
		conv.SetSystemPrompt(joinHead(base, wire))
		return nil
	}
	canon, failed, err := d.headSections(d.headCanonCtx(ctx, conv, driver), conv, driver)
	if err != nil {
		return err
	}
	head := joinHead(base, canon)
	if conv.HeadCommitted() {
		conv.SetSystemPrompt(conv.Head())
	} else {
		conv.SetSystemPrompt(head)
	}
	if !conv.HeadCommitted() {
		announced := make(map[string]string, len(canon))
		for _, s := range canon {
			announced[s.name] = s.text
		}
		conv.CommitHead(head, announced)
		return d.Convs.Save(ctx, conv)
	}
	announced := conv.Announced()
	current := make(map[string]string, len(canon))
	for _, s := range canon {
		current[s.name] = s.text
	}
	changed := false
	for _, s := range canon {
		prior, ok := announced[s.name]
		if ok && prior == s.text {
			continue
		}
		body := s.text
		if s.name == headSkills && ok {
			// The catalog diffs on the fields the model reads, so a
			// digest-only render is no news: the baseline keeps the last
			// announced text and the next real change still diffs against
			// what the model was actually told. An incomparable baseline
			// announces the full render as the new one.
			if notice, deltaChanged, comparable := skill.CatalogDelta(prior, s.text); comparable {
				if !deltaChanged {
					continue
				}
				body = notice
			}
		}
		if err := d.appendHeadReminder(ctx, convID, conv, "Head section \""+s.name+"\" changed:\n\n"+body); err != nil {
			return err
		}
		conv.Announce(s.name, s.text)
		changed = true
	}
	for _, name := range headSectionOrder {
		if _, present := current[name]; present {
			continue
		}
		prior, ok := announced[name]
		if !ok || prior == "" || failed[name] {
			continue
		}
		if err := d.appendHeadReminder(ctx, convID, conv, "Head section \""+name+"\" was removed."); err != nil {
			return err
		}
		conv.Announce(name, "")
		changed = true
	}
	if changed {
		return d.Convs.Save(ctx, conv)
	}
	return nil
}

// headCanonCtx is the room's own view of its standing context: the turn's
// context with the contact grant lifted and the canonical workspace
// binding restored, so committed head state never moves with one turn's
// audience.
func (d Deps) headCanonCtx(ctx context.Context, conv *aggregate.Conversation, driver EnvironmentDriver) context.Context {
	return dservice.WithWorkspaceDir(dservice.WithoutContactAccess(ctx), TurnWorkspace(conv, driver))
}

// HeadPrompt answers the system prompt an unscoped turn sends — the
// committed head once it exists, the canonical join before it — for read
// paths that estimate what a turn carries (the context footer). It
// touches no committed state and renders nothing for a committed room:
// the frozen head is the answer.
func (d Deps) HeadPrompt(ctx context.Context, conv *aggregate.Conversation, driver EnvironmentDriver) (string, error) {
	if conv.HeadCommitted() {
		return conv.Head(), nil
	}
	sections, _, err := d.headSections(d.headCanonCtx(ctx, conv, driver), conv, driver)
	if err != nil {
		return "", err
	}
	return joinHead(prompt.ConversationPrompt(conv.Resident() || conv.WatchOf() != "", "", ""), sections), nil
}

// headSections renders the room's standing sections in head order under
// the context it is given — the canonical unscoped view for committed
// state, the turn's own view for what this audience's prompt may carry.
// failed names a section this call could not evaluate (only the skills
// catalog can fail soft): its announced baseline must survive, so the
// removal pass skips it.
func (d Deps) headSections(ctx context.Context, conv *aggregate.Conversation, driver EnvironmentDriver) ([]headSection, map[string]bool, error) {
	persona, err := d.RoomPersona(ctx, conv)
	if err != nil {
		return nil, nil, err
	}
	var sections []headSection
	if persona != "" {
		sections = append(sections, headSection{headPersona, persona})
	}
	instructions, err := d.ProjectInstructions(ctx, conv)
	if err != nil {
		return nil, nil, err
	}
	if block := prompt.ProjectInstructionsPrompt(instructions); block != "" {
		sections = append(sections, headSection{headProject, block})
	}
	skills, failed, err := d.headSkillsSection(ctx, driver)
	if err != nil {
		return nil, nil, err
	}
	if skills.text != "" {
		sections = append(sections, skills)
	}
	// The workspace binding keeps the pin's audience rule: a confined
	// turn that may not read the workspace sees no directory to cite.
	dir := dservice.WorkspaceDir(ctx)
	rules, scoped := dservice.ContactAccessFrom(ctx)
	if !scoped || rules.Unrestricted() || (dir != "" && rules.AllowsTool(valueobject.AccessReadWorkspace)) {
		sections = append(sections, headSection{headWorkspace, workspaceSectionText(dir, dservice.ExtraFolders(ctx))})
	}
	return sections, failed, nil
}

// headSkillsSection renders the skills catalog as the JSON the skills tool
// reports, or "" when the section does not apply to this view — no store
// wired, the turn's access denies the catalog tool, or a confined turn
// with no workspace root. A catalog that cannot be listed or rendered is
// not an absent section: it is reported in failed so the announced
// baseline survives the transient error.
func (d Deps) headSkillsSection(ctx context.Context, driver EnvironmentDriver) (headSection, map[string]bool, error) {
	if d.Skills == nil || !headSkillsVisible(ctx, driver) {
		return headSection{}, nil, nil
	}
	catalog, err := d.Skills.List(ctx, dservice.WorkspaceDir(ctx))
	if err != nil {
		return headSection{}, map[string]bool{headSkills: true}, nil
	}
	text, err := skill.RenderCatalog(catalog)
	if err != nil {
		return headSection{}, map[string]bool{headSkills: true}, nil
	}
	return headSection{headSkills, text}, nil, nil
}

// headSkillsVisible is the catalog's audience gate, the same verdict the
// retired per-step record applied: the driver must offer the skills tool
// as system-callable — the check ToolContexts ran — and the turn's access
// rules must still admit it.
func headSkillsVisible(ctx context.Context, driver EnvironmentDriver) bool {
	tool, ok := driver.Tool(headSkills)
	return ok && tool.Schema().CallableBySystem() && restrictedToolAllowed(ctx, tool.Schema())
}

// workspaceSectionText is the workspace section's content — the same
// sentence the retired workspace pin recorded, extras and "(unset)"
// included.
func workspaceSectionText(dir string, extra []string) string {
	shown := dir
	if shown == "" {
		shown = "(unset)"
	}
	if len(extra) > 0 {
		shown += "; also reachable by absolute path: " + strings.Join(extra, ", ")
	}
	return "workspace changed to " + shown
}

// joinHead renders the system prompt the aggregate carries: the base
// prompt, then each non-empty section in head order.
func joinHead(base string, sections []headSection) string {
	var b strings.Builder
	b.WriteString(base)
	for _, s := range sections {
		b.WriteString("\n\n")
		b.WriteString(headBlock(s))
	}
	return b.String()
}

// headBlock renders one section inside the prompt. The persona joins bare
// — the same slot ConversationPrompt gave it — and the project block
// carries its own framing; the catalog and the binding get a heading so
// the model can tell standing JSON from prose.
func headBlock(s headSection) string {
	switch s.name {
	case headSkills:
		return "# Skills\n\n" + s.text
	case headWorkspace:
		return "# Workspace\n\n" + s.text
	default:
		return s.text
	}
}

// appendHeadReminder persists one section change as a harness user line —
// machine provenance the model reads as input, never owner text. inner is
// the reminder's content between the tags.
func (d Deps) appendHeadReminder(ctx context.Context, convID string, conv *aggregate.Conversation, inner string) error {
	user, err := entity.NewUserMessage(valueobject.UserInput{Text: entity.ReminderText(inner)})
	if err != nil {
		return err
	}
	user.SetUserType(enum.LLMUserTypeHarness)
	conv.Append(user)
	_, err = d.Convs.AppendMessage(ctx, convID, user)
	return err
}

// announceContext delivers one step-level context record as a harness
// reminder when the announced baseline for key differs from baseline —
// the value Announce stores and the next pass diffs against. inner is the
// reminder body. A matching baseline writes nothing: the model already
// holds that state. The reminder persists immediately; the baseline
// rides the step's own meta save, so a crashed step re-announces rather
// than loses the record.
func (d Deps) announceContext(ctx context.Context, convID string, conv *aggregate.Conversation, key, baseline, inner string) error {
	if prior, ok := conv.Announced()[key]; ok && prior == baseline {
		return nil
	}
	if err := d.appendHeadReminder(ctx, convID, conv, inner); err != nil {
		return err
	}
	conv.Announce(key, baseline)
	return nil
}
