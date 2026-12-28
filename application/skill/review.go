package skill

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// The review pass's result words — the state row's last_result and the log
// line's result share them, and the Skills page renders them as sent.
const (
	reviewResultApplied     = "applied"
	reviewResultNone        = "none"
	reviewResultRejected    = "rejected"
	reviewResultUnavailable = "unavailable"
)

// reviewHistoryWindow bounds the messages one trigger reads for the
// iteration count and the pass's evidence. Activity older than the window
// still ages the cadence only by what the window can see — the pass's whole
// memory is the tail it was given.
const reviewHistoryWindow = 400

// reviewEvidenceCapBytes bounds the evidence section of the brief — the
// same order as the candidate digest's cap, since it is the same kind of
// content: the owner's work, paid for once per pass.
const reviewEvidenceCapBytes = 24_000

// handoffClip bounds one fusion evidence item — a lead's brief to its
// sidekick or the sidekick's settlement report — wider than textClip
// because the brief's decomposition decisions are the knowledge the pass
// exists to learn.
const handoffClip = 4000

// reviewInFlightTTL is the cross-restart one-pass guard's lifetime: longer
// than a pass can run, short enough that a crashed pass frees its scope for
// the next trigger.
const reviewInFlightTTL = 20 * time.Minute

// reviewSendTimeout bounds one pass's room turn. A pass that outlives it is
// cancelled; the state still records the outcome as unavailable.
const reviewSendTimeout = 10 * time.Minute

// ReviewLaunch is one pass's room turn as the composition root sends it.
// ConvID names the room the pass minted for this pass — every pass opens
// its own, so Title, Project, Workspace, and ReviewOf always apply: the
// room is fresh by construction and carries no earlier pass as context.
// The launcher owns the transport — application/skill never sees the send
// options.
type ReviewLaunch struct {
	ConvID     string
	ReviewOf   string
	ProviderID string
	ModelID    string
	Message    string
	Title      string
	LabelBase  string // the room's role label: "skill-review-<scope>", "skill-triage"
	Project    string
	Workspace  string
}

// ReviewLauncher runs the pass's turn and answers the room it landed in.
type ReviewLauncher func(ctx context.Context, req ReviewLaunch) (roomID string, err error)

// ReviewDeps are the ports the review pass sequences through. Launch,
// Resolve, State, Convs, Projects, Mode, Catalog, Ownership, and Budget are
// required; Calls, Instructions, Cadence, and Log degrade to zero values — a
// nil Cadence or Mode disables the pass. Catalog, Ownership, and Budget read
// the learned library a pass would change: a library that can take no change
// starts no room.
// Mode is read live on every trigger: only "suggest" lets a finished turn
// count toward a pass, and a nil or unreadable mode fails closed.
type ReviewDeps struct {
	Convs    drepo.Conversation
	Projects drepo.Project
	State    drepo.SkillReviewStates
	// Mode answers skills.improvement as the settings file holds it now.
	// The trigger returns before any read or count unless it is "suggest",
	// so a mode switched off mid-run stops the next turn, not just the next
	// boot.
	Mode func() string
	// Calls is the telemetry store the log line's token sums read; nil logs zeros.
	Calls drepo.ModelCalls
	// Verdict answers a model row's capability bucket from the leaderboard
	// cache — the #166 data layer, owner overrides included. Nil or a
	// failed read leaves every segment's bucket "unknown"; the pass never
	// guesses a tier and never fails on it.
	Verdict func(ctx context.Context, providerID, modelID string, effort enum.Effort) (valueobject.Verdict, error)
	// Fallback is the workspace a review room takes when neither its project
	// nor its source room names one.
	Fallback string
	Launch   ReviewLauncher
	// Passes is the registry skill_manage reads for the pass's bound
	// source-window facts; nil leaves a pass's manage calls uncitable.
	Passes *ReviewPasses
	// Catalog and Ownership are the reads the learned library is judged by,
	// and Budget the learned-skill byte budget, read live like Cadence.
	Catalog   drepo.Skills
	Ownership drepo.SkillOwnership
	Budget    func() int
	// Resolve answers the provider and model the review room binds: the
	// configured review model, or the utility model when unset. An error —
	// an agent role the tool surface cannot serve — ends the pass as
	// unavailable with the reason recorded.
	Resolve func(ctx context.Context) (providerID, modelID string, err error)
	// Instructions is the review brief's instruction asset, rendered with
	// {{scope}}, {{iterations}}, and {{evidence}}.
	Instructions string
	// TriageInstructions is the triage brief's instruction asset, rendered
	// with {{library}}, {{target}}, and {{index}}; empty disables the
	// triage pass.
	TriageInstructions string
	// Cadence answers how many tool iterations pass between reviews, read
	// live so a Settings change reaches the next trigger. <= 0 disables
	// the pass. The pass's compaction threshold is not here: it binds per
	// room through the turn jobs' TurnLimits resolver, the same mechanism
	// as the tool allowlist — the step cap is the shared
	// conversation.max_turn_steps every turn runs under.
	Cadence func() int
	Now     func() time.Time
	Log     *slog.Logger
	// Test seams; zero values take the package defaults.
	HistoryWindow int
	EvidenceCap   int
	SendTimeout   time.Duration
	InFlightTTL   time.Duration
}

func (d ReviewDeps) now() time.Time {
	if d.Now != nil {
		return d.Now()
	}
	return time.Now()
}

func (d ReviewDeps) log() *slog.Logger {
	if d.Log != nil {
		return d.Log
	}
	return slog.Default()
}

func (d ReviewDeps) historyWindow() int {
	if d.HistoryWindow > 0 {
		return d.HistoryWindow
	}
	return reviewHistoryWindow
}

func (d ReviewDeps) evidenceCap() int {
	if d.EvidenceCap > 0 {
		return d.EvidenceCap
	}
	return reviewEvidenceCapBytes
}

func (d ReviewDeps) sendTimeout() time.Duration {
	if d.SendTimeout > 0 {
		return d.SendTimeout
	}
	return reviewSendTimeout
}

func (d ReviewDeps) inFlightTTL() time.Duration {
	if d.InFlightTTL > 0 {
		return d.InFlightTTL
	}
	return reviewInFlightTTL
}

// cadence reads the knob; a nil Cadence disables the pass.
func (d ReviewDeps) cadence() int {
	if d.Cadence == nil {
		return 0
	}
	return d.Cadence()
}

// ReviewTrigger is the finished-turn hook's entry: the live mode gates
// first — only suggest counts a turn — then the usual gates apply: a
// conversational room, a finished eligible web turn. Under cadence it
// stops; at cadence it claims the scope's one in-flight slot and runs the
// pass beside the hook. A review room's own turns never reach the count:
// the room carries its review mark, and the trigger refuses it outright.
// Counting is per room — one room's finish writes only its own counter, so
// rooms in one project cannot overwrite each other's progress.
func ReviewTrigger(ctx context.Context, deps ReviewDeps, convID string, origin valueobject.TurnOrigin) {
	// The mode check precedes everything, above all AddRoomIterations:
	// turns finished while the loop is off must not accrue a backlog that
	// fires as one huge pass the moment suggest is switched back on.
	if deps.Mode == nil || deps.Mode() != "suggest" {
		return
	}
	cadence := deps.cadence()
	if cadence <= 0 || deps.State == nil || deps.Convs == nil || deps.Launch == nil || deps.Resolve == nil {
		return
	}
	conv, err := deps.Convs.Load(ctx, convID)
	if err != nil || conv == nil || !conv.Runtime().IsConversational() {
		return
	}
	// A room marked as a review room ran a pass, not owner work: its own
	// turns — event origin or not — never feed the cadence.
	if conv.ReviewOf() != "" {
		return
	}
	// A sandboxed room's turns read untrusted input under confinement
	// (#395): they never feed the cadence and never become a pass's
	// evidence.
	if conv.Sandboxed() {
		return
	}
	// A room in a local-models-only project never feeds the pass: what a
	// review proposes is visible to every thread, so the room's content
	// may not leave the rule (ADR-0021 point 5). An unreadable project
	// skips the room the same way — a missed pass is cheap, a leak is not.
	if conv.ProjectID() != "" {
		if deps.Projects == nil {
			deps.log().Warn("skill_review_project", "conv", convID, "err", "project store unavailable")
			return
		}
		p, err := deps.Projects.Get(ctx, conv.ProjectID())
		switch {
		case err == nil && p.LocalModelsOnly():
			return
		case err != nil && apperror.As(err).StatusCode() != apperror.StatusNotFound:
			deps.log().Warn("skill_review_project", "conv", convID, "err", err)
			return
		}
	}
	w, ok := TurnWindow(conv.Messages())
	if !ok || !TurnEligible(w, origin) {
		return
	}
	scope, label := reviewScopeOf(ctx, conv, deps.Projects)
	now := deps.now()
	st, _, err := deps.State.Get(ctx, scope)
	if err != nil {
		deps.log().Warn("skill_review_state", "scope", scope, "err", err)
		return
	}
	st.Scope, st.Label = scope, label
	// The room's own mark bounds both reads: the count adds only this
	// turn's calls to its counter, and the pass's evidence is the room's
	// turns since the mark its last reviewed pass left. The count lands
	// before the in-flight check: a finish during another room's pass still
	// accrues, and the claim alone decides whether a pass may start.
	room, _, err := deps.State.RoomIterations(ctx, scope, convID)
	if err != nil {
		deps.log().Warn("skill_review_state", "scope", scope, "err", err)
		return
	}
	hist, err := deps.Convs.LoadAt(ctx, convID, -deps.historyWindow(), 0)
	if err != nil {
		deps.log().Warn("skill_review_history", "conv", convID, "err", err)
		return
	}
	var since []entity.Message
	for _, m := range hist {
		if m.CreatedAt().After(room.LastReviewedAt) {
			since = append(since, m)
		}
	}
	total, err := deps.State.AddRoomIterations(ctx, scope, convID, reviewIterations(w.Msgs))
	if err != nil {
		deps.log().Warn("skill_review_state", "scope", scope, "err", err)
		return
	}
	if total < cadence {
		return
	}
	// A due review first asks whether the learned library needs room more:
	// a full library's triage pass takes the place of this one review, on
	// its own at-most-daily cadence, and the room's count stays for its
	// next finished turn.
	if tst, ok := deps.triageDue(ctx, now); ok {
		go deps.triagePass(tst, now)
		return
	}
	if st.InFlightUntil.After(now) {
		return
	}
	won, err := deps.State.ClaimInFlight(ctx, scope, now, now.Add(deps.inFlightTTL()))
	if err != nil {
		deps.log().Warn("skill_review_state", "scope", scope, "err", err)
		return
	}
	if !won {
		return
	}
	st.InFlightUntil = now.Add(deps.inFlightTTL())
	if err := deps.State.Save(ctx, st); err != nil {
		deps.log().Warn("skill_review_state", "scope", scope, "err", err)
	}
	src := conv
	go deps.reviewPass(st, src, since, room.LastReviewedAt, now)
}

// reviewScopeOf names the cadence row a finished turn feeds: the room's
// project when it has one — the review room is per project — else the room
// itself. The label is what the Skills page shows.
func reviewScopeOf(ctx context.Context, conv *aggregate.Conversation, projects drepo.Project) (scope, label string) {
	if conv.ProjectID() != "" {
		scope = conv.ProjectID()
		if projects != nil {
			if p, err := projects.Get(ctx, scope); err == nil {
				return scope, p.Name()
			}
		}
		return scope, scope
	}
	label = strings.TrimSpace(conv.Title())
	if label == "" {
		label = "workspace"
	}
	return "conv:" + conv.ID(), label
}

// reviewIterations counts the tool calls in the window — the unit the
// cadence charges. Context announcements are harness reminder lines and
// carry no calls.
func reviewIterations(msgs []entity.Message) int {
	n := 0
	for _, m := range msgs {
		for range m.ToolCalls() {
			n++
		}
	}
	return n
}

// reviewPass runs one claimed pass: resolve the model, open the pass's own
// fresh room, send the brief as an event-origin turn, then read the room's
// own record for what the agent did and record the outcome. windowStart is
// the mark the evidence was cut at — the actor attribution reads the same
// span of model_calls. triggerAt is
// the claim's timestamp — the evidence window closed there, so messages the
// owner wrote while the pass ran belong to the next count. The pass reviews
// the triggering room's window, so its finish resets only that room's
// counter and advances only that room's mark.
func (deps ReviewDeps) reviewPass(st drepo.SkillReviewState, src *aggregate.Conversation, since []entity.Message, windowStart, triggerAt time.Time) {
	ctx, cancel := context.WithTimeout(context.Background(), deps.sendTimeout())
	defer cancel()
	sourceRoom := ""
	if src != nil {
		sourceRoom = src.ID()
	}
	finish := func(roomID, result, reason, changeID string, calls, in, out int) {
		deps.recordPass(st, sourceRoom, triggerAt, roomID, result, reason, changeID, calls, in, out)
	}

	workspace := reviewWorkspace(ctx, st, src, deps.Projects, deps.Fallback)
	frozen, used, budget, err := deps.learnedFrozen(ctx, workspace)
	if err != nil {
		finish(st.RoomID, reviewResultUnavailable, err.Error()+" (no turn ran)", "", 0, 0, 0)
		return
	}
	if frozen != "" {
		// Every change the pass could make is refused by the budget, so no
		// room is opened and no turn is spent.
		finish(st.RoomID, reviewResultUnavailable, frozen+" (no turn ran)", "", 0, 0, 0)
		return
	}
	launch := ReviewLaunch{
		ReviewOf:  st.Scope,
		Message:   deps.brief(ctx, st, src, since, windowStart, libraryLine(used, budget)),
		Title:     "Skill review — " + st.Label + " · " + triggerAt.Format("2 Jan 15:04"),
		LabelBase: valueobject.RoleLabel("skill-review", st.Label),
		Workspace: workspace,
	}
	if st.Scope != "" && !strings.HasPrefix(st.Scope, "conv:") {
		launch.Project = st.Scope
	}
	deps.runPass(ctx, st, sourceRoom, triggerAt, launch, passFacts(since))
}

// recordPass writes one pass's outcome on its state row: the result word,
// the reason a refusal or a failed pass carries, the change it applied,
// what the room spent, and — for a room-scoped pass only — the source
// room's mark so its next window starts here. A pass on the library scope
// has no source room, so nothing is marked.
func (deps ReviewDeps) recordPass(st drepo.SkillReviewState, sourceRoom string, triggerAt time.Time, roomID, result, reason, changeID string, calls, in, out int) {
	st.LastPassAt = triggerAt
	st.LastResult = result
	st.LastReason = reason
	st.LastChangeID = changeID
	st.LastCalls = calls
	st.LastInput = in
	st.LastOutput = out
	st.InFlightUntil = time.Time{}
	if err := deps.State.Save(context.Background(), st); err != nil {
		deps.log().Warn("skill_review_state", "scope", st.Scope, "err", err)
	}
	if sourceRoom != "" {
		if err := deps.State.ReviewedRoom(context.Background(), st.Scope, sourceRoom, triggerAt); err != nil {
			deps.log().Warn("skill_review_state", "scope", st.Scope, "err", err)
		}
	}
	deps.log().Info("skill_review", "conv", roomID, "calls", calls, "in", in, "out", out, "result", result)
}

// runPass is the part every skill pass shares: resolve the model, open the
// pass's own fresh room, bind the facts its citations prove against, send
// the brief as an event-origin turn, then read the room's own record for
// what the agent did and record the outcome on the state row. launch
// carries what differs between a review and a triage pass — the review
// mark, title, workspace, project, and brief; ConvID, ProviderID, and
// ModelID are filled here. facts is what the room's skill_manage calls may
// cite: the source window for a review, nothing for a triage.
func (deps ReviewDeps) runPass(ctx context.Context, st drepo.SkillReviewState, sourceRoom string, triggerAt time.Time, launch ReviewLaunch, facts Facts) {
	finish := func(roomID, result, reason, changeID string, calls, in, out int) {
		deps.recordPass(st, sourceRoom, triggerAt, roomID, result, reason, changeID, calls, in, out)
	}
	prov, model, err := deps.Resolve(ctx)
	if err != nil {
		finish(st.RoomID, reviewResultUnavailable, err.Error()+" (no turn ran)", "", 0, 0, 0)
		return
	}
	// Every pass opens its own room: no pass carries an earlier pass's
	// transcript as context. The id is minted and stored before the first
	// turn runs, not learned from the launch afterwards — the room's
	// reviewOf mark, the tool allowlist, and the turn limits all resolve
	// through the room itself on that first turn, and the state row names
	// the room the Skills page and Telemetry link to.
	room, err := aggregate.NewConversation("") // mints c_<base32>
	if err != nil {
		finish("", reviewResultUnavailable, err.Error()+" (no turn ran)", "", 0, 0, 0)
		return
	}
	st.RoomID = room.ID()
	if err := deps.State.Save(ctx, st); err != nil {
		// The row is the pass's record and the Skills page's link to it;
		// a pass it cannot name would run and spend unrecorded, so it
		// stops before the send.
		finish(st.RoomID, reviewResultUnavailable, "the review room's binding could not be stored: "+err.Error()+" (no turn ran)", "", 0, 0, 0)
		return
	}
	deps.Passes.bind(st.RoomID, facts)
	defer deps.Passes.release(st.RoomID)
	req := launch
	req.ConvID = st.RoomID
	req.ProviderID = prov
	req.ModelID = model
	roomID, err := deps.Launch(ctx, req)
	if err != nil {
		// The turn ran and may have spent real calls before it failed: report
		// what the room actually used, not zeros. A zero here would read as
		// "spent nothing" when the truth is "spent and then failed".
		calls, in, out, uerr := deps.passUsage(ctx, st.RoomID, triggerAt)
		reason := err.Error()
		if uerr != nil {
			reason += " (usage could not be read: " + uerr.Error() + ")"
		}
		finish(st.RoomID, reviewResultUnavailable, reason, "", calls, in, out)
		return
	}
	if roomID != "" {
		st.RoomID = roomID
	}
	// The pass's own record: every model call the review room made since the
	// trigger, and what its skill_manage calls answered. A room whose record
	// cannot be read is an unavailable pass — "none" would claim the agent
	// did nothing when the truth is the pass cannot say.
	var applied, refused int
	var changeID, refusal string
	calls, in, out := 0, 0, 0
	if roomID != "" {
		msgs, lerr := deps.Convs.LoadAt(ctx, roomID, -deps.historyWindow(), 0)
		if lerr != nil {
			// The record is unreadable, but the telemetry still knows what the
			// room spent — a pass that ran must not report zeros, and the
			// reason must say which read failed.
			calls, in, out, uerr := deps.passUsage(ctx, roomID, triggerAt)
			reason := "the review room's record could not be read: " + lerr.Error()
			if uerr != nil {
				reason += " (usage could not be read: " + uerr.Error() + ")"
			}
			finish(roomID, reviewResultUnavailable, reason, "", calls, in, out)
			return
		}
		for _, m := range msgs {
			if m.CreatedAt().Before(triggerAt) {
				continue
			}
			for _, tc := range m.ToolCalls() {
				calls++
				if tc.Name() != "skill_manage" {
					continue
				}
				out := tc.Output()
				switch {
				case strings.Contains(out, "skill change applied"):
					applied++
					if id := reviewChangeID(out); id != "" {
						changeID = id
					}
				case strings.Contains(out, "skill change refused"):
					refused++
					if refusal == "" {
						refusal = reviewRefusal(out)
					}
				}
			}
		}
		// The telemetry is the spend: one row per model call the room made
		// in the pass window. It replaces the record's tool-call count when
		// it has rows — a call that ended without a tool is still money.
		if used, uin, uout, uerr := deps.passUsage(ctx, roomID, triggerAt); uerr == nil && used > 0 {
			calls, in, out = used, uin, uout
		}
	}
	if applied > 0 {
		finish(roomID, reviewResultApplied, "", changeID, calls, in, out)
		return
	}
	if refused > 0 {
		finish(roomID, reviewResultRejected, refusal, "", calls, in, out)
		return
	}
	finish(roomID, reviewResultNone, "", "", calls, in, out)
}

// passUsage answers what the pass's room spent since the trigger: the model
// calls the telemetry holds for that room and window, with their token sums.
// A pass that never started a turn answers zero; a read that fails says so,
// because a zero must mean "spent nothing", never "did not look".
func (deps ReviewDeps) passUsage(ctx context.Context, roomID string, triggerAt time.Time) (calls, in, out int, err error) {
	if roomID == "" || deps.Calls == nil {
		return 0, 0, 0, nil
	}
	rows, err := deps.Calls.List(ctx, drepo.ModelCallQuery{
		From:   triggerAt,
		Limit:  200,
		Filter: drepo.ModelCallFilter{ConversationID: roomID},
	})
	if err != nil {
		return 0, 0, 0, err
	}
	for _, c := range rows {
		in += c.Input + c.CacheRead + c.CacheWrite
		out += c.Output
	}
	return len(rows), in, out, nil
}

// reviewWorkspace is the folder the review room binds: the project's primary
// folder for a project scope, the source room's own workspace otherwise,
// the composition fallback last.
func reviewWorkspace(ctx context.Context, st drepo.SkillReviewState, src *aggregate.Conversation, projects drepo.Project, fallback string) string {
	if !strings.HasPrefix(st.Scope, "conv:") && projects != nil {
		if p, err := projects.Get(ctx, st.Scope); err == nil && len(p.Folders()) > 0 {
			return p.Primary()
		}
	}
	if src != nil {
		if dir := strings.TrimSpace(src.HostWorkspace()); dir != "" {
			return dir
		}
	}
	return fallback
}

// libraryLine is the brief's {{library}} section: what the learned library
// holds against its budget. While a new skill still fits it is one line;
// once it cannot, the line says how much room is left and what the pass may
// still do — patch what fits, and name the uncovered class instead of
// spending a change that would be refused.
func libraryLine(used, budget int) string {
	if aggregate.LearnedLibraryHasRoom(used, budget) {
		return fmt.Sprintf("The learned skills use %d of %d bytes (names and descriptions together).", used, budget)
	}
	left := budget - used
	if left < 0 {
		left = 0
	}
	return fmt.Sprintf("The learned skills use %d of %d bytes (names and descriptions together), so only %d bytes are left for a new skill's name and description. A `create` that needs more is refused, and so is every `skill_nominate`. A `patch` that does not lengthen a description still passes. When the evidence teaches a class no skill covers and it does not fit, name that class in your reply and make no change.", used, budget, left)
}

// brief renders the pass's one user message: the instruction asset with the
// scope, the counted iterations, the actor attribution of the window, the
// library's room, and the evidence digest of the source room's work since
// the last pass.
func (deps ReviewDeps) brief(ctx context.Context, st drepo.SkillReviewState, src *aggregate.Conversation, since []entity.Message, windowStart time.Time, library string) string {
	text := deps.Instructions
	if text == "" {
		text = "Review the evidence and decide whether it teaches a skill. Write only through skill_manage."
	}
	actors := deps.reviewActors(ctx, src, windowStart)
	var srcSegs []reviewActor
	for _, a := range actors {
		if a.RoomID == src.ID() {
			srcSegs = append(srcSegs, a)
		}
	}
	return strings.NewReplacer(
		"{{scope}}", st.Label,
		"{{iterations}}", fmt.Sprint(reviewIterations(since)),
		"{{actors}}", reviewActorsText(actors),
		"{{library}}", library,
		"{{evidence}}", reviewDigest(since, srcSegs, deps.evidenceCap()),
	).Replace(text)
}

// reviewActor is one contiguous run of model calls by one actor inside the
// review window — a room's model change starts a new segment. RoomID names
// the room the calls belong to; for a fusion lead's pass the sidekick room
// contributes segments of its own, labelled by role, because the
// settlement reports in the evidence are its words even though its detailed
// work stays in its own thread.
type reviewActor struct {
	RoomID    string
	RoomLabel string
	Runtime   enum.Runtime
	RuntimeID string // provider id or agent id
	Model     string
	Agent     bool // an agent runtime's model is unknown to the harness
	Effort    enum.Effort
	Role      string // "", "lead", "sidekick"
	Bucket    string
	From, To  time.Time
}

// label is the actor's one-line identity: the model or agent, its tier
// bucket, and its fusion role when it has one. An unattributed model says
// so rather than guessing.
func (a reviewActor) label() string {
	var who string
	switch {
	case a.Agent:
		who = "agent " + a.RuntimeID + " (model unknown to harness)"
	case a.RuntimeID == "" && a.Model == "":
		who = "model unknown"
	case a.Model == "":
		who = a.RuntimeID + " (model unknown)"
	default:
		who = a.RuntimeID + "/" + a.Model
	}
	s := who + " · tier " + a.Bucket
	if a.Role != "" {
		s += " · " + a.Role
	}
	return s
}

// reviewRole names the room's place in a fusion pairing; "" for an ordinary
// room.
func reviewRole(c *aggregate.Conversation) string {
	switch {
	case c.FusionID() != "":
		return "lead"
	case c.SidekickOf() != "":
		return "sidekick"
	}
	return ""
}

// reviewActors attributes the window's work: the source room's model_calls
// segmented at each model change, the sidekick room's when the source leads
// a fusion, and — when the telemetry holds no rows — the room's own binding
// as the honest fallback. Tier buckets come only from deps.Verdict; a nil
// port, a failed read, or an agent runtime all answer "unknown".
func (deps ReviewDeps) reviewActors(ctx context.Context, src *aggregate.Conversation, windowStart time.Time) []reviewActor {
	if src == nil {
		return nil
	}
	var out []reviewActor
	out = append(out, deps.roomActors(ctx, src.ID(), roomLabel(src), reviewRole(src), src.Effort(), src.AgentID(), src.ProviderID(), src.ModelID(), windowStart)...)
	if src.FusionID() != "" && deps.Convs != nil {
		if info, ok, err := deps.Convs.Sidekick(ctx, src.ID()); err == nil && ok {
			effort, _ := enum.ParseEffort(info.Effort)
			label := strings.TrimSpace(info.Title)
			if label == "" {
				label = info.ID
			}
			out = append(out, deps.roomActors(ctx, info.ID, label, "sidekick", effort, info.AgentID, info.ProviderID, info.ModelID, windowStart)...)
		}
	}
	return out
}

// roomLabel is the room's display name for the actors list — its title, or
// its id when it has none.
func roomLabel(c *aggregate.Conversation) string {
	if t := strings.TrimSpace(c.Title()); t != "" {
		return t
	}
	return c.ID()
}

// roomActors segments one room's model calls over the window. rows are
// read newest-first and reversed; a run of identical (runtime, runtime id,
// model) is one segment. With no rows the room's binding answers for the
// whole window instead — an agent binding stays "model unknown to
// harness", never a guess.
func (deps ReviewDeps) roomActors(ctx context.Context, roomID, label, role string, effort enum.Effort, agentID, providerID, modelID string, windowStart time.Time) []reviewActor {
	var rows []valueobject.ModelCall
	if deps.Calls != nil {
		got, err := deps.Calls.List(ctx, drepo.ModelCallQuery{
			From:   windowStart,
			Limit:  200,
			Filter: drepo.ModelCallFilter{ConversationID: roomID},
		})
		if err != nil {
			deps.log().Warn("skill_review_actors", "conv", roomID, "err", err)
		} else {
			rows = got
		}
	}
	if len(rows) == 0 {
		switch {
		case agentID != "":
			return []reviewActor{{RoomID: roomID, RoomLabel: label, Runtime: enum.RuntimeAgent, RuntimeID: agentID, Agent: true, Effort: effort, Role: role, Bucket: string(valueobject.TierUnknown)}}
		case providerID != "" || modelID != "":
			return []reviewActor{{RoomID: roomID, RoomLabel: label, Runtime: enum.RuntimeHarness, RuntimeID: providerID, Model: modelID, Effort: effort, Role: role, Bucket: deps.actorBucket(ctx, providerID, modelID, effort)}}
		}
		return []reviewActor{{RoomID: roomID, RoomLabel: label, Role: role, Bucket: string(valueobject.TierUnknown)}}
	}
	// Newest first → oldest first.
	for i, j := 0, len(rows)-1; i < j; i, j = i+1, j-1 {
		rows[i], rows[j] = rows[j], rows[i]
	}
	var out []reviewActor
	for _, c := range rows {
		agent := c.Runtime == enum.RuntimeAgent
		if n := len(out); n > 0 && out[n-1].Runtime == c.Runtime && out[n-1].RuntimeID == c.RuntimeID && out[n-1].Model == c.Model && out[n-1].Agent == agent {
			out[n-1].To = c.At
			continue
		}
		seg := reviewActor{
			RoomID: roomID, RoomLabel: label, Runtime: c.Runtime, RuntimeID: c.RuntimeID,
			Model: c.Model, Agent: agent, Effort: effort, Role: role,
			From: c.At, To: c.At,
		}
		if agent {
			seg.Bucket = string(valueobject.TierUnknown)
		} else {
			seg.Bucket = deps.actorBucket(ctx, c.RuntimeID, c.Model, effort)
		}
		out = append(out, seg)
	}
	return out
}

// actorBucket asks the leaderboard cache for one model row's tier; every
// failure — no port, a cache error, an unmatched model — answers "unknown".
func (deps ReviewDeps) actorBucket(ctx context.Context, providerID, modelID string, effort enum.Effort) string {
	if deps.Verdict == nil || providerID == "" || modelID == "" {
		return string(valueobject.TierUnknown)
	}
	v, err := deps.Verdict(ctx, providerID, modelID, effort)
	if err != nil || v.Tier == "" {
		return string(valueobject.TierUnknown)
	}
	return v.Tier.String()
}

// reviewActorsText renders the {{actors}} section: one line per segment
// with its room, actor, bucket, role, and the span its calls cover. The
// source room's segments come first, then the sidekick's.
func reviewActorsText(actors []reviewActor) string {
	var b strings.Builder
	b.WriteString("The evidence is grouped by who produced it; learn from each segment according to its actor.\n")
	for i, a := range actors {
		fmt.Fprintf(&b, "- segment %d · room %q (%s) · %s", i+1, a.RoomLabel, a.RoomID, a.label())
		if !a.From.IsZero() {
			fmt.Fprintf(&b, " · %s → %s", a.From.Format("01-02 15:04"), a.To.Format("01-02 15:04"))
		}
		b.WriteString("\n")
	}
	return b.String()
}

// Drop ranks: a fusion handoff item outlives ordinary evidence, an owner
// line outlives both, and a segment header is structure — it is the last
// thing the cap takes.
const (
	dropNormal = iota
	dropHandoff
	dropOwner
	dropHeader
)

// fusionEvidenceTools are the lead's sidekick calls whose input is the
// brief it wrote and whose output carries the sidekick's settlement
// report — the fusion knowledge the pass exists to learn.
var fusionEvidenceTools = map[string]bool{
	"sidekick":      true,
	"sidekick_wait": true,
}

// reviewDigest renders the evidence window as the candidate digest renders
// a turn — owner lines with their ids, model text clipped, each call with
// its id, outcome, input, and output — because a `call` citation may only
// name a call the model actually saw. segs are the source room's actor
// segments: a `--- actor ---` header marks each change ahead of the first
// item that actor produced, so a line's author is never ambiguous. Fusion
// handoff items — the lead's brief and the sidekick's report — clip wider
// and drop later than ordinary evidence. Under the cap the lowest-ranked
// oldest items drop first; the digest says what was dropped.
func reviewDigest(msgs []entity.Message, segs []reviewActor, capBytes int) string {
	type item struct {
		rank int
		call bool
		text string
	}
	var items []item
	size := 0
	add := func(rank int, call bool, text string) {
		items = append(items, item{rank: rank, call: call, text: text})
		size += len(text)
	}
	lastSeg := -1
	// header emits the segment marker once per actor change, ahead of the
	// first item that actor produced — owner lines, handoff briefs, and
	// system text carry their own labels and never open a segment.
	header := func(seg int) {
		if seg < 0 || seg == lastSeg {
			return
		}
		lastSeg = seg
		add(dropHeader, false, fmt.Sprintf("--- %s ---\n", segs[seg].label()))
	}
	for _, m := range msgs {
		seg := -1
		if m.Role() == enum.RoleAssistant && !m.Handoff().Set() {
			seg = segmentOf(m, segs)
		}
		if m.Handoff().Set() {
			add(dropHandoff, false, fmt.Sprintf("handoff brief (lead) #%s: %s\n", m.ID(), maskClip(m.Content(), handoffClip)))
			continue
		}
		if m.Editable() {
			add(dropOwner, false, fmt.Sprintf("owner #%s: %s\n", m.ID(), clip(m.Content(), ownerClip)))
			continue
		}
		if strings.TrimSpace(m.Content()) != "" {
			var b strings.Builder
			if m.Role() == enum.RoleAssistant {
				header(seg)
				fmt.Fprintf(&b, "assistant: %s\n", clip(m.Content(), textClip))
			} else {
				fmt.Fprintf(&b, "other: %s\n", clip(m.Content(), textClip))
			}
			add(dropNormal, false, b.String())
		}
		for _, tc := range m.ToolCalls() {
			state := "ok"
			switch {
			case tc.Failed():
				state = "failed"
			case !tc.HasOutput():
				state = "no-output"
			}
			if fusionEvidenceTools[tc.Name()] {
				var b strings.Builder
				fmt.Fprintf(&b, "handoff brief (lead) #%s %s\n  input: %s\n", tc.ID(), state, maskClip(tc.Input(), handoffClip))
				add(dropHandoff, true, b.String())
				b.Reset()
				fmt.Fprintf(&b, "settlement report (sidekick) #%s %s\n  output: %s\n", tc.ID(), state, maskClip(tc.Output(), handoffClip))
				add(dropHandoff, true, b.String())
				continue
			}
			var b strings.Builder
			header(seg)
			fmt.Fprintf(&b, "tool %s #%s %s\n  input: %s\n  output: %s\n",
				tc.Name(), tc.ID(), state, maskClip(tc.Input(), callClip), maskClip(tc.Output(), callClip))
			add(dropNormal, true, b.String())
		}
	}
	droppedCalls, droppedLines := 0, 0
	for size > capBytes && len(items) > 0 {
		// Drop the oldest item of the lowest surviving rank: ordinary
		// evidence first, then fusion handoffs, then owner lines, and the
		// segment headers last — the note keeps the loss honest.
		rank := dropHeader + 1
		for _, it := range items {
			if it.rank < rank {
				rank = it.rank
			}
		}
		idx := -1
		for i, it := range items {
			if it.rank == rank {
				idx = i
				break
			}
		}
		size -= len(items[idx].text)
		if items[idx].call {
			droppedCalls++
		} else {
			droppedLines++
		}
		items = append(items[:idx], items[idx+1:]...)
	}
	var b strings.Builder
	if droppedCalls+droppedLines > 0 {
		var parts []string
		if droppedCalls > 0 {
			parts = append(parts, fmt.Sprintf("%d calls", droppedCalls))
		}
		if droppedLines > 0 {
			parts = append(parts, fmt.Sprintf("%d lines", droppedLines))
		}
		fmt.Fprintf(&b, "the oldest %s were dropped for size\n", strings.Join(parts, " and "))
	}
	for _, it := range items {
		b.WriteString(it.text)
	}
	return b.String()
}

// segmentOf answers which actor segment a message belongs to: the latest
// segment whose first call precedes the message's timestamp, the first
// segment for anything earlier — the work that opened the window ran
// under it. -1 when there are no segments.
func segmentOf(m entity.Message, segs []reviewActor) int {
	if len(segs) == 0 {
		return -1
	}
	at := m.CreatedAt()
	idx := 0
	for i := range segs {
		if !segs[i].From.IsZero() && at.Before(segs[i].From) {
			break
		}
		idx = i
	}
	return idx
}

// reviewChangeID pulls the applied change's id out of a manage answer's
// `change:` line; "" when the output does not carry one.
func reviewChangeID(out string) string {
	for line := range strings.SplitSeq(out, "\n") {
		if id, ok := strings.CutPrefix(strings.TrimSpace(line), "change: "); ok {
			return strings.TrimSpace(id)
		}
	}
	return ""
}

// reviewRefusal condenses a refused manage answer to its violation lines —
// the reason the Skills page shows.
func reviewRefusal(out string) string {
	var lines []string
	for line := range strings.SplitSeq(out, "\n") {
		line = strings.TrimSpace(line)
		if after, ok := strings.CutPrefix(line, "-"); ok {
			lines = append(lines, strings.TrimSpace(after))
		}
	}
	text := strings.Join(lines, "; ")
	if len(text) > 400 {
		text = text[:400]
	}
	return text
}
