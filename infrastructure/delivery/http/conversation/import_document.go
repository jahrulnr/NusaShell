package conversation

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// decodeImportDocument reads one released export document — the
// `{exportedAt, conversation, messages}` shape GET
// /api/conversations/{id}/export serves — and hydrates it into an
// appconversation.ImportDocument. The top level is strict: exactly the
// three documented fields, each once, nothing after the closing brace —
// a JSONL stream or a second document is not an export. Nested objects
// decode through the same DTOs the export writes, so additive projected
// fields newer or older releases added are ignored rather than rejected.
//
// The reader is consumed once, streaming; the caller owns any size
// limit. Errors name the field or message index and never echo message
// content.
func decodeImportDocument(r io.Reader) (appconversation.ImportDocument, error) {
	dec := json.NewDecoder(r)
	tok, err := dec.Token()
	if err != nil {
		return appconversation.ImportDocument{}, fmt.Errorf("import document: %w", err)
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return appconversation.ImportDocument{}, errors.New("import document: expected a JSON object")
	}

	var exportedAtRaw, convRaw, msgsRaw json.RawMessage
	seen := map[string]bool{}
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return appconversation.ImportDocument{}, fmt.Errorf("import document: %w", err)
		}
		key, ok := kt.(string)
		if !ok {
			return appconversation.ImportDocument{}, errors.New("import document: expected a field name")
		}
		if seen[key] {
			return appconversation.ImportDocument{}, fmt.Errorf("import document: duplicate field %q", importFieldName(key))
		}
		seen[key] = true
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return appconversation.ImportDocument{}, fmt.Errorf("import document: field %q: %w", importFieldName(key), err)
		}
		switch key {
		case "exportedAt":
			exportedAtRaw = raw
		case "conversation":
			convRaw = raw
		case "messages":
			msgsRaw = raw
		default:
			return appconversation.ImportDocument{}, fmt.Errorf("import document: unknown field %q", importFieldName(key))
		}
	}
	if _, err := dec.Token(); err != nil {
		return appconversation.ImportDocument{}, fmt.Errorf("import document: %w", err)
	}
	// One more token must be a clean EOF: a second value, a stray token,
	// or trailing garbage is not part of one export document. A size-cap
	// failure surfaces as the caller's 413 instead.
	_, err = dec.Token()
	if tooBig, ok := errors.AsType[*http.MaxBytesError](err); ok {
		return appconversation.ImportDocument{}, tooBig
	}
	if err == nil || !errors.Is(err, io.EOF) {
		return appconversation.ImportDocument{}, errors.New("import document: extra data after the document")
	}

	if exportedAtRaw == nil {
		return appconversation.ImportDocument{}, errors.New(`import document: missing field "exportedAt"`)
	}
	if convRaw == nil {
		return appconversation.ImportDocument{}, errors.New(`import document: missing field "conversation"`)
	}
	if msgsRaw == nil {
		return appconversation.ImportDocument{}, errors.New(`import document: missing field "messages"`)
	}

	var exportedAt time.Time
	if err := json.Unmarshal(exportedAtRaw, &exportedAt); err != nil {
		return appconversation.ImportDocument{}, importUnmarshalError("exportedAt", err)
	}
	if exportedAt.IsZero() {
		return appconversation.ImportDocument{}, errors.New("import document: exportedAt must be a non-zero RFC3339 timestamp")
	}

	var conv conversationDTO
	if err := json.Unmarshal(convRaw, &conv); err != nil {
		return appconversation.ImportDocument{}, importUnmarshalError("conversation", err)
	}
	doc, err := importConversationMeta(conv, exportedAt)
	if err != nil {
		return appconversation.ImportDocument{}, err
	}

	if bytes.Equal(bytes.TrimSpace(msgsRaw), []byte("null")) {
		return appconversation.ImportDocument{}, errors.New("import document: messages must be an array")
	}
	var raws []json.RawMessage
	if err := json.Unmarshal(msgsRaw, &raws); err != nil {
		return appconversation.ImportDocument{}, fmt.Errorf("import document: messages: %w", err)
	}
	doc.Messages = make([]entity.Message, 0, len(raws))
	seenIDs := make(map[string]bool, len(raws))
	for i, raw := range raws {
		var dto messageDTO
		if err := json.Unmarshal(raw, &dto); err != nil {
			return appconversation.ImportDocument{}, importUnmarshalError(fmt.Sprintf("messages[%d]", i), err)
		}
		m, err := importMessage(dto)
		if err != nil {
			return appconversation.ImportDocument{}, fmt.Errorf("import document: messages[%d]: %w", i, err)
		}
		if seenIDs[m.ID()] {
			return appconversation.ImportDocument{}, fmt.Errorf("import document: messages[%d].id: duplicate message id", i)
		}
		seenIDs[m.ID()] = true
		doc.Messages = append(doc.Messages, m)
	}
	return doc, nil
}

// importConversationMeta maps the exported projection onto the metadata
// subset an import may carry. Every projected field that describes live
// state rather than stored binding — lifecycle, pending picks, counts,
// resident/worker/fusion/sidekick links, sessions, channel links — is
// ignored: an export is a transcript and a binding record, never a
// claim on what the install is doing.
func importConversationMeta(conv conversationDTO, exportedAt time.Time) (appconversation.ImportDocument, error) {
	doc := appconversation.ImportDocument{
		ExportedAt: exportedAt,
		ID:         conv.ID,
		Title:      conv.Title,
		Label:      conv.Label,
		ProjectID:  conv.ProjectID,
		AgentID:    conv.AgentID,
		ProviderID: conv.ProviderID,
		ModelID:    conv.ModelID,
		Workspace:  conv.Workspace,
		Pinned:     conv.Pinned,
		Routing:    conv.Routing,
		Sandboxed:  conv.Sandboxed,
		CreatedAt:  conv.CreatedAt,
		UpdatedAt:  conv.UpdatedAt,
	}
	if err := valueobject.ValidID(doc.ID); err != nil {
		return appconversation.ImportDocument{}, fmt.Errorf("import document: conversation.id: %w", err)
	}
	if doc.CreatedAt.IsZero() || doc.UpdatedAt.IsZero() {
		return appconversation.ImportDocument{}, errors.New("import document: conversation.createdAt and conversation.updatedAt are required")
	}
	env, ok := enum.ParseEnvironment(conv.Environment.String())
	if !ok {
		return appconversation.ImportDocument{}, fmt.Errorf("import document: conversation.environment: unknown environment")
	}
	doc.Environment = env
	doc.EnvironmentTargetID = conv.EnvironmentTargetID
	switch conv.Runtime {
	case enum.RuntimeAgent:
		if doc.AgentID == "" { // binding-constructor
			return appconversation.ImportDocument{}, errors.New("import document: conversation.runtime \"agent\" requires conversation.agentId")
		}
	case enum.RuntimeHarness:
		if doc.AgentID != "" { // binding-constructor
			return appconversation.ImportDocument{}, errors.New("import document: conversation.agentId cannot accompany runtime \"harness\"")
		}
	case enum.RuntimeStudio:
		if doc.AgentID != "" { // binding-constructor
			return appconversation.ImportDocument{}, errors.New("import document: conversation.agentId cannot accompany runtime \"studio\"")
		}
		kind, ok := enum.ParseModelType(conv.Studio)
		if !ok {
			return appconversation.ImportDocument{}, errors.New("import document: conversation.studio: unknown model type")
		}
		doc.Studio = kind
		if conv.StudioOptions != nil {
			o, oerr := conv.StudioOptions.Value()
			if oerr != nil {
				return appconversation.ImportDocument{}, fmt.Errorf("import document: conversation.studioOptions: %s", importFieldName(oerr.Error()))
			}
			doc.StudioOptions = o
		}
		if conv.StudioParams != nil {
			p, perr := conv.StudioParams.Value()
			if perr != nil {
				return appconversation.ImportDocument{}, fmt.Errorf("import document: conversation.studioParams: %s", importFieldName(perr.Error()))
			}
			doc.StudioParams = p
		}
	default:
		return appconversation.ImportDocument{}, fmt.Errorf("import document: conversation.runtime: unknown runtime")
	}
	if conv.Runtime != enum.RuntimeStudio &&
		(conv.Studio != "" || conv.StudioOptions != nil || conv.StudioParams != nil) {
		return appconversation.ImportDocument{}, fmt.Errorf("import document: conversation.studio cannot accompany runtime %q", conv.Runtime)
	}
	doc.Runtime = conv.Runtime
	// A sandboxed room keeps its runtime, project, and confinement (#395):
	// the mark without the project it confines to, or beside a runtime the
	// sandbox does not cover, is a document no room can honor.
	if conv.Sandboxed && (conv.Runtime != enum.RuntimeHarness || doc.ProjectID == "") {
		return appconversation.ImportDocument{}, errors.New("import document: conversation.sandboxed requires runtime \"harness\" and a projectId")
	}
	usage, err := valueobject.NewUsage(conv.Usage.InputTokens, conv.Usage.CacheReadTokens, conv.Usage.CacheWriteTokens, conv.Usage.OutputTokens)
	if err != nil {
		return appconversation.ImportDocument{}, fmt.Errorf("import document: conversation.usage: %w", err)
	}
	doc.Usage = usage
	return doc, nil
}

// importMessage rebuilds one exported message through the entity's own
// constructors and setters — the same hydration rules the room store
// applies to its JSONL records, against the wire DTO instead of the
// storage record.
func importMessage(dto messageDTO) (entity.Message, error) {
	role, ok := enum.ParseRole(dto.Role)
	if !ok {
		return entity.Message{}, fmt.Errorf("role: unknown role")
	}
	m, err := entity.NewMessage(role, dto.Content)
	if err != nil {
		return entity.Message{}, fmt.Errorf("content: %w", err)
	}
	if err := valueobject.ValidID(dto.ID); err != nil {
		return entity.Message{}, fmt.Errorf("id: %w", err)
	}
	m.SetID(dto.ID)
	if dto.CreatedAt.IsZero() {
		return entity.Message{}, errors.New("createdAt is required")
	}
	m.SetCreatedAt(dto.CreatedAt)
	m.SetInputID(dto.InputID)
	m.SetSteer(dto.Steer)
	if dto.UserType != "" {
		ut, ok := enum.ParseLLMUserType(dto.UserType)
		if !ok {
			return entity.Message{}, fmt.Errorf("userType: unknown user type")
		}
		m.SetUserType(ut)
	}
	if dto.Relay != nil {
		m.SetRelay(valueobject.NewRelay(dto.Relay.ID, dto.Relay.Label, dto.Relay.Title))
	}
	if dto.Event != nil {
		m.SetEvent(valueobject.NewSystemEvent(dto.Event.Key, dto.Event.Source, enum.EventSeverity(dto.Event.Severity), dto.Event.Title))
	}
	if dto.Heartbeat != nil {
		m.SetHeartbeat(valueobject.HeartbeatRef{Room: dto.Heartbeat.Room, Run: dto.Heartbeat.Run, Routine: dto.Heartbeat.Routine})
	}
	if dto.Handoff != nil {
		kind, ok := enum.ParseHandoffKind(dto.Handoff.Kind)
		if !ok {
			return entity.Message{}, fmt.Errorf("handoff: unknown kind")
		}
		handoff := valueobject.NewHandoff(kind, dto.Handoff.ID, dto.Handoff.Label, dto.Handoff.Title)
		if dto.Handoff.Checkpoint != "" {
			checkpoint, ok := enum.ParseCheckpoint(dto.Handoff.Checkpoint)
			if !ok {
				return entity.Message{}, fmt.Errorf("handoff: unknown checkpoint")
			}
			handoff = handoff.ForReview(checkpoint)
		}
		m.SetHandoff(handoff)
	}
	if dto.Dispatch != nil {
		d, ok := valueobject.NormalizeDispatch(*dto.Dispatch)
		if !ok {
			return entity.Message{}, fmt.Errorf("dispatch: unknown source")
		}
		m.SetDispatch(d)
	}
	if dto.Chat != nil {
		m.SetChat(valueobject.NewChatSource(dto.Chat.Channel, dto.Chat.Sender, dto.Chat.Owner, dto.Chat.Quote, dto.Chat.Lost))
	}
	if dto.BindingFallback != nil {
		notice, err := importBindingFallback(*dto.BindingFallback)
		if err != nil {
			return entity.Message{}, err
		}
		m.SetBindingFallback(notice)
	}
	if dto.Guard != nil {
		if _, ok := enum.ParseGuardCheckpoint(dto.Guard.Checkpoint.String()); !ok {
			return entity.Message{}, fmt.Errorf("guard: unknown checkpoint")
		}
		if dto.Guard.Verdict != enum.GuardDeny {
			return entity.Message{}, fmt.Errorf("guard: verdict is always deny")
		}
		m.SetGuardFeedback(*dto.Guard)
	}
	if dto.Finish != "" {
		fr, ok := enum.ParseFinishReason(dto.Finish)
		if !ok {
			return entity.Message{}, fmt.Errorf("finishReason: unknown finish reason")
		}
		m.SetFinishReason(fr)
	}
	if dto.InterruptCause != "" {
		ic, ok := enum.ParseInterruptCause(dto.InterruptCause)
		if !ok {
			return entity.Message{}, fmt.Errorf("interruptCause: unknown interrupt cause")
		}
		m.SetInterruptCause(ic)
	}
	if dto.Author != nil {
		m.SetAuthor(valueobject.Author{AgentID: dto.Author.AgentID, ProviderID: dto.Author.ProviderID, ModelID: dto.Author.ModelID})
	}
	if dto.TurnStats != nil {
		m.SetTurnStats(valueobject.TurnStats{DurationMS: dto.TurnStats.DurationMS, OutputTokens: dto.TurnStats.OutputTokens, ModelMS: dto.TurnStats.ModelMS})
	}
	if dto.NoReply {
		if m.Role() != enum.RoleAssistant {
			return entity.Message{}, fmt.Errorf("noReply: only an assistant message carries it")
		}
		m.SetNoReply(true)
	}
	if len(dto.Parts) > 0 {
		parts, err := importParts(dto.Parts)
		if err != nil {
			return entity.Message{}, err
		}
		m.SetParts(parts)
	}
	for j, tc := range dto.ToolCalls {
		call, err := importToolCall(tc)
		if err != nil {
			return entity.Message{}, fmt.Errorf("toolCalls[%d]: %w", j, err)
		}
		if err := m.AddToolCall(call); err != nil {
			// The domain error quotes the call id — document content that
			// must not cross into a public error.
			return entity.Message{}, fmt.Errorf("toolCalls[%d]: duplicate tool call id", j)
		}
	}
	atts, err := importAttachments(dto.Attachments)
	if err != nil {
		return entity.Message{}, fmt.Errorf("attachments: %w", err)
	}
	for _, a := range atts {
		m.AddAttachment(a)
	}
	if len(dto.SentFiles) > 0 || dto.Receipt != "" {
		sent, err := importAttachments(dto.SentFiles)
		if err != nil {
			return entity.Message{}, fmt.Errorf("sentFiles: %w", err)
		}
		receipt, err := valueobject.ParseReceipt(dto.Receipt)
		if err != nil {
			return entity.Message{}, errors.New("receipt: invalid receipt")
		}
		m.RecordDelivery(sent, receipt)
	}
	for _, f := range dto.DeliveryFailures {
		if f.Channel == "" || f.Reason == "" {
			return entity.Message{}, errors.New("deliveryFailures: channel and reason are required")
		}
		m.RecordDeliveryFailure(valueobject.DeliveryFailure{Channel: f.Channel, Chat: f.Chat, Reason: f.Reason})
	}
	if len(dto.References) > 0 {
		refs := make([]valueobject.Reference, 0, len(dto.References))
		for _, r := range dto.References {
			ref, err := valueobject.NewReference(r.Kind, r.ID, r.Label, r.URL, r.Start, r.End)
			if err != nil {
				// The domain error can quote the label — message content
				// that must not cross into a public error.
				return entity.Message{}, errors.New("references: invalid reference")
			}
			refs = append(refs, ref)
		}
		if err := m.SetReferences(refs); err != nil {
			// Span errors can quote the reference label — content that
			// must not cross into a public error.
			return entity.Message{}, errors.New("references: invalid reference span")
		}
	}
	if len(dto.Annotations) > 0 {
		anns := make([]valueobject.Annotation, 0, len(dto.Annotations))
		for _, a := range dto.Annotations {
			if _, ok := enum.ParseAnnotationKind(a.Descriptor.Kind.String()); !ok {
				return entity.Message{}, fmt.Errorf("annotations: unknown descriptor kind")
			}
			anns = append(anns, valueobject.Annotation{Marker: a.Marker, Comment: a.Comment, Screenshot: a.Screenshot, Descriptor: a.Descriptor})
		}
		m.SetAnnotations(anns)
	}
	return m, nil
}

// importBindingFallback applies the storage loader's rule: only the two
// missing-binding reasons and the two routing roles are meaningful
// records, or a combo's switch; anything else is not a fallback notice.
func importBindingFallback(n valueobject.BindingFallbackNotice) (valueobject.BindingFallbackNotice, error) {
	if n.Combo != nil {
		if err := n.Combo.Validate(); err != nil {
			return valueobject.BindingFallbackNotice{}, fmt.Errorf("bindingFallback: %w", err)
		}
		return valueobject.BindingFallbackNotice{From: n.From, To: n.To, Combo: n.Combo}, nil
	}
	reason, ok := enum.ParseBindingStatus(n.Reason.String())
	if !ok || (reason != enum.BindingMissingProvider && reason != enum.BindingMissingModel) {
		return valueobject.BindingFallbackNotice{}, errors.New("bindingFallback: unknown reason")
	}
	if n.Role != "threads" && n.Role != "chat" {
		return valueobject.BindingFallbackNotice{}, errors.New("bindingFallback: unknown role")
	}
	return valueobject.BindingFallbackNotice{
		Reason: reason,
		Role:   n.Role,
		From:   n.From,
		To:     n.To,
	}, nil
}

// importParts decodes the ordered assistant parts. A media part's text
// on the wire is the attachment projection, not the stored record — it
// is rebuilt through NewMediaPart so the stored shape comes from the
// entity, never copied from the document.
func importParts(dtos []messagePartDTO) ([]entity.MessagePart, error) {
	parts := make([]entity.MessagePart, 0, len(dtos))
	for i, dto := range dtos {
		atts, err := importAttachments(dto.Attachments)
		if err != nil {
			return nil, fmt.Errorf("parts[%d]: %w", i, err)
		}
		if dto.Kind == entity.MessagePartMedia {
			var wire attachmentDTO
			if err := json.Unmarshal([]byte(dto.Text), &wire); err != nil {
				return nil, fmt.Errorf("parts[%d]: media attachment: %w", i, err)
			}
			a, err := importAttachment(wire)
			if err != nil {
				return nil, fmt.Errorf("parts[%d]: media attachment: %w", i, err)
			}
			parts = append(parts, entity.NewMediaPart(a))
			continue
		}
		parts = append(parts, entity.MessagePart{
			Kind:             dto.Kind,
			Text:             dto.Text,
			ToolCallID:       dto.ToolCallID,
			SteerAttachments: atts,
			SteerInput:       dto.SteerInput,
		})
	}
	return parts, nil
}

// importToolCall rebuilds one call record. Status is the export's
// tri-state: pending carries no result; completed and failed store the
// output text with no latency — the wire never carried one, so none is
// invented. Output attachments and the acp.subagent key family round
// trip; every other optionalContent key stays internal and is not
// accepted from a document.
func importToolCall(dto toolCallDTO) (entity.ToolCall, error) {
	tt, ok := enum.ParseTooltype(dto.Type)
	if !ok {
		return entity.ToolCall{}, errors.New("type: unknown tool type")
	}
	tc, err := entity.NewToolCall(dto.ID, dto.Name, dto.Input, tt)
	if err != nil {
		return entity.ToolCall{}, err
	}
	if dto.CalledAt != nil {
		tc.SetCallAt(*dto.CalledAt)
	} else {
		// The wire omits calledAt when none was recorded; zero keeps it
		// absent rather than the constructor's time.Now().
		tc.SetCallAt(time.Time{})
	}
	switch dto.Status {
	case "pending":
	case "completed", "failed":
		out := ""
		if dto.Output != nil {
			out = *dto.Output
		}
		tc.SetStoredOutput(out, "")
		tc.SetFailed(dto.Status == "failed")
	default:
		return entity.ToolCall{}, errors.New("status: unknown call status")
	}
	atts, err := importAttachments(dto.Attachments)
	if err != nil {
		return entity.ToolCall{}, fmt.Errorf("attachments: %w", err)
	}
	tc.SetOutputAttachments(atts)
	// The export's keys are already the acp.subagent family; SubagentKeys
	// re-applies that rule so nothing outside it is accepted from a
	// document.
	for k, v := range entity.SubagentKeys(dto.Keys) {
		tc.SetOptionalContent(k, v)
	}
	return tc, nil
}

// importAttachments rebuilds stored references. The sha256 pin and the
// derived modality are not part of the wire shape: the pin stays an
// adapter integrity detail the export never carried, and the modality
// is recomputed from the media type.
func importAttachments(dtos []attachmentDTO) ([]valueobject.Attachment, error) {
	atts := make([]valueobject.Attachment, 0, len(dtos))
	for _, dto := range dtos {
		a, err := importAttachment(dto)
		if err != nil {
			return nil, err
		}
		atts = append(atts, a)
	}
	return atts, nil
}

func importAttachment(dto attachmentDTO) (valueobject.Attachment, error) {
	a, err := valueobject.NewAttachment(dto.URI, dto.MediaType)
	if err != nil {
		return valueobject.Attachment{}, err
	}
	a.SetName(dto.Name)
	return a, nil
}

// importUnmarshalError renders a DTO decode failure without echoing the
// document's values: a time.ParseError quotes the offending timestamp
// verbatim, which is content the public error must not carry. Other
// unmarshal errors name Go types and struct fields only.
func importUnmarshalError(field string, err error) error {
	if _, ok := errors.AsType[*time.ParseError](err); ok {
		return fmt.Errorf("import document: %s: invalid timestamp", field)
	}
	return fmt.Errorf("import document: %s: %w", field, err)
}

// importFieldName bounds an arbitrary document key before it is quoted
// into an error: control bytes are dropped and the name is capped, so a
// hostile key cannot smuggle transcript text or flood the response.
func importFieldName(key string) string {
	const max = 64
	clean := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, key)
	if r := []rune(clean); len(r) > max {
		clean = string(r[:max])
	}
	return clean
}
