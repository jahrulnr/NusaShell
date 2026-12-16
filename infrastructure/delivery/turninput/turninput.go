// Package turninput is the one parser for the user-input body turn.send,
// turn.steer, and POST /api/conversations/{id}/inputs share: the payload
// shapes, the strict decode, and the resolution of references, uploads,
// annotations, and recordings into a domain UserInput. Each transport
// renders the resolver's error its own way — a socket error frame or an
// HTTP 400 — but the bytes mean the same thing everywhere.
package turninput

import (
	"bytes"
	"context"
	"encoding/json"
	"io"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/mediacodec"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// Uploads resolves the files an input names to their attachments.
// *appconversation.ConversationApp satisfies it.
type Uploads interface {
	Uploaded(ctx context.Context, ids []string) ([]valueobject.Attachment, error)
	Annotated(ctx context.Context, convID string, in []appconversation.AnnotationInput) ([]valueobject.Annotation, []valueobject.Attachment, error)
	Recorded(ctx context.Context, convID, id string) (*valueobject.RecordingRef, error)
}

// SendPayload carries the picker's per-turn selections beside the text:
// effort is an enum word, provider an aggregator upstream name (empty =
// the provider routes), and environment/workspace bind the room's
// execution target. The selected driver validates the workspace path
// when the job runs.
type SendPayload struct {
	ProviderID  string `json:"providerId"`
	ModelID     string `json:"modelId"`
	Effort      string `json:"effort,omitempty"`
	Upstream    string `json:"upstream,omitempty"`
	Workspace   string `json:"workspace,omitempty"`
	Environment string `json:"environment,omitempty"`
	// Agent runs the turn on a configured external agent instead of the
	// provider; modelId then names the agent's model.
	AgentID string `json:"agentId,omitempty"`
	// PersonaID is the persona a new room starts on; ignored for an
	// existing room, which switches through PATCH /api/conversations/{id}.
	PersonaID string `json:"personaId,omitempty"`
	// FusionID is the fusion a new room leads; the picker already set the
	// runtime to its lead. Ignored for an existing room, which switches
	// through PATCH /api/conversations/{id}.
	FusionID string `json:"fusionId,omitempty"`
	// AgentOptions are the agent's session options picked before the room
	// existed (its mode, for one). An existing room keeps its own, set
	// through PUT /api/conversations/{id}/agent-options.
	AgentOptions valueobject.ConfigSelections `json:"agentOptions,omitempty"`
	// ProjectID opens a new room inside a project; ignored for an
	// existing room.
	ProjectID string `json:"projectId,omitempty"`
	// Studio opens a new room as a direct image, video, speech, or music
	// generation room. Existing rooms ignore it.
	Studio string `json:"studio,omitempty"`
	// StudioOptions replaces the room's capability-checked generation
	// options; absent keeps the room's. It uses the Settings → Models
	// mediaOptions shape.
	StudioOptions *mediacodec.Options `json:"studioOptions,omitempty"`
	// StudioParams replaces the room's call-owned generation fields;
	// absent keeps the room's.
	StudioParams *mediacodec.Params `json:"studioParams,omitempty"`
	// The user input body is shared with turn.steer — send, queue and
	// steer carry the same payload and differ only in timing.
	MessageInputPayload
	// InputID is the client-minted acceptance id POST /inputs requires —
	// the socket commands mint their own and leave it empty.
	InputID string `json:"inputId,omitempty"`
}

// MessageInputPayload is the user-input body shared by turn.send,
// turn.steer, and POST /inputs: text plus the selections, uploads, and
// page marks it carries.
type MessageInputPayload struct {
	Content string `json:"content"`
	// References are the selections made in content, by byte offset.
	References []ReferencePayload `json:"references,omitempty"`
	// Uploads names files stored through POST /api/uploads.
	Uploads []string `json:"uploads,omitempty"`
	// Annotations names picks made through the live view's annotate
	// route; each screenshot rides after the uploads, in order.
	Annotations []AnnotationPayload `json:"annotations,omitempty"`
	// RecordingID names a browser recording to attach; turn.steer
	// rejects it — a recording belongs to a new message.
	RecordingID string `json:"recordingId,omitempty"`
}

type AnnotationPayload struct {
	PickID     string `json:"pickId"`
	Comment    string `json:"comment,omitempty"`
	Screenshot bool   `json:"screenshot,omitempty"`
}

type ReferencePayload struct {
	Kind  string `json:"kind"`
	ID    string `json:"id"`
	Label string `json:"label"`
	// URL is the page a browser_tab selection named; the send-time
	// resolution uses it only when the tab is already gone. Any other
	// kind rejects a non-empty url.
	URL   string `json:"url,omitempty"`
	Start int    `json:"start"`
	End   int    `json:"end"`
}

// InvalidError marks a payload the parser refused — a bad shape or a
// reference span that does not fit the text. Transports render it as a
// client error, never a 5xx.
type InvalidError string

func (e InvalidError) Error() string { return string(e) }

// DecodeSend strictly decodes a turn.send-shaped body — the same bytes
// POST /inputs accepts.
func DecodeSend(raw json.RawMessage) (*SendPayload, error) {
	var payload SendPayload
	if raw == nil || !decodeStrict(raw, &payload) {
		return nil, InvalidError("payload is invalid")
	}
	return &payload, nil
}

// Resolve turns the payload's reference spans, uploads, annotation
// picks, and recording into a domain UserInput: spans are validated
// against the text and every named file resolves through uploads — nil
// rejects inputs that name any.
func Resolve(ctx context.Context, convID string, p MessageInputPayload, uploads Uploads) (valueobject.UserInput, error) {
	in := valueobject.UserInput{Text: p.Content}
	for _, r := range p.References {
		ref, err := valueobject.NewReference(r.Kind, r.ID, r.Label, r.URL, r.Start, r.End)
		if err != nil {
			return in, InvalidError("payload.references: " + err.Error())
		}
		in.References = append(in.References, ref)
	}
	if err := valueobject.CheckReferences(in.Text, in.References); err != nil {
		return in, InvalidError("payload.references: " + err.Error())
	}
	if len(p.Uploads) > 0 {
		if uploads == nil {
			return in, InvalidError("this server takes no uploads")
		}
		attachments, err := uploads.Uploaded(ctx, p.Uploads)
		if err != nil {
			return in, InvalidError("payload.uploads: " + err.Error())
		}
		in.Attachments = append(in.Attachments, attachments...)
	}
	if len(p.Annotations) > 0 {
		if uploads == nil {
			return in, InvalidError("this server takes no annotations")
		}
		inputs := make([]appconversation.AnnotationInput, 0, len(p.Annotations))
		for _, a := range p.Annotations {
			inputs = append(inputs, appconversation.AnnotationInput{PickID: a.PickID, Comment: a.Comment, Screenshot: a.Screenshot})
		}
		anns, shots, err := uploads.Annotated(ctx, convID, inputs)
		if err != nil {
			return in, InvalidError("payload.annotations: " + err.Error())
		}
		in.Annotations = anns
		in.Attachments = append(in.Attachments, shots...)
	}
	if p.RecordingID != "" {
		if uploads == nil {
			return in, InvalidError("this server takes no recordings")
		}
		rec, err := uploads.Recorded(ctx, convID, p.RecordingID)
		if err != nil {
			return in, InvalidError("payload.recordingId: " + err.Error())
		}
		in.Recording = rec
	}
	return in, nil
}

func decodeStrict(raw json.RawMessage, v any) bool {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return false
	}
	var extra any
	return dec.Decode(&extra) == io.EOF
}
