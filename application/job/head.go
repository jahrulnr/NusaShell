package job

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/jahrulnr/nusashell/application/skill"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/prompt"
)

// The committed system head is the room's standing context delivered once,
// inside the system prompt, instead of re-injected as records every step.
// Deps.Heads keeps it in memory; nothing of it is stored (ADR-0032).
// Its sections are fixed and named; the base prompt — the conversation
// template plus the resident role — is code, never announced, and joins the
// head unheaded. What changes after the commit reaches the model bundled
// into one harness reminder per step boundary, and the announced texts —
// never the head string — are the baseline those reminders diff against.
const (
	headModel       = "model" // working notes for the turn's model lineage
	headBrowserWork = "browser_work"
	headPersona     = "persona"
	headSides       = "sides"
	headProject     = "project"
	headSkills      = "skills" // the section name is also the catalog tool's
	headLearned     = "learned_skills"
	headWorkspace   = "workspace"
)

// contextSectionPinned fixes where the standing context records the owner
// knows by name sit in the head: owner profile, memory, project layout.
// Every other system tool-context record sorts by name after them, ahead
// of the two computed inventories.
var contextSectionPinned = []string{"owner", "memory", "project_context"}

// headSection is one named slice of the committed head: the text the head
// carries and the announced baseline diffs against. Empty text never
// reaches the head — an absent section is omitted, not rendered blank.
// record is non-nil when the section is a driver-rendered tool-context
// record, which carries its own change contract (Dedup, Delta).
type headSection struct {
	name   string
	text   string
	record *ToolContext
}

// syncSystemHead sets the turn's system prompt from the room's committed
// head, as Deps.Heads keeps it. The committed state — the head string and the announced baselines
// — belongs to unconfined turns only: a confined contact's turn renders a
// fresh prompt of just the sections its grant allows, plus the turn's
// origin as a final context section, and returns before any commit,
// announce, or reminder, so owner context never reaches it through the
// shared head and its turn never moves the baseline the owner's next turn
// diffs against. An unconfined turn whose head is already committed reads
// the frozen head itself — byte-identical every turn, changes arriving as
// step-boundary reminders — while a room without one, such as any room on its
// first turn after a start, commits the canonical join and announces every
// section silently. What its history already says about the standing context
// becomes part of the baseline, so the next boundary neither repeats the origin
// nor leaves an old section note standing against the new head.
func (d Deps) syncSystemHead(ctx context.Context, conv *aggregate.Conversation, driver EnvironmentDriver, origin valueobject.TurnOrigin) error {
	if err := d.reconcileFusion(ctx, conv); err != nil {
		return err
	}
	base := prompt.ConversationPrompt(conv.Role().HeadPrompt(), "", "")
	if dservice.ConfinedWorkspace(ctx) {
		sections, _, err := d.headSections(ctx, conv, driver)
		if err != nil {
			return err
		}
		if o, ok := origin.Normalized(); ok {
			sections = append(sections, headSection{name: "origin", text: "turn origin: " + o.Description()})
		}
		conv.SetSystemPrompt(joinHead(base, sections))
		return nil
	}
	if d.Heads.restore(conv) {
		conv.SetSystemPrompt(conv.Head())
		return nil
	}
	sections, _, err := d.headSections(d.headCanonCtx(ctx, conv, driver), conv, driver)
	if err != nil {
		return err
	}
	head := joinHead(base, sections)
	conv.SetSystemPrompt(head)
	announced := historyBaselines(conv.Messages())
	for _, s := range sections {
		announced[s.name] = s.text
	}
	conv.CommitHead(head, announced)
	d.Heads.keep(conv)
	return nil
}

// headCanonCtx is the room's own view of its standing context: the turn's
// context with the contact grant lifted and the canonical workspace
// binding restored, so committed head state never moves with one turn's
// audience.
func (d Deps) headCanonCtx(ctx context.Context, conv *aggregate.Conversation, driver EnvironmentDriver) context.Context {
	dir := TurnWorkspace(conv, driver)
	return dservice.WithMachine(dservice.WithWorkspaceDir(dservice.WithoutContactAccess(ctx), dir), driver.Machine())
}

// HeadPrompt answers the system prompt an unscoped turn sends — the
// committed head while one is kept, the canonical join otherwise — for what
// runs beside a turn: the context footer's estimate and a fold on its own. It
// commits nothing and renders nothing for a committed room: the frozen head is
// the answer.
func (d Deps) HeadPrompt(ctx context.Context, conv *aggregate.Conversation, driver EnvironmentDriver) (string, error) {
	if d.Heads.restore(conv) {
		return conv.Head(), nil
	}
	sections, _, err := d.headSections(d.headCanonCtx(ctx, conv, driver), conv, driver)
	if err != nil {
		return "", err
	}
	return joinHead(prompt.ConversationPrompt(conv.Role().HeadPrompt(), "", ""), sections), nil
}

// headSections renders the room's standing sections in head order under
// the context it is given — the canonical unscoped view for committed
// state, the turn's own view for what this audience's prompt may carry:
// model notes, the browser-work guidance, persona, fusion sides, project,
// skills, workspace, the pinned context records, every
// other admitted tool-context record by name, then the two computed
// inventories. failed names a section this call could not evaluate (only
// the skills catalog can fail soft): its announced baseline must survive,
// so the removal pass skips it.
func (d Deps) headSections(ctx context.Context, conv *aggregate.Conversation, driver EnvironmentDriver) ([]headSection, map[string]bool, error) {
	persona, err := d.RoomPersona(ctx, conv)
	if err != nil {
		return nil, nil, err
	}
	var sections []headSection
	// The lineage's notes come first, so what the owner wrote reads after
	// them. They follow the turn's model: a switch to another lineage
	// announces the new notes, or the removal, like any section change.
	if notes := prompt.ModelPrompt(enum.ModelLineageOf(dservice.ModelID(ctx))); notes != "" {
		sections = append(sections, headSection{headModel, notes, nil})
	}
	sections = append(sections, headSection{headBrowserWork, prompt.SystemPrompt("browser-work"), nil})
	if persona != "" {
		sections = append(sections, headSection{headPersona, persona, nil})
	}
	sides, err := d.SideNotes(ctx, conv)
	if err != nil {
		return nil, nil, err
	}
	if sides != "" {
		sections = append(sections, headSection{headSides, sides, nil})
	}
	instructions, err := d.ProjectInstructions(ctx, conv)
	if err != nil {
		return nil, nil, err
	}
	if block := prompt.ProjectInstructionsPrompt(instructions); block != "" {
		sections = append(sections, headSection{headProject, block, nil})
	}
	skills, failed, err := d.headSkillsSection(ctx, driver)
	if err != nil {
		return nil, nil, err
	}
	if skills.text != "" {
		sections = append(sections, skills)
	}
	learned, err := d.learnedSkills(ctx, conv, driver)
	if err != nil {
		return nil, nil, err
	}
	if learned.Rule != "" {
		sections = append(sections, headSection{headLearned, learned.Rule, nil})
	}
	// The records render before the workspace section: on another machine
	// they are what connects, and the section says what that machine runs.
	records, err := headContextRecords(ctx, driver)
	if err != nil {
		return nil, nil, err
	}
	// The workspace binding keeps the pin's audience rule: a confined
	// turn that may not read the workspace sees no directory to cite.
	dir := dservice.WorkspaceDir(ctx)
	rules, scoped := dservice.ContactAccessFrom(ctx)
	if !scoped || rules.Unrestricted() || (dir != "" && rules.AllowsTool(valueobject.AccessReadWorkspace)) {
		sections = append(sections, headSection{headWorkspace, workspaceSectionText(dir, dservice.Machine(ctx), driver.Contained(), driver.MachineSystem(), dservice.ExtraFolders(ctx)), nil})
	}
	sections = append(sections, records...)
	if text := mcpInventoryText(ctx, conv); text != "" {
		sections = append(sections, headSection{name: mcpInventoryTool, text: text})
	}
	if text := builtinInventoryText(ctx, conv, driver, d.FusionHasCritic(ctx, conv)); text != "" {
		sections = append(sections, headSection{name: builtinInventoryTool, text: text})
	}
	return sections, failed, nil
}

// headContextRecords renders every admitted system tool-context record as
// a head section: the pinned names first, the rest sorted by record name.
// The skills catalog tool stays out — its own section above already
// carries the catalog — and a record the turn's access rules deny never
// renders.
func headContextRecords(ctx context.Context, driver EnvironmentDriver) ([]headSection, error) {
	skip := map[string]bool{headSkills: true}
	for _, schema := range driver.ToolSchemas() {
		if !restrictedToolAllowed(ctx, schema) {
			skip[schema.Name()] = true
		}
	}
	contexts, err := driver.ToolContexts(ctx, skip)
	if err != nil {
		return nil, err
	}
	records := make(map[string]*ToolContext, len(contexts))
	for i := range contexts {
		if contexts[i].Output != "" {
			records[contexts[i].Name] = &contexts[i]
		}
	}
	var sections []headSection
	emit := func(name string) {
		if r, ok := records[name]; ok {
			sections = append(sections, headSection{name: name, text: r.Output, record: r})
			delete(records, name)
		}
	}
	for _, name := range contextSectionPinned {
		emit(name)
	}
	rest := make([]string, 0, len(records))
	for name := range records {
		rest = append(rest, name)
	}
	slices.Sort(rest)
	for _, name := range rest {
		emit(name)
	}
	return sections, nil
}

// headSkillsSection renders the skills catalog as the compact lines the
// skills tool reports, or "" when the section does not apply to this
// view — no store wired, the turn's access denies the catalog tool, or a
// confined turn with no workspace root. A catalog that cannot be listed
// is not an absent section: it is reported in failed so the announced
// baseline survives the transient error.
func (d Deps) headSkillsSection(ctx context.Context, driver EnvironmentDriver) (headSection, map[string]bool, error) {
	catalog := driver.Skills()
	if catalog == nil || !headSkillsVisible(ctx, driver) {
		return headSection{}, nil, nil
	}
	listed, err := catalog.List(ctx, dservice.WorkspaceDir(ctx))
	if err != nil {
		return headSection{}, map[string]bool{headSkills: true}, nil
	}
	return headSection{headSkills, skill.RenderCatalog(listed), nil}, nil, nil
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
// included. It names the workspace OS when known. A room on another machine
// also sees which shell its commands use there and what stays on the owner's
// computer, out of its reach. The SSH system is "" until a connection learns it.
func workspaceSectionText(dir, machine string, container bool, system string, extra []string) string {
	shown := dir
	if shown == "" {
		shown = "(unset)"
	}
	if len(extra) > 0 {
		shown += "; also reachable by absolute path: " + strings.Join(extra, ", ")
	}
	if container {
		runs := "It is a Linux container: commands run in /bin/sh."
		if system != "" {
			runs = "It is a Linux container (" + system + "): commands run in /bin/sh."
		}
		return "workspace changed to " + shown + " in the container " + strconv.Quote(machine) + ".\nFile tools and exec work inside it, and ~ is its user's home. " + runs + " Installing programs with its package manager is fine. Files in the workspace folder are kept; anything else is gone if the container is made again, so note in the workspace what was installed. The container has no access to the owner's computer: no files, no browser, no MCP servers, no Git credentials, no Docker. Cloning a public repository over https works. A server started here is reached by the owner only after they open its port in Settings → Docker machines. Files NusaShell saves for this thread (the owner's attachments, generated media, the full output of a long command) stay on the owner's computer: the file tools read them at the paths they are given with, read-only, and exec does not see them. Threads spawned from here work in this container too."
	}
	if machine != "" {
		shell := "The remote OS and command shell are not known yet; confirm them before using platform-specific commands."
		switch {
		case strings.HasPrefix(system, "Windows"):
			shell = "It runs " + system + ": commands run in cmd.exe, not a POSIX shell, and paths look like C:\\Users\\name."
		case system != "":
			shell = "It runs " + system + ": commands run in /bin/sh."
		}
		return "workspace changed to " + shown + " on the SSH machine " + strconv.Quote(machine) + ".\nFile tools and exec work on that machine, and ~ is the account's home there. " + shell + " NusaShell itself, memory, the browser, and MCP servers run on the owner's computer, not on that machine. This workspace's own skills, in .agents/skills, are on that machine; every other skill is on the owner's computer, and read_skill reads its text from there. Files NusaShell saves for this thread (the owner's attachments, generated media, the full output of a long command) stay on the owner's computer: the file tools read them at the paths they are given with, read-only, and exec does not see them. No other file, project, or repository on the owner's computer is within reach of the file tools or exec; work that needs one belongs in a thread on that computer, which conversation_spawn opens."
	}
	text := "workspace changed to " + shown
	if system != "" {
		text += "\nWorkspace OS: " + system + "."
	}
	return text
}

// changeBody answers the block body one section contributes at a step
// boundary and whether it changed at all. announced reports whether a
// baseline exists; prior is its text. The skills catalog diffs line by
// line on what the render carries, so a field the model never reads
// cannot produce a notice; a Delta-declaring record diffs through its
// own notice; every other record compares Dedup-normalized; plain
// sections compare verbatim. A skip leaves the announced baseline where
// it stands.
func (s headSection) changeBody(prior string, announced bool) (string, bool) {
	if !announced {
		return s.text, true
	}
	switch {
	case s.name == headSkills:
		notice, changed, comparable := skill.CatalogDelta(prior, s.text)
		if !comparable {
			return s.text, true
		}
		if !changed {
			return "", false
		}
		return notice, true
	case s.record != nil && s.record.Delta != nil:
		notice, changed, comparable := s.record.Delta(prior, s.record.Output)
		if !comparable {
			return s.text, true
		}
		if !changed {
			return "", false
		}
		return notice, true
	case s.record != nil:
		dedup := s.record.Dedup
		if dedup == nil {
			dedup = func(text string) string { return text }
		}
		if dedup(prior) == dedup(s.text) {
			return "", false
		}
		return s.text, true
	default:
		if prior == s.text {
			return "", false
		}
		return s.text, true
	}
}

// sectionRank orders section names the way the head does — the fixed
// sections, the pinned context records, every other record name, then
// the two computed inventories — so removal blocks land in head order.
func sectionRank(name string) int {
	switch name {
	case headModel:
		return 0
	case headBrowserWork:
		return 1
	case headPersona:
		return 2
	case headSides:
		return 3
	case headProject:
		return 4
	case headSkills:
		return 5
	case headLearned:
		return 6
	case headWorkspace:
		return 7
	case mcpInventoryTool:
		return 12
	case builtinInventoryTool:
		return 13
	}
	for i, pinned := range contextSectionPinned {
		if name == pinned {
			return 8 + i
		}
	}
	return 11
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

// headBlock renders one section inside the prompt. The model notes carry
// their own heading. The persona joins bare
// — the same slot ConversationPrompt gave it — and the project block
// carries its own framing; the catalog and the binding keep their
// headings, and every other standing section announces itself as a named
// context block so the model can tell it from prose.
func headBlock(s headSection) string {
	switch s.name {
	case headModel, headPersona, headSides, headProject, headLearned:
		return s.text
	case headSkills:
		return "# Skills\n\n" + s.text
	case headWorkspace:
		return "# Workspace\n\n" + s.text
	default:
		return "# Context: " + s.name + "\n\n" + s.text
	}
}
