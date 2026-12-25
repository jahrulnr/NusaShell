package job

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// askOwnerDescription is the whole contract the model reads: when to ask,
// what blocking means, and what not to use it for.
const askOwnerDescription = "Ask the owner a question when their decision or information is needed. Use blocking=true when the answer is required before you can proceed; the turn waits for the owner for up to 15 minutes. Use blocking=false only when the answer is optional or can arrive while you keep working; the call returns a question id immediately, a resolution received before the turn ends is injected at the next safe point — possibly the next turn — and an unanswered question expires when the turn ends. Do not use this for permission to perform an action."

// askOwnerParameters is the call's JSON schema. The conditional rules —
// select modes need options, free_text takes none — live in domain
// validation; the schema only bounds the shapes.
const askOwnerParameters = `{
	"type": "object",
	"additionalProperties": false,
	"required": ["question", "answerType"],
	"properties": {
		"question": {
			"type": "string",
			"minLength": 1,
			"maxLength": 2000,
			"description": "The question to put to the owner."
		},
		"answerType": {
			"type": "string",
			"enum": ["single_select", "multi_select", "free_text"],
			"description": "single_select and multi_select require options; free_text takes none. Conditional rules are enforced when the call runs."
		},
		"options": {
			"type": "array",
			"minItems": 2,
			"maxItems": 24,
			"description": "Offered answers for the select modes; omit for free_text.",
			"items": {
				"type": "object",
				"additionalProperties": false,
				"required": ["id", "label"],
				"properties": {
					"id": {"type": "string", "maxLength": 64, "description": "Stable id the answer selects."},
					"label": {"type": "string", "maxLength": 160, "description": "Short answer label."},
					"description": {"type": "string", "maxLength": 500, "description": "Optional longer explanation of the choice."}
				}
			}
		},
		"allowCustom": {
			"type": "boolean",
			"default": false,
			"description": "Allow a custom text answer alongside the offered options."
		},
		"blocking": {
			"type": "boolean",
			"default": true,
			"description": "Wait for the owner's answer before the turn continues."
		}
	}
}`

// askOwnerSchema is the harness-owned declaration every provider room is
// offered. RoomTools swaps it in for any same-name external schema because
// execution is intercepted inside the turn — an executor registered under
// this name would never run.
var askOwnerSchema = mustAskOwnerSchema()

func mustAskOwnerSchema() valueobject.ToolSchema {
	s, err := valueobject.NewToolSchema(dservice.ToolAskOwner, askOwnerDescription,
		json.RawMessage(askOwnerParameters), true, enum.ToolPermissionAgent, valueobject.ReadOnly())
	if err != nil {
		panic(fmt.Sprintf("ask_owner schema: %v", err))
	}
	return s
}

// askOwnerOption is one offered answer in the call's input.
type askOwnerOption struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description"`
}

// askOwnerInput is the call's strict input shape: unknown fields are
// refused so a mistyped key fails loudly instead of silently defaulting.
type askOwnerInput struct {
	Question    string           `json:"question"`
	AnswerType  string           `json:"answerType"`
	Options     []askOwnerOption `json:"options"`
	AllowCustom bool             `json:"allowCustom"`
	Blocking    *bool            `json:"blocking"`
}

// askResolution is the machine-readable outcome the model reads back as
// the tool result — one compact object, answer present only for an
// accept. A parked non-blocking question answers outcome "pending" with
// no action fields at all.
type askResolution struct {
	QuestionID string          `json:"questionId"`
	Outcome    string          `json:"outcome"`
	Action     string          `json:"action,omitempty"`
	ResolvedBy string          `json:"resolvedBy,omitempty"`
	Answer     json.RawMessage `json:"answer,omitempty"`
}

// ownerResolutionLine is the harness user line a drained resolution
// folds into history as — the same outcome words the tool result uses,
// tagged so a reader never mistakes it for owner text.
type ownerResolutionLine struct {
	Type       string          `json:"type"`
	QuestionID string          `json:"questionId"`
	Outcome    string          `json:"outcome"`
	Action     string          `json:"action"`
	ResolvedBy string          `json:"resolvedBy"`
	Answer     json.RawMessage `json:"answer,omitempty"`
}

// resolutionLine renders one drained resolution as the compact JSON the
// injected harness line carries. An accept re-normalizes through the
// question's own validation, so the model reads canonical selection
// JSON — never the owner's raw bytes.
func resolutionLine(res elicitationResolution) (string, error) {
	var answer json.RawMessage
	if res.answer.Action == "accept" {
		canonical, err := canonicalAnswer(res.req, res.answer.Content)
		if err != nil {
			return "", err
		}
		answer = canonical
	}
	out, err := json.Marshal(ownerResolutionLine{
		Type:       "owner_question_resolution",
		QuestionID: res.req.ID(),
		Outcome:    askOutcome(res.answer),
		Action:     res.answer.Action,
		ResolvedBy: res.answer.ResolvedBy,
		Answer:     answer,
	})
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// canonicalAnswer normalizes an accepted answer's content into the
// canonical {selected, custom} JSON — selection order preserved, custom
// trimmed — so the persisted card, the model result, and the injection
// line all carry the same bytes.
func canonicalAnswer(e valueobject.Elicitation, content json.RawMessage) (json.RawMessage, error) {
	qa, err := e.QuestionAnswer(content)
	if err != nil {
		return nil, err
	}
	return json.Marshal(qa)
}

// askCard builds the persisted elicitation part for one resolution and,
// for an accept, the canonical answer JSON the model-facing result and
// the injection line share. callID correlates the card with the tool
// call that asked, so history can pair them explicitly.
func askCard(e valueobject.Elicitation, a valueobject.ElicitationAnswer, callID string) (entity.MessagePart, json.RawMessage, error) {
	record := a
	var answer json.RawMessage
	if a.Action == "accept" {
		canonical, err := canonicalAnswer(e, a.Content)
		if err != nil {
			return entity.MessagePart{}, nil, err
		}
		record.Content = canonical
		answer = canonical
	}
	part := entity.NewElicitationPart(e, record)
	part.ToolCallID = callID
	return part, answer, nil
}

// askOutcome maps the broker's resolution onto the outcome words the
// model sees: an accept is answered, a decline declined, and a cancel
// reads as the machine resolution that produced it — expired, withdrawn
// (the turn died), unattended (no answer surface), or a plain cancel.
func askOutcome(a valueobject.ElicitationAnswer) string {
	switch a.Action {
	case "accept":
		return "answered"
	case "decline":
		return "declined"
	case "cancel":
		switch a.ResolvedBy {
		case "expired":
			return "expired"
		case "unanswered":
			return "withdrawn"
		case "unattended":
			return "unattended"
		}
	}
	return "cancelled"
}

// askOwner runs one ask_owner call: parse and validate the question,
// park it on the elicitation broker under the owner's answer deadline —
// never the tool-call ceiling — and record the resolution as a compact
// JSON result plus an elicitation part on the asking message. Invalid
// input is a failed tool result the model can correct; a resolution —
// answered, declined, expired, withdrawn, or unattended — is a normal
// result. Only an internal failure (persistence, an unexpected broker
// error) returns err and fails the turn.
func (d Deps) askOwner(ctx context.Context, convID string, last *entity.Message, call entity.ToolCall, onEvent event.TurnEventHandler, origin valueobject.TurnOrigin) (string, bool, error) {
	invalid := func(format string, args ...any) (string, bool, error) {
		return fmt.Sprintf("error: invalid ask_owner input: "+format, args...), true, nil
	}
	var in askOwnerInput
	dec := json.NewDecoder(strings.NewReader(call.Input()))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return invalid("%v", err)
	}
	if dec.More() {
		return invalid("unexpected data after the input object")
	}
	answerType, ok := enum.ParseAnswerType(in.AnswerType)
	if !ok {
		return invalid("unknown answerType %q", in.AnswerType)
	}
	var options []valueobject.ElicitationOption
	for _, o := range in.Options {
		opt, err := valueobject.NewElicitationOption(o.ID, o.Label, o.Description)
		if err != nil {
			return invalid("%v", err)
		}
		options = append(options, opt)
	}
	id, err := valueobject.NewID("eli", "")
	if err != nil {
		return "", false, err
	}
	blocking := true
	if in.Blocking != nil {
		blocking = *in.Blocking
	}
	e, err := valueobject.NewQuestionElicitation(id.String(), in.Question, answerType, options, in.AllowCustom, blocking)
	if err != nil {
		return invalid("%v", err)
	}
	// No surface can show or answer the question — automation turns and
	// compositions without a broker or event stream — so it resolves
	// unattended on the spot, blocking flag notwithstanding: there is
	// nobody to wait for either way.
	noSurface := d.Elicitations == nil || !hasAnswerSurface(ctx, onEvent != nil) || origin.Kind == enum.TurnOriginAutomation
	if !blocking && !noSurface {
		// Park the question and answer at once: the card's part lands
		// when the resolution settles — possibly after this turn —
		// through the broker's record callback, which only touches
		// repository state. The resolved event publishes only after that
		// lands; a failure cannot fail a turn that already moved on, so
		// it logs and withholds the publication instead.
		lastID := last.ID()
		d.Elicitations.offer(ctx, convID, e, onEvent, func(res elicitationResolution) error {
			part, _, err := askCard(res.req, res.answer, call.ID())
			if err != nil {
				if d.Log != nil {
					d.Log.Warn("ask_owner resolution part failed", "conversation", convID, "question", res.req.ID(), "error", err)
				}
				return err
			}
			if err := d.Convs.AppendMessagePart(context.WithoutCancel(ctx), convID, lastID, part); err != nil {
				if d.Log != nil {
					d.Log.Warn("ask_owner resolution not persisted", "conversation", convID, "question", res.req.ID(), "error", err)
				}
				return err
			}
			return nil
		})
		out, err := json.Marshal(askResolution{QuestionID: e.ID(), Outcome: "pending"})
		if err != nil {
			return "", false, err
		}
		return string(out), false, nil
	}

	var a valueobject.ElicitationAnswer
	var answer json.RawMessage
	persisted := false
	if noSurface {
		a = valueobject.ElicitationAnswer{Action: "cancel", ResolvedBy: "unattended"}
	} else {
		// The broker publishes elicitation_resolved inside ask, before it
		// returns — earlier than the card could land on its own. This
		// wrapper holds that event until askCard has built the canonical
		// part, AppendMessagePart persisted it onto the asking message,
		// and the in-memory copy reflects it; a build or storage failure
		// suppresses the publication and fails the turn honestly. Wire
		// machine actions map to the canonical cancel the record path
		// persists, and accepted content canonicalizes through askCard
		// exactly as the direct path did.
		var cardErr error
		var cardAnswer json.RawMessage
		cardDone := false
		emit := func(ev event.TurnEvent) {
			if ev.Kind() != enum.TurnEventElicitationResolved || cardDone {
				onEvent(ev)
				return
			}
			canonical := ev.Delta()
			if canonical == "expired" || canonical == "unanswered" {
				canonical = "cancel"
			}
			resolved := valueobject.ElicitationAnswer{Action: canonical, ResolvedBy: ev.ResolvedBy()}
			if canonical == "accept" {
				resolved.Content = ev.ElicitationAnswer()
			}
			part, ans, err := askCard(ev.Elicitation(), resolved, call.ID())
			if err == nil {
				err = d.Convs.AppendMessagePart(context.WithoutCancel(ctx), convID, last.ID(), part)
			}
			if err != nil {
				cardErr = err
				return
			}
			last.SetParts(append(last.Parts(), part))
			cardAnswer = ans
			cardDone = true
			onEvent(ev)
		}
		askAnswer, err := d.Elicitations.ask(ctx, convID, e, emit)
		if err != nil && ctx.Err() == nil {
			return "", false, err
		}
		if cardErr != nil {
			return "", false, cardErr
		}
		// A dead parent ctx returns the unanswered resolution with the
		// ctx error; the result is still recorded and formatted — the
		// turn's own cancel check interrupts after this patch lands.
		a = askAnswer
		answer = cardAnswer
		persisted = cardDone
	}
	if !persisted {
		part, canonical, err := askCard(e, a, call.ID())
		if err != nil {
			return "", false, err
		}
		if err := d.Convs.AppendMessagePart(context.WithoutCancel(ctx), convID, last.ID(), part); err != nil {
			return "", false, err
		}
		last.SetParts(append(last.Parts(), part))
		answer = canonical
	}

	out, err := json.Marshal(askResolution{
		QuestionID: e.ID(),
		Outcome:    askOutcome(a),
		Action:     a.Action,
		ResolvedBy: a.ResolvedBy,
		Answer:     answer,
	})
	if err != nil {
		return "", false, err
	}
	return string(out), false, nil
}
