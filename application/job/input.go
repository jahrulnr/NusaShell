package job

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// InputDoc is the durable replay document an accepted input carries
// (ADR-0006 §2): everything a later drain needs to run the submission as
// the owner sent it — the per-turn selections of SendOptions, minus the
// transport-ephemeral fields (live turn, steering mailbox, the
// accepted-record pointer) that cannot survive a restart. Provenance
// pointers ride along so a replayed relay, event, or handoff renders its
// head the same way. Kind separates a send's document from a steer's:
// a steer replayed after its target turn is gone runs as a send carrying
// the same words and selections.
type InputDoc struct {
	Kind        string           `json:"kind"` // "send" | "steer"
	ProviderID  string           `json:"providerId,omitempty"`
	ModelID     string           `json:"modelId,omitempty"`
	Effort      enum.Effort      `json:"effort,omitempty"`
	Upstream    string           `json:"upstream,omitempty"`
	Workspace   string           `json:"workspace,omitempty"`
	Environment enum.Environment `json:"environment,omitempty"`
	// EnvironmentTargetID is the stored execution target the binding
	// names — an SSH target's id. Absent on documents accepted before
	// targets existed.
	EnvironmentTargetID string                       `json:"environmentTargetId,omitempty"`
	Project             string                       `json:"project,omitempty"`
	Agent               string                       `json:"agent,omitempty"`
	Studio              enum.ModelType               `json:"studio,omitempty"`
	StudioOptions       *valueobject.MediaOptions    `json:"studioOptions,omitempty"`
	StudioParams        *valueobject.StudioParams    `json:"studioParams,omitempty"`
	Persona             string                       `json:"persona,omitempty"`
	Fusion              string                       `json:"fusion,omitempty"`
	SidekickOf          string                       `json:"sidekickOf,omitempty"`
	CriticOf            string                       `json:"criticOf,omitempty"`
	Title               string                       `json:"title,omitempty"`
	LabelBase           string                       `json:"labelBase,omitempty"`
	AgentOptions        valueobject.ConfigSelections `json:"agentOptions,omitempty"`
	SystemPayload       bool                         `json:"systemPayload,omitempty"`
	Origin              valueobject.TurnOrigin       `json:"origin"`
	// InputOrigin is where the input's words came from when it differs
	// from the turn's own — a web steer rescued into the next turn. ""
	// keeps the turn's origin.
	InputOrigin enum.TurnOriginKind      `json:"inputOrigin,omitempty"`
	References  []InputReference         `json:"references,omitempty"`
	Annotations []valueobject.Annotation `json:"annotations,omitempty"`
	Relay       *valueobject.Relay       `json:"relay,omitempty"`
	Event       *valueobject.SystemEvent `json:"event,omitempty"`
	Handoff     *valueobject.Handoff     `json:"handoff,omitempty"`
	Dispatch    *valueobject.Dispatch    `json:"dispatch,omitempty"`
	Chat        *valueobject.ChatSource  `json:"chat,omitempty"`
	Attachments []InputAttachment        `json:"attachments,omitempty"`
}

// InputProvenance is the sender a queued input will be stored with: the
// user type and the records, read from the replay document.
type InputProvenance struct {
	UserType string
	Relay    *valueobject.Relay
	Event    *valueobject.SystemEvent
	Handoff  *valueobject.Handoff
	Dispatch *valueobject.Dispatch
	Chat     *valueobject.ChatSource
}

// ProvenanceFromPayload reads the sender records off a stored replay
// document. A document that cannot be read names no sender.
func ProvenanceFromPayload(payload string) InputProvenance {
	var doc InputDoc
	if json.Unmarshal([]byte(payload), &doc) != nil {
		return InputProvenance{}
	}
	in := valueobject.UserInput{Relay: doc.Relay, Event: doc.Event, Handoff: doc.Handoff, Dispatch: doc.Dispatch, Chat: doc.Chat, SystemPayload: doc.SystemPayload}
	out := InputProvenance{Relay: doc.Relay, Event: doc.Event, Handoff: doc.Handoff, Dispatch: doc.Dispatch, Chat: doc.Chat}
	if t := in.UserType(); t != "" {
		out.UserType = t.String()
	}
	return out
}

// InputReference is the stored form of one content reference —
// valueobject.Reference keeps its fields unexported, so the document
// carries the wire shape and rebuilds through NewReference. url and live
// are the browser_tab send-time resolution; both stay absent on every
// other kind and on references accepted before the fields existed.
type InputReference struct {
	Kind  string `json:"kind"`
	ID    string `json:"id"`
	Label string `json:"label"`
	// URL and Live are the browser_tab send-time resolution; Skills is
	// the ticket send-time resolution. All stay absent on every other
	// kind and on references accepted before the fields existed.
	URL    string   `json:"url,omitempty"`
	Live   bool     `json:"live,omitempty"`
	Skills []string `json:"skills,omitempty"`
	Start  int      `json:"start"`
	End    int      `json:"end"`
}

func inputReferences(in []valueobject.Reference) []InputReference {
	if len(in) == 0 {
		return nil
	}
	out := make([]InputReference, 0, len(in))
	for _, r := range in {
		out = append(out, InputReference{Kind: r.Kind().String(), ID: r.ID(), Label: r.Label(), URL: r.URL(), Live: r.Live(), Skills: r.Skills(), Start: r.Start(), End: r.End()})
	}
	return out
}

func docReferences(in []InputReference) ([]valueobject.Reference, error) {
	if len(in) == 0 {
		return nil, nil
	}
	out := make([]valueobject.Reference, 0, len(in))
	for _, r := range in {
		ref, err := valueobject.NewReference(r.Kind, r.ID, r.Label, r.URL, r.Start, r.End)
		if err != nil {
			return nil, err
		}
		if ref.Kind() == enum.ReferenceBrowserTab {
			ref = ref.WithBrowserTab(r.URL, r.Live)
		}
		ref = ref.WithSkills(r.Skills)
		out = append(out, ref)
	}
	return out, nil
}

// Refs rebuilds the document's stored reference spans; a corrupt
// document fails the replay rather than silently dropping the owner's
// marks.
func (d InputDoc) Refs() ([]valueobject.Reference, error) {
	return docReferences(d.References)
}

// ResolveBrowserTabReferences stamps each browser_tab selection with its
// send-time resolution: the URL of the tab the thread's browser still
// holds under that id, marked live; a tab that is gone — or a browser
// that never ran — keeps the URL the client sent, marked closed. The
// send is never refused for a stale tab and the active tab is untouched.
func (d Deps) ResolveBrowserTabReferences(convID string, refs []valueobject.Reference) []valueobject.Reference {
	var tabs []dservice.BrowserTab
	listed := false
	for i, r := range refs {
		if r.Kind() != enum.ReferenceBrowserTab {
			continue
		}
		if !listed {
			listed = true
			if d.Browser != nil {
				tabs = d.Browser.Tabs(convID)
			}
		}
		url, live := r.URL(), false
		for _, t := range tabs {
			if t.ID != "" && t.ID == r.ID() {
				url, live = t.URL, true
				break
			}
		}
		refs[i] = r.WithBrowserTab(url, live)
	}
	return refs
}

// ResolveTicketSkills stamps each ticket selection with the skills its
// body asks the model to read: the ticket's "## Relevant skills" names,
// filtered to the room's catalog, behind "board". The catalog is the same
// one the turn's skills hydration lists, resolved against the room's
// workspace — conv is the room's live aggregate when the caller holds it
// (a send binds the workspace before the message is written); nil loads
// the stored room, and workspace — the send's workspace pick — covers a
// room that does not exist yet (a deferred accept). A ticket that cannot
// be read, a missing board, or a catalog that fails to list degrades to
// board-only or nothing; the send is never refused.
func (d Deps) ResolveTicketSkills(ctx context.Context, convID string, conv *aggregate.Conversation, workspace string, refs []valueobject.Reference) []valueobject.Reference {
	tickets := false
	for _, r := range refs {
		if r.Kind() == enum.ReferenceTicket {
			tickets = true
			break
		}
	}
	if !tickets {
		return refs
	}
	dir := workspace
	if conv == nil && d.Convs != nil {
		conv, _ = d.Convs.Load(ctx, convID)
	}
	if conv != nil {
		dir = conv.HostWorkspace()
		if driver, ok := d.Environments[conv.Environment()]; ok && driver != nil && dir == "" {
			dir = driver.FallbackRoot()
		}
	}
	available := func(string) bool { return false }
	// Ticket skill hints name skills the room's catalog could serve; a room
	// on another machine has no project, so the hints resolve against this
	// machine's catalog — the local environment's.
	if local, ok := d.Environments[enum.EnvironmentLocal]; ok && local != nil {
		if store := local.Skills(); store != nil {
			if catalog, err := store.List(ctx, dir); err != nil {
				if d.Log != nil {
					d.Log.Warn("ticket skill hints: catalog read failed", "conversation", convID, "error", err)
				}
			} else {
				names := make(map[string]bool, len(catalog.Skills))
				for _, s := range catalog.Skills {
					names[s.Name] = true
				}
				available = func(name string) bool { return names[name] }
			}
		}
	}
	for i, r := range refs {
		if r.Kind() != enum.ReferenceTicket {
			continue
		}
		var body string
		if d.Board != nil {
			if t, err := d.Board.GetTicket(ctx, r.ID()); err != nil {
				if d.Log != nil {
					d.Log.Debug("ticket skill hints: ticket read failed", "conversation", convID, "ticket", r.ID(), "error", err)
				}
			} else if t != nil {
				body = t.Body()
			}
		}
		refs[i] = r.WithSkills(dservice.TicketSkills(dservice.TicketRelevantSkills(body), available))
	}
	return refs
}

// InputAttachment is the stored form of one attachment reference — the
// fields a replay needs to rebuild the value object exactly.
type InputAttachment struct {
	URI       string `json:"uri"`
	MediaType string `json:"mediaType"`
	Name      string `json:"name,omitempty"`
	SHA256    string `json:"sha256,omitempty"`
}

func inputAttachments(in []valueobject.Attachment) []InputAttachment {
	if len(in) == 0 {
		return nil
	}
	out := make([]InputAttachment, 0, len(in))
	for _, a := range in {
		out = append(out, InputAttachment{URI: a.URI(), MediaType: a.MediaType(), Name: a.Name(), SHA256: a.SHA256()})
	}
	return out
}

// OwnerInputPayload builds the replay document for a send's acceptance.
func OwnerInputPayload(j *Send) InputDoc {
	return InputDoc{
		Kind:                "send",
		ProviderID:          j.ProviderID,
		ModelID:             j.ModelID,
		Effort:              j.Opts.Effort,
		Upstream:            j.Opts.Upstream,
		Workspace:           j.Opts.Workspace,
		Environment:         j.Opts.Environment,
		EnvironmentTargetID: j.Opts.EnvironmentTargetID,
		Project:             j.Opts.Project,
		Agent:               j.Opts.Agent,
		Studio:              j.Opts.Studio,
		StudioOptions:       j.Opts.StudioOptions,
		StudioParams:        j.Opts.StudioParams,
		Persona:             j.Opts.Persona,
		Fusion:              j.Opts.Fusion,
		SidekickOf:          j.Opts.Marks.SidekickOf,
		CriticOf:            j.Opts.Marks.CriticOf,
		Title:               j.Opts.Title,
		LabelBase:           j.Opts.LabelBase,
		AgentOptions:        j.Opts.AgentOptions,
		SystemPayload:       j.Opts.SystemPayload,
		Origin:              j.Opts.Origin,
		InputOrigin:         j.Opts.InputOrigin,
		References:          inputReferences(j.Opts.References),
		Annotations:         j.Opts.Annotations,
		Relay:               j.Opts.Relay,
		Event:               j.Opts.Event,
		Handoff:             j.Opts.Handoff,
		Dispatch:            j.Opts.Dispatch,
		Chat:                j.Opts.Chat,
		Attachments:         inputAttachments(j.Attachments),
	}
}

// SteerInputPayload builds the replay document for a steer's acceptance —
// the input's selections and provenance; its text lives on the record.
func SteerInputPayload(in *valueobject.UserInput) InputDoc {
	return InputDoc{
		Kind:        "steer",
		InputOrigin: in.Origin,
		References:  inputReferences(in.References),
		Annotations: in.Annotations,
		Relay:       in.Relay,
		Event:       in.Event,
		Handoff:     in.Handoff,
		Dispatch:    in.Dispatch,
		Chat:        in.Chat,
		Attachments: inputAttachments(in.Attachments),
	}
}

// AcceptOwnerInput commits the durable acceptance record for one owner
// submission — ADR-0006 §1: the record exists before any ack (HTTP
// response, steer_ack, queued frame) may leave. It returns the inputId
// the acceptance carries and whether this call created the record —
// created=false is a dedupe hit on inputId+payload; "" inputId means this
// composition wires no queue, which accepts nothing and runs the turn
// unrecorded.
//
// inputId is caller-stable when the transport issued one (a steer's
// request id, the queue endpoint's client id); otherwise one is minted
// here. The room's generation is resolved at accept time — a room that
// does not exist yet fails with a not-found the caller turns into a
// job-side deferred accept.
func (d Deps) AcceptOwnerInput(ctx context.Context, convID string, origin valueobject.TurnOrigin, targetTurnID string, in valueobject.UserInput, payload any) (string, bool, error) {
	if d.Inputs == nil || d.Convs == nil {
		return "", false, nil
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", false, apperror.New(500, "encode accepted input", err)
	}
	inputID := in.InputID
	if inputID == "" {
		id, err := valueobject.NewID("in", "")
		if err != nil {
			return "", false, err
		}
		inputID = id.String()
	}
	generation, err := d.Convs.RoomGeneration(ctx, convID)
	if err != nil {
		return "", false, err
	}
	kind := "app"
	if norm, ok := origin.Normalized(); ok {
		kind = norm.Kind.String()
	}
	// Attachment references only — upload and pick ids, never bytes. A
	// data: URI is inline content, not a reference, so it cannot be one.
	refs := make([]string, 0, len(in.Attachments))
	for _, a := range in.Attachments {
		if uri := a.URI(); uri != "" && !strings.HasPrefix(uri, "data:") {
			refs = append(refs, uri)
		}
	}
	rec, err := entity.NewAcceptedInput(inputID, convID, generation, kind, targetTurnID, in.Text, string(body), refs, time.Now().UTC())
	if err != nil {
		return "", false, apperror.New(400, "invalid accepted input", err)
	}
	stored, created, err := d.Inputs.Accept(ctx, rec)
	if err != nil {
		// The queue's refusals are domain sentinels; this is the one
		// funnel every acceptance crosses, so the protocol answers —
		// 409 conflict, 410 recalled, 429 full — are decided here, once,
		// for the REST queue, the socket's steer, and the send paths
		// alike. The sentinel stays the cause, so errors.Is still finds it.
		switch {
		case errors.Is(err, entity.ErrInputConflict):
			return "", false, apperror.New(409, "accepted input conflicts with a different payload", err)
		case errors.Is(err, entity.ErrInputRecalled):
			return "", false, apperror.New(410, "accepted input was recalled", err)
		case errors.Is(err, entity.ErrQueueFull):
			return "", false, apperror.New(429, "accepted input queue full", err)
		}
		return "", false, err
	}
	return stored.InputID(), created, nil
}
