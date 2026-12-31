package coretext

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/service/wire"
)

// ErrCodeNoAnswer is the stable machine code of a reply the contract
// refused for carrying no deliverable answer. It is not a transport
// failure — the call settled — so a turn that seals its partial reply
// classifies the cut from this code instead of reading the error text.
const ErrCodeNoAnswer = "no_answer"

// EmptyAnswerError enforces the reply contract every wire's settled
// commit shares: a finished provider call must leave something
// deliverable — non-blank answer text, origin calls, attachments, or
// non-reasoning provider artifacts. Reasoning/thinking payloads are
// replay metadata and display chrome, never the answer. The gate only applies to
// settled commits — a partial (canceled) commit keeps whatever arrived.
// A suppressed answer is a definitive 400 — retrying the identical
// request cannot unblock it; a bare 200 carrying nothing is an upstream
// malfunction — 502, transient, so the turn's retry gate still applies.
// blocked carries a prompt-side suppression word where the wire has one
// (Gemini promptFeedback); finish-side filtering is read from the
// decoded verdict. Wire evidence marshals lazily — it only costs when
// the send already failed. A keep-alive ping has no answer to deliver —
// its reply is discarded — so the gate does not apply to it either.
func EmptyAnswerError(ctx context.Context, msg entity.Message, artifacts bool, blocked string, logged []json.RawMessage) error {
	if msg.FinishReason() == "" {
		return nil // partial commit — not a settled reply
	}
	if valueobject.CallPurposeOf(ctx) == enum.CallPurposeKeepAlive {
		return nil
	}
	if strings.TrimSpace(msg.Content()) != "" || len(msg.ToolCalls()) > 0 ||
		len(msg.Attachments()) > 0 || artifacts {
		return nil
	}
	raw, _ := json.Marshal(logged)
	if blocked != "" {
		return apperror.NewCoded(400, ErrCodeNoAnswer, "prompt blocked: "+blocked, wire.UpstreamError(raw))
	}
	if msg.FinishReason() == enum.FinishReasonContentFilter {
		return apperror.NewCoded(400, ErrCodeNoAnswer, "response blocked by content filter", wire.UpstreamError(raw))
	}
	return apperror.NewCoded(502, ErrCodeNoAnswer, "upstream returned an empty answer", wire.UpstreamError(raw))
}

// Finish emits the tail every text wire shares once its answer is settled:
// the completed tool calls, then the media attachment when the reply carries
// one, then finished with the usage. Each adapter emits what precedes it —
// reasoning, and the full delta on a unary call.
func Finish(onEvent event.TurnEventHandler, msg entity.Message, usage valueobject.Usage, media *valueobject.Attachment) {
	for _, tc := range msg.ToolCalls() {
		emit(onEvent, event.NewToolCallEvent(tc))
	}
	if media != nil {
		emit(onEvent, event.NewMediaEvent(*media))
	}
	emit(onEvent, event.NewFinishedEvent(msg.FinishReason(), usage))
}

func emit(h event.TurnEventHandler, e event.TurnEvent) {
	if h != nil {
		h(e)
	}
}
