package conversation

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/turninput"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// inputDTO is one durable acceptance on the wire — ADR-0006's queue
// entry. The list carries only open records, so status is waiting or
// held; holdReason says which rule held it (aged or failed) and the
// payload's restorable fields let a recalled input return to the draft
// unchanged.
type inputDTO struct {
	InputID      string                   `json:"inputId"`
	Status       string                   `json:"status"`
	Text         string                   `json:"text"`
	Origin       string                   `json:"origin,omitempty"`
	UserType     string                   `json:"userType,omitempty"`
	Relay        *valueobject.Relay       `json:"relay,omitempty"`
	Event        *valueobject.SystemEvent `json:"event,omitempty"`
	Handoff      *valueobject.Handoff     `json:"handoff,omitempty"`
	Dispatch     *valueobject.Dispatch    `json:"dispatch,omitempty"`
	Chat         *valueobject.ChatSource  `json:"chat,omitempty"`
	TargetTurnID string                   `json:"targetTurnId,omitempty"`
	AcceptedAt   time.Time                `json:"acceptedAt"`
	HeldAt       *time.Time               `json:"heldAt,omitempty"`
	HoldReason   string                   `json:"holdReason,omitempty"`
	// Input is the restorable submission resolved for the draft —
	// references, live upload refs, annotation notes, and
	// what could not be restored. Absent when the document cannot be read.
	Input *appconversation.StoredInput `json:"input,omitempty"`
}

// inputQueueDTO is the room projection's queue state: how many owner
// inputs wait in FIFO order and the held record blocking the head, when
// one does.
type inputQueueDTO struct {
	Waiting int       `json:"waiting"`
	Held    *inputDTO `json:"held,omitempty"`
}

func (s *server) toInputDTO(ctx context.Context, convID string, rec entity.AcceptedInput) (inputDTO, error) {
	out := inputDTO{
		InputID:      rec.InputID(),
		Status:       rec.Status().String(),
		Text:         rec.Text(),
		Origin:       rec.Origin(),
		TargetTurnID: rec.TargetTurnID(),
		AcceptedAt:   rec.AcceptedAt(),
	}
	if held := rec.HeldAt(); !held.IsZero() {
		at := held
		out.HeldAt = &at
	}
	if reason := rec.HoldReason(); reason != "" {
		out.HoldReason = reason.String()
	}
	input, err := s.restorableInput(ctx, convID, rec.Payload())
	if err != nil {
		return inputDTO{}, err
	}
	out.Input = input
	p := appjob.ProvenanceFromPayload(rec.Payload())
	out.UserType, out.Relay, out.Event, out.Handoff, out.Dispatch, out.Chat = p.UserType, p.Relay, p.Event, p.Handoff, p.Dispatch, p.Chat
	return out, nil
}

// restorableInput decodes the stored replay document and resolves its
// draft-restorable fields through the use case — a document that does
// not decode leaves Input nil: the queue entry still lists; only the
// restore fields are absent.
func (s *server) restorableInput(ctx context.Context, convID, payload string) (*appconversation.StoredInput, error) {
	if payload == "" {
		return nil, nil
	}
	var doc appjob.InputDoc
	if err := json.Unmarshal([]byte(payload), &doc); err != nil {
		return nil, nil
	}
	return s.inputs.InputRestore(ctx, convID, doc)
}

// inputQueueState reads the room's open acceptances into the projection's
// queue field through the same InputQueueProjection the conversation.queued
// frame uses — one counting path, two surfaces. A failed read leaves the
// field off rather than failing the room; the dedicated route carries the
// error.
func (s *server) inputQueueState(ctx context.Context, convID string) *inputQueueDTO {
	if s.inputs == nil {
		return nil
	}
	state, err := s.inputs.InputQueueProjection(ctx, convID)
	if err != nil {
		return nil
	}
	out := &inputQueueDTO{Waiting: state.Waiting}
	if state.Held != nil {
		dto, err := s.toInputDTO(ctx, convID, *state.Held)
		if err != nil {
			return nil
		}
		out.Held = &dto
	}
	return out
}

// queueInput is POST /conversations/:id/inputs — the explicit queue
// submission. The body is the turn.send payload shape plus a required
// client-minted inputId (the client's request id), decoded by the same
// turninput parser the socket uses. It accepts through the durable queue
// with owner origin: 201 {inputId, position} on a new acceptance, 200
// with the same answer on an idempotent retry, 409 on a payload
// conflict, 429 queue_full at the caps, 410 on a deleted room.
func (s *server) queueInput(c *gin.Context) {
	id, ok := transport.PathID(c)
	if !ok {
		return
	}
	var raw json.RawMessage
	if err := c.ShouldBindJSON(&raw); err != nil {
		transport.RespondError(c, apperror.New(400, "request body is invalid", err))
		return
	}
	payload, err := turninput.DecodeSend(raw)
	if err != nil {
		transport.RespondError(c, apperror.New(400, err.Error(), nil))
		return
	}
	if payload.InputID == "" {
		transport.RespondError(c, apperror.New(400, "inputId is required", nil))
		return
	}
	opts := appjob.SendOptions{
		Origin:              valueobject.TurnOrigin{Kind: enum.TurnOriginWeb},
		Upstream:            strings.TrimSpace(payload.Upstream),
		Workspace:           strings.TrimSpace(payload.Workspace),
		EnvironmentTargetID: strings.TrimSpace(payload.EnvironmentTargetID),
		Agent:               strings.TrimSpace(payload.AgentID),
		Persona:             strings.TrimSpace(payload.PersonaID),
		Fusion:              strings.TrimSpace(payload.FusionID),
		AgentOptions:        payload.AgentOptions,
		Project:             strings.TrimSpace(payload.ProjectID),
		Studio:              enum.ModelType(strings.TrimSpace(payload.Studio)),
		StudioOptions:       nil,
		StudioParams:        nil,
	}
	if payload.Environment != "" {
		environment, ok := enum.ParseEnvironment(strings.TrimSpace(payload.Environment))
		if !ok {
			transport.RespondError(c, apperror.New(400, "payload.environment is not a known environment", nil))
			return
		}
		opts.Environment = environment
	}
	if payload.Effort != "" {
		effort, ok := enum.ParseEffort(payload.Effort)
		if !ok {
			transport.RespondError(c, apperror.New(400, "payload.effort is not a known effort", nil))
			return
		}
		opts.Effort = effort
	}
	if payload.StudioOptions != nil {
		o, oerr := payload.StudioOptions.Value()
		if oerr != nil {
			transport.RespondError(c, apperror.New(400, "payload.studioOptions: "+oerr.Error(), nil))
			return
		}
		opts.StudioOptions = &o
	}
	if payload.StudioParams != nil {
		p, perr := payload.StudioParams.Value()
		if perr != nil {
			transport.RespondError(c, apperror.New(400, "payload.studioParams: "+perr.Error(), nil))
			return
		}
		opts.StudioParams = &p
	}
	in, err := turninput.Resolve(c.Request.Context(), id, payload.MessageInputPayload, s.inputs)
	if err != nil {
		transport.RespondError(c, apperror.New(400, err.Error(), nil))
		return
	}
	position, created, err := s.inputs.QueueInput(c.Request.Context(), id, payload.ProviderID, payload.ModelID, in.Text, in.Attachments, opts, payload.InputID)
	if err != nil {
		if apperror.As(err).StatusCode() == apperror.StatusNotFound {
			transport.RespondError(c, apperror.New(410, "conversation is gone", err))
			return
		}
		transport.RespondError(c, err)
		return
	}
	status := 201
	if !created {
		status = 200
	}
	c.JSON(status, gin.H{"data": gin.H{"inputId": payload.InputID, "position": position}})
}

func (s *server) listInputs(c *gin.Context) {
	id, ok := transport.PathID(c)
	if !ok {
		return
	}
	open, err := s.inputs.AcceptedInputs(c.Request.Context(), id)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	out := []inputDTO{}
	for _, rec := range open {
		dto, err := s.toInputDTO(c.Request.Context(), id, rec)
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		out = append(out, dto)
	}
	c.JSON(200, gin.H{"data": out})
}

func (s *server) inputIDParam(c *gin.Context) (string, bool) {
	inputID := c.Param("inputId")
	if err := valueobject.ValidID(inputID); err != nil {
		transport.RespondError(c, apperror.New(400, "invalid input id", err))
		return "", false
	}
	return inputID, true
}

func (s *server) recallInput(c *gin.Context) {
	id, ok := transport.PathID(c)
	if !ok {
		return
	}
	inputID, ok := s.inputIDParam(c)
	if !ok {
		return
	}
	if err := s.inputs.RecallAcceptedInput(c.Request.Context(), id, inputID); err != nil {
		transport.RespondError(c, err)
		return
	}
	c.Status(204)
}

func (s *server) resumeInput(c *gin.Context) {
	id, ok := transport.PathID(c)
	if !ok {
		return
	}
	inputID, ok := s.inputIDParam(c)
	if !ok {
		return
	}
	if err := s.inputs.ResumeAcceptedInput(c.Request.Context(), id, inputID); err != nil {
		transport.RespondError(c, err)
		return
	}
	c.Status(204)
}
