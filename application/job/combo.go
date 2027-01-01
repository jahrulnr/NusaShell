package job

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptrace"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	appcombo "github.com/jahrulnr/nusashell/application/combo"
	applocalmodel "github.com/jahrulnr/nusashell/application/localmodel"
	appprovider "github.com/jahrulnr/nusashell/application/provider"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	coretext "github.com/jahrulnr/nusashell/infrastructure/service/core/text"
)

// Codes of failures that are about one model, not about the turn.
const (
	codeImageLimit  = "image_limit"
	codeNoFirstWord = "first_word_timeout"
)

// comboFirstWord is how long a hosted model may stay silent while another
// member could answer — a variable so a test can prove the limit without
// waiting for it. Reasoning models stream their thinking, so silence this
// long is a server that hangs; a model on this computer may be reading the
// whole prompt on a processor and is not hurried.
var comboFirstWord = 45 * time.Second

// comboTurn is one turn on a model combo (ADR-0028): the walk through the
// members, and the one serving now. A nil comboTurn is a turn on a plain
// runtime, and every method answers for one.
type comboTurn struct {
	d      Deps
	convID string
	walk   *appcombo.Walk
	member appcombo.Member
	// line is the switch line the serving member starts from when the member
	// before it had already done work in this turn.
	line *entity.Message
	// onBind tells the job which runtime serves from now on.
	onBind func(turnExecutor)
}

type comboTurnKey struct{}

func (ct *comboTurn) bound(ctx context.Context) context.Context {
	if ct == nil {
		return ctx
	}
	return context.WithValue(ctx, comboTurnKey{}, ct)
}

func comboTurnFrom(ctx context.Context) *comboTurn {
	ct, _ := ctx.Value(comboTurnKey{}).(*comboTurn)
	return ct
}

// standby reports whether another member can take over from the serving one.
func (ct *comboTurn) standby() bool { return ct != nil && len(ct.walk.Standby()) > 0 }

// localStandby reports whether a member on this computer can take over.
func (ct *comboTurn) localStandby() bool {
	return ct != nil && slices.ContainsFunc(ct.walk.Standby(), func(m appcombo.Member) bool { return m.OnThisMachine })
}

// handover is the line an agent starts from when it takes over in the middle
// of a turn of this room.
func (ct *comboTurn) handover(convID string) (entity.Message, bool) {
	if ct == nil || ct.line == nil || ct.convID != convID {
		return entity.Message{}, false
	}
	return *ct.line, true
}

// comboPlace is what the place a room's turn runs in allows a member. The
// project is passed because a new room joins it after its runtime is bound.
func (d Deps) comboPlace(ctx context.Context, environment enum.Environment, marks valueobject.RoomMarks, projectID string) dservice.ComboPlace {
	place := dservice.ComboPlace{Agents: environment.RunsAgents() && marks.RunsOn(enum.RuntimeAgent)}
	if projectID != "" && d.Projects != nil {
		// A project that cannot be read keeps its content here, as the gate
		// at the model port would (ADR-0021).
		p, err := d.Projects.Get(ctx, projectID)
		place.LocalModelsOnly = err != nil || p.LocalModelsOnly()
	}
	return place
}

// startCombo begins a turn of a room that runs on a combo: it picks the
// starter and binds the room to it. nil means the room runs on its own
// binding. A combo deleted since leaves the room on the member that served
// last, as a deleted fusion leaves its lead.
func (d Deps) startCombo(ctx context.Context, conv *aggregate.Conversation, projectID string, images bool) (*comboTurn, error) {
	if conv.ComboID() == "" || d.Combos == nil {
		return nil, nil
	}
	if projectID == "" {
		projectID = conv.ProjectID()
	}
	need := appcombo.Need{Images: images, Tokens: conv.EstimatedTokens(), Paused: func(b valueobject.RuntimeBinding) bool {
		return agentPaused(b.AgentID(), b.AgentModel(), "")
	}}
	walk, err := d.Combos.Start(ctx, conv.ComboID(), d.comboPlace(ctx, conv.Environment(), conv.Marks(), projectID), need)
	if err != nil {
		if errors.Is(err, appcombo.ErrGone) && !conv.Unbound() {
			if serr := conv.SetCombo(""); serr != nil {
				return nil, serr
			}
			return nil, nil
		}
		if errors.Is(err, appcombo.ErrAllRemoved) && !conv.Unbound() {
			// Every member was removed: this is a room whose model is gone,
			// and the rule for that applies.
			return nil, nil
		}
		return nil, err
	}
	ct := &comboTurn{d: d, convID: conv.ID(), walk: walk}
	if !ct.next(conv) {
		return nil, apperror.New(500, "the combo lost its members while the turn started", nil)
	}
	return ct, nil
}

// next binds the room to the member that serves from now on.
func (ct *comboTurn) next(conv *aggregate.Conversation) bool {
	for {
		m, ok := ct.walk.Next()
		if !ok {
			return false
		}
		ct.member = m
		if err := bindMember(conv, m.Binding()); err != nil {
			ct.walk.Failed(m, enum.ComboAgentPlace)
			continue
		}
		return true
	}
}

// bindMember puts a room on a runtime without asking a catalog: the executor
// answers a missing one.
func bindMember(conv *aggregate.Conversation, b valueobject.RuntimeBinding) error {
	if b.Kind() == enum.RuntimeAgent {
		if err := conv.BindAgent(b.AgentID()); err != nil {
			return RoomMoveError(err, "invalid agent")
		}
		conv.SetModelID(strings.TrimSpace(b.AgentModel()))
		return nil
	}
	conv.UnbindAgent()
	conv.SetProviderID(b.ProviderID())
	conv.SetModelID(b.ModelID())
	return nil
}

// rebind puts a room loaded again during the turn on the serving member.
func (ct *comboTurn) rebind(conv *aggregate.Conversation) error {
	if ct == nil {
		return nil
	}
	return bindMember(conv, ct.member.Binding())
}

// narrow applies what a contact may use once the turn knows who wrote. The
// serving member steps aside when the contact may not use its runtime.
func (ct *comboTurn) narrow(conv *aggregate.Conversation, allowed func(enum.Runtime) bool) error {
	if ct == nil {
		return nil
	}
	ct.walk.Restrict(allowed)
	if allowed(ct.member.Binding().Kind()) {
		return nil
	}
	ct.walk.Failed(ct.member, enum.ComboNotAllowed)
	if !ct.next(conv) {
		return apperror.NewCoded(403, "channel_access", "this contact cannot use the room's runtime or project", nil)
	}
	return nil
}

// open resolves the serving member's route, stepping to the next one while a
// member cannot even be called. It is the whole of a combo's route
// resolution: the Settings role never stands in for a member (ADR-0028).
func (ct *comboTurn) open(ctx context.Context, conv *aggregate.Conversation, driver EnvironmentDriver) (turnExecutor, resolvedRoute, error) {
	for {
		rt, err := ct.route(ctx, conv, driver)
		if err == nil {
			ex, err := executorFor(conv.Runtime())
			if err == nil && ct.onBind != nil {
				ct.onBind(ex)
			}
			return ex, rt, err
		}
		if ctx.Err() != nil {
			return nil, resolvedRoute{}, apperror.New(408, "turn canceled", ctx.Err())
		}
		ct.walk.Failed(ct.member, ct.routeReason(ctx, err))
		if !ct.next(conv) {
			return nil, resolvedRoute{}, ct.walk.Exhausted(err)
		}
	}
}

func (ct *comboTurn) route(ctx context.Context, conv *aggregate.Conversation, driver EnvironmentDriver) (resolvedRoute, error) {
	d := ct.d
	if conv.Runtime() == enum.RuntimeAgent {
		_, err := d.Agents.Load(ctx, conv.AgentID())
		return resolvedRoute{}, err
	}
	prov, model, svc, err := d.resolveProvider(ctx, ct.convID, conv, driver, "", "")
	if err != nil {
		return resolvedRoute{}, err
	}
	if err := d.applySelection(ct.bound(ctx), &model, conv, SendOptions{}); err != nil {
		return resolvedRoute{}, err
	}
	return resolvedRoute{prov: prov, model: model, svc: svc, providerID: prov.ID(), modelID: model.ID()}, nil
}

// routeReason says why a member could not be called at all. Nothing was sent
// yet, so every reason is the member's.
func (ct *comboTurn) routeReason(ctx context.Context, err error) enum.ComboReason {
	if r, ok := comboReason(err); ok {
		return r
	}
	b := ct.member.Binding()
	if b.Kind() == enum.RuntimeAgent {
		if apperror.As(err).StatusCode() == apperror.StatusNotFound {
			return enum.ComboMissingAgent
		}
		return enum.ComboCredential
	}
	switch status, _ := ct.d.missingBinding(ctx, b.ProviderID(), b.ModelID()); status {
	case enum.BindingMissingProvider:
		return enum.ComboMissingProvider
	case enum.BindingMissingModel:
		return enum.ComboMissingModel
	}
	// The record is there and could not be loaded: its key does not resolve.
	return enum.ComboCredential
}

// comboReason reads a failed call: whose fault it was, and false when the
// fault is not the member's — the owner's Stop, a restart, storage, a hook,
// the tool-call limit.
func comboReason(err error) (enum.ComboReason, bool) {
	if err == nil || interruptedTurn(err) {
		return "", false
	}
	ae := apperror.As(err)
	if class, ok := apperror.AgentClass(err); ok {
		switch class {
		case apperror.AgentClassRateLimited:
			return enum.ComboRateLimited, true
		case apperror.AgentClassQuotaExhausted:
			return enum.ComboQuota, true
		case apperror.AgentClassCredential:
			return enum.ComboCredential, true
		}
		return enum.ComboFailed, true
	}
	if errors.Is(err, dservice.ErrAgentModelRefused) {
		return enum.ComboMissingModel, true
	}
	switch code := ae.Code(); {
	case code == "agent_unavailable":
		return enum.ComboMissingAgent, true
	case code == applocalmodel.CodeLocalModelsOnly:
		return enum.ComboNotLocal, true
	case code == appprovider.ErrCodeProviderNeedsSignIn:
		return enum.ComboCredential, true
	case code == coretext.ErrCodeNoAnswer && ae.StatusCode() == http.StatusBadRequest, code == codeImageLimit:
		return enum.ComboRefused, true
	case strings.HasSuffix(code, "_timeout"):
		return enum.ComboTimeout, true
	case code == "offline", strings.HasPrefix(code, "dns_"), strings.HasPrefix(code, "connect_"), strings.HasPrefix(code, "tls_"), strings.HasPrefix(code, "transport_"):
		return enum.ComboUnreachable, true
	}
	status := ae.StatusCode()
	if !ae.IsUpstream() {
		// A local 4xx or 500 is about this turn. The gateway statuses are
		// only ever used here for a provider that did not hold up its end.
		if status >= 502 && status <= 504 {
			return enum.ComboFailed, true
		}
		return "", false
	}
	switch {
	case status == http.StatusPaymentRequired:
		return enum.ComboQuota, true
	case status == http.StatusTooManyRequests:
		if quotaWords(err) {
			return enum.ComboQuota, true
		}
		return enum.ComboRateLimited, true
	case status == http.StatusUnauthorized, status == http.StatusForbidden:
		if quotaWords(err) {
			return enum.ComboQuota, true
		}
		return enum.ComboCredential, true
	case status == http.StatusNotFound:
		return enum.ComboMissingModel, true
	case status == http.StatusRequestTimeout, status == http.StatusGatewayTimeout:
		return enum.ComboTimeout, true
	case status == http.StatusRequestEntityTooLarge:
		return enum.ComboTooLong, true
	case status < 500:
		return enum.ComboRefused, true
	}
	return enum.ComboFailed, true
}

// quotaWords reports whether a provider's refusal is about credit rather than
// speed. Providers answer both with the same status and say which in the body.
func quotaWords(err error) bool {
	text := strings.ToLower(apperror.As(err).Caused())
	return slices.ContainsFunc([]string{"quota", "credit", "billing", "insufficient_balance", "payment"}, func(w string) bool { return strings.Contains(text, w) })
}

// comboMovesOn reports whether a failed call ends only this member's part of
// the turn. The loops ask it before they settle a failure, wait, or write one
// down, and the walk asks it before the next member starts, so the two agree.
func (d Deps) comboMovesOn(ctx context.Context, err error) bool {
	ct := comboTurnFrom(ctx)
	if ct == nil || ctx.Err() != nil {
		return false
	}
	reason, ok := comboReason(err)
	if !ok {
		return false
	}
	if apperror.As(err).Code() == "offline" {
		// This computer has no network: every hosted member would fail.
		return ct.localStandby()
	}
	return ct.walk.CanFollow(ct.member, reason)
}

// boundFirstWord gives a hosted, streaming model a bounded time to say
// anything while another member could answer. The returned func ends the bound
// and names the failure when it was the bound that ended the call.
func (d Deps) boundFirstWord(ctx context.Context, cancel context.CancelFunc, prov *aggregate.Provider) (context.Context, func(error) error) {
	if !comboTurnFrom(ctx).standby() || prov == nil || !prov.StreamMode() || prov.OnThisMachine() {
		return ctx, func(err error) error { return err }
	}
	var silent atomic.Bool
	timer := time.AfterFunc(comboFirstWord, func() {
		silent.Store(true)
		cancel()
	})
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotFirstResponseByte: func() { timer.Stop() }})
	return ctx, func(err error) error {
		timer.Stop()
		if err == nil || !silent.Load() {
			return err
		}
		return apperror.NewCoded(http.StatusGatewayTimeout, codeNoFirstWord, "the provider did not answer in time", err)
	}
}

// comboRun is what a turn needs to go on with another member: the room and
// the message it answers.
type comboRun struct {
	conv    *aggregate.Conversation
	driver  EnvironmentDriver
	user    entity.Message
	onEvent event.TurnEventHandler
	box     *SteeringInput
	origin  valueobject.TurnOrigin
	fact    *turnFact
}

// announce stores and reports the line that says why the member serving now
// is not the one the turn would have started with. It writes nothing when
// nobody worth a line stepped aside.
func (ct *comboTurn) announce(ctx context.Context, conv *aggregate.Conversation, onEvent event.TurnEventHandler, worked, cut bool) error {
	if ct == nil {
		return nil
	}
	ct.line = nil
	passed := ct.walk.TakePassed()
	if len(passed) == 0 {
		return nil
	}
	notice := valueobject.BindingFallbackNotice{
		From:  passed[0].BindingEndpoint,
		To:    ct.member.Binding().Endpoint(),
		Combo: &valueobject.ComboSwitch{ID: ct.walk.Combo.ID(), Name: ct.walk.Combo.Name(), Passed: passed},
	}
	line, err := ct.d.appendFallbackLine(ctx, ct.convID, conv, ct.walk.SwitchText(passed, ct.member, worked, cut), notice)
	if err != nil {
		return err
	}
	if worked {
		ct.line = &line
	}
	if onEvent != nil {
		onEvent(event.NewSwitchedEvent(event.Switched{RecordID: line.ID(), Notice: notice, Cut: cut}))
	}
	return nil
}

// carryOn goes on with a turn whose member failed, until a member answers or
// nobody is left. The thread is the handover: the next member runs on the
// stored history, where every finished tool call stands with its result, so
// none of them runs again.
func (ct *comboTurn) carryOn(ctx context.Context, r comboRun, err error) (turnExecutor, resolvedRoute, error) {
	d := ct.d
	var ex turnExecutor
	var rt resolvedRoute
	for err != nil {
		reason, ok := comboReason(err)
		if !ok || ctx.Err() != nil {
			return ex, rt, err
		}
		moves := d.comboMovesOn(ct.bound(ctx), err)
		worked, cut := turnWork(r.conv, r.user.ID())
		if cut && reason != enum.ComboCredential && reason != enum.ComboUnreachable {
			reason = enum.ComboBrokeOff
		}
		ct.walk.Failed(ct.member, reason)
		if !moves {
			return ex, rt, ct.exhausted(ctx, r.conv, err)
		}
		ct.leave(r.conv, r.user.ID(), worked)
		if !ct.next(r.conv) {
			return ex, rt, ct.exhausted(ctx, r.conv, err)
		}
		if ex, rt, err = ct.open(ctx, r.conv, r.driver); err != nil {
			return ex, rt, ct.exhausted(ctx, r.conv, err)
		}
		if err := ct.announce(ctx, r.conv, r.onEvent, worked, cut); err != nil {
			return ex, rt, err
		}
		r.fact.switched(r.conv, rt)
		rctx := releasePause(ct.bound(ctx))
		if conv := r.conv; conv.Runtime() == enum.RuntimeAgent && ct.line == nil {
			// An agent reads the message and what the app noted after it.
			// Work already done reaches it through the handover line.
			rctx = withHookResend(rctx, remindersAfter(conv, r.user.ID()))
		}
		err = ex.run(rctx, d, ct.convID, r.conv, r.driver, r.user, rt, r.onEvent, r.box, r.origin, "")
	}
	return ex, rt, nil
}

// leave notes how far the agent that failed had read. One that never answered
// did not read the message of this turn either.
func (ct *comboTurn) leave(conv *aggregate.Conversation, userID string, worked bool) {
	if conv.Runtime() != enum.RuntimeAgent || worked || conv.AgentReadThrough() != "" {
		return
	}
	msgs := conv.Messages()
	i := slices.IndexFunc(msgs, func(m entity.Message) bool { return m.ID() == userID })
	if i <= 0 {
		conv.SetAgentSession("")
		return
	}
	conv.SetAgentReadThrough(msgs[i-1].ID())
}

// exhausted ends a turn nobody answered with one error about the whole combo,
// stored as the room's outcome in place of what the last member said.
func (ct *comboTurn) exhausted(ctx context.Context, conv *aggregate.Conversation, cause error) error {
	err := ct.walk.Exhausted(cause)
	if err == cause {
		return cause
	}
	failConversation(conv, err)
	_ = ct.d.Convs.Save(context.WithoutCancel(ctx), conv)
	return err
}

// turnWork reads what the turn answering userID has in the thread already:
// worked says a member wrote or ran something, cut that the last reply broke
// off.
func turnWork(conv *aggregate.Conversation, userID string) (worked, cut bool) {
	for _, m := range slices.Backward(conv.Messages()) {
		if m.ID() == userID {
			break
		}
		if m.Role() == enum.RoleAssistant {
			if !worked {
				cut = m.FinishReason() == enum.FinishReasonInterrupted
			}
			worked = true
		}
	}
	return worked, cut
}

// remindersAfter are the harness lines stored after a message.
func remindersAfter(conv *aggregate.Conversation, userID string) []entity.Message {
	var out []entity.Message
	for _, m := range slices.Backward(conv.Messages()) {
		if m.ID() == userID {
			break
		}
		if m.Role() == enum.RoleUser && m.Reminder() {
			out = append(out, m)
		}
	}
	slices.Reverse(out)
	return out
}

// boundRuntime is the runtime a room is bound to, as a picker target. The
// zero binding stands for a room that has none yet.
func boundRuntime(conv *aggregate.Conversation) valueobject.RuntimeBinding {
	if conv.Runtime() == enum.RuntimeAgent {
		b, _ := valueobject.NewAgentBinding(conv.AgentID(), conv.ModelID())
		return b
	}
	b, _ := valueobject.NewHarnessBinding(conv.ProviderID(), conv.ModelID())
	return b
}
