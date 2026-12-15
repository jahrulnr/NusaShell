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
	go deps.reviewPass(st, src, since, now)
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
// own record for what the agent did and record the outcome. triggerAt is
// the claim's timestamp — the evidence window closed there, so messages the
// owner wrote while the pass ran belong to the next count. The pass reviews
// the triggering room's window, so its finish resets only that room's
// counter and advances only that room's mark.
func (deps ReviewDeps) reviewPass(st drepo.SkillReviewState, src *aggregate.Conversation, since []entity.Message, triggerAt time.Time) {
	ctx, cancel := context.WithTimeout(context.Background(), deps.sendTimeout())
	defer cancel()
	sourceRoom := ""
	if src != nil {
		sourceRoom = src.ID()
	}
	finish := func(roomID, result, reason, changeID string, calls, in, out int) {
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

	workspace := reviewWorkspace(ctx, st, src, deps.Projects, deps.Fallback)
	frozen, err := deps.learnedFrozen(ctx, workspace)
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
	deps.Passes.bind(st.RoomID, passFacts(since))
	defer deps.Passes.release(st.RoomID)
	req := ReviewLaunch{
		ConvID:     st.RoomID,
		ReviewOf:   st.Scope,
		ProviderID: prov,
		ModelID:    model,
		Message:    deps.brief(st, since),
		Title:      "Skill review — " + st.Label + " · " + triggerAt.Format("2 Jan 15:04"),
		Workspace:  workspace,
	}
	if st.Scope != "" && !strings.HasPrefix(st.Scope, "conv:") {
		req.Project = st.Scope
	}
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
		if dir := strings.TrimSpace(src.Workspace()); dir != "" {
			return dir
		}
	}
	return fallback
}

// brief renders the pass's one user message: the instruction asset with the
// scope, the counted iterations, and the evidence digest of the source
// room's work since the last pass.
func (deps ReviewDeps) brief(st drepo.SkillReviewState, since []entity.Message) string {
	text := deps.Instructions
	if text == "" {
		text = "Review the evidence and decide whether it teaches a skill. Write only through skill_manage."
	}
	return strings.NewReplacer(
		"{{scope}}", st.Label,
		"{{iterations}}", fmt.Sprint(reviewIterations(since)),
		"{{evidence}}", reviewDigest(since, deps.evidenceCap()),
	).Replace(text)
}

// reviewDigest renders the evidence window as the candidate digest renders
// a turn — owner lines with their ids, model text clipped, each call with
// its id, outcome, input, and output — because a `call` citation may only
// name a call the model actually saw. The items are per call, not per
// message: one message carrying many calls cannot crowd the rest out
// whole, and one long owner line is clipped rather than allowed to push
// every call past the cap. Under the cap the oldest non-owner items drop
// first, one at a time; owner lines drop only when they alone do not fit,
// and the digest says what was dropped.
func reviewDigest(msgs []entity.Message, capBytes int) string {
	type item struct {
		owner bool
		call  bool
		text  string
	}
	var items []item
	size := 0
	add := func(it item) {
		items = append(items, it)
		size += len(it.text)
	}
	for _, m := range msgs {
		if m.Editable() {
			add(item{owner: true, text: fmt.Sprintf("owner #%s: %s\n", m.ID(), clip(m.Content(), ownerClip))})
			continue
		}
		if strings.TrimSpace(m.Content()) != "" {
			var b strings.Builder
			if m.Role() == enum.RoleAssistant {
				fmt.Fprintf(&b, "assistant: %s\n", clip(m.Content(), textClip))
			} else {
				fmt.Fprintf(&b, "other: %s\n", clip(m.Content(), textClip))
			}
			add(item{text: b.String()})
		}
		for _, tc := range m.ToolCalls() {
			state := "ok"
			switch {
			case tc.Failed():
				state = "failed"
			case !tc.HasOutput():
				state = "no-output"
			}
			var b strings.Builder
			fmt.Fprintf(&b, "tool %s #%s %s\n  input: %s\n  output: %s\n",
				tc.Name(), tc.ID(), state, maskClip(tc.Input(), callClip), maskClip(tc.Output(), callClip))
			add(item{call: true, text: b.String()})
		}
	}
	droppedCalls, droppedLines := 0, 0
	for size > capBytes && len(items) > 0 {
		// Drop the oldest droppable item; when only owner lines remain,
		// the oldest of them goes too — the note keeps the loss honest.
		idx := -1
		for i, it := range items {
			if !it.owner {
				idx = i
				break
			}
		}
		if idx < 0 {
			idx = 0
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

// reviewChangeID pulls the applied change's id out of a manage answer's
// `change:` line; "" when the output does not carry one.
func reviewChangeID(out string) string {
	for _, line := range strings.Split(out, "\n") {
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
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "-") {
			lines = append(lines, strings.TrimSpace(strings.TrimPrefix(line, "-")))
		}
	}
	text := strings.Join(lines, "; ")
	if len(text) > 400 {
		text = text[:400]
	}
	return text
}
