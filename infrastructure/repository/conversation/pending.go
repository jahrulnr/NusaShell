package repoconversation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	repo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// pendingFile parks a room's runtime and session-option picks beside its record.
// A turn saves the whole conversation when it ends, so a pick kept inside the
// record would be overwritten by the turn that was already running when the
// owner made it — the file has no such owner and survives until a turn takes it.
const pendingFile = "pending-selection.json"

// SavePendingSelection writes the merged selection: what already waits plus what
// the caller just picked, last pick winning per field. The read and the write
// share the store lock, so two picks arriving together cannot drop one another.
func (r *ConversationRepository) SavePendingSelection(ctx context.Context, convID string, sel repo.PendingSelection) error {
	if err := validID(convID); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	unlock, err := r.lockStore()
	if err != nil {
		return err
	}
	defer unlock()

	dir := r.convDir(convID)
	if _, err := os.Stat(filepath.Join(dir, metaFile)); errors.Is(err, os.ErrNotExist) {
		return apperror.NewNotFoundError("conversation "+convID, err)
	} else if err != nil {
		return err
	}
	stored, _, err := readPending(dir)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(mergeSelection(stored, sel))
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(dir, pendingFile), raw, 0o600)
}

// PendingSelection reads the parked selection, false when the room waits for
// nothing.
func (r *ConversationRepository) PendingSelection(ctx context.Context, convID string) (repo.PendingSelection, bool, error) {
	if err := validID(convID); err != nil {
		return repo.PendingSelection{}, false, err
	}
	if err := ctx.Err(); err != nil {
		return repo.PendingSelection{}, false, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	sel, ok, err := readPending(r.convDir(convID))
	if err != nil {
		if apperror.As(err).StatusCode() == apperror.StatusNotFound {
			return repo.PendingSelection{}, false, nil
		}
		return repo.PendingSelection{}, false, err
	}
	return sel, ok, nil
}

// ClearPendingSelection drops the parked selection a turn consumed — and only
// that one. A pick parked while the turn ran has a newer acceptedAt: it waits for
// its own turn, so the file stays.
func (r *ConversationRepository) ClearPendingSelection(ctx context.Context, convID string, acceptedAt time.Time) error {
	if err := validID(convID); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	dir := r.convDir(convID)
	stored, ok, err := readPending(dir)
	if err != nil {
		return err
	}
	if ok && !acceptedAt.IsZero() && !stored.AcceptedAt.Equal(acceptedAt) {
		// A newer pick is waiting: it was never applied by this turn.
		return nil
	}
	if err := os.Remove(filepath.Join(dir, pendingFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// SupersedePendingSelection drops exactly the fields an explicit idle pick
// just applied — a parked older generation of those fields must never fold
// over the newer value at the next turn. Fields the pick does not cover stay
// parked with their notice channel intact. The file's generation is kept, so
// a turn that already consumed the older generation still clears by the same
// acceptedAt. cover mirrors what was applied: a runtime binding covers the
// agent/provider fields, a non-nil effort or upstream its own, and optionKeys
// name the session-option entries the pick set.
func (r *ConversationRepository) SupersedePendingSelection(ctx context.Context, convID string, cover repo.Covered) error {
	if err := validID(convID); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	unlock, err := r.lockStore()
	if err != nil {
		return err
	}
	defer unlock()
	dir := r.convDir(convID)
	stored, ok, err := readPending(dir)
	if err != nil || !ok {
		return err
	}
	if cover.Runtime {
		stored.Binding = nil
	}
	if cover.Effort {
		stored.Effort = nil
	}
	if cover.Upstream {
		stored.Upstream = nil
	}
	if cover.Persona {
		stored.Persona = nil
	}
	if cover.Fusion {
		stored.Fusion = nil
	}
	for _, k := range cover.Options {
		delete(stored.Options, k)
	}
	if stored.Empty() {
		if err := os.Remove(filepath.Join(dir, pendingFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	raw, err := json.Marshal(stored)
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(dir, pendingFile), raw, 0o600)
}

// readPending decodes one room directory's parked selection. A missing file is
// not an error; a corrupt one is — a pick nobody can read must be said out loud,
// never silently dropped.
func readPending(dir string) (repo.PendingSelection, bool, error) {
	raw, err := os.ReadFile(filepath.Join(dir, pendingFile))
	if errors.Is(err, os.ErrNotExist) {
		return repo.PendingSelection{}, false, nil
	}
	if err != nil {
		return repo.PendingSelection{}, false, err
	}
	var sel repo.PendingSelection
	if err := json.Unmarshal(raw, &sel); err != nil {
		return repo.PendingSelection{}, false, fmt.Errorf("pending selection corrupt: %w", err)
	}
	return sel, true, nil
}

// mergeSelection folds a new pick into what already waits: one runtime wins
// whole (an agent clears the provider pair and the reverse — a room runs one or
// the other), effort and upstream replace their own value, and options merge by
// id so a later pick for the same option wins.
func mergeSelection(stored, next repo.PendingSelection) repo.PendingSelection {
	out := stored
	if !next.AcceptedAt.IsZero() {
		out.AcceptedAt = next.AcceptedAt
	}
	if next.Binding != nil && !next.Binding.IsZero() {
		// One target replaces the other whole. The constructors already
		// refused a mix, so the merge does not inspect identifiers.
		b := *next.Binding
		out.Binding = &b
	}
	if next.Effort != nil {
		out.Effort = next.Effort
	}
	if next.Upstream != nil {
		out.Upstream = next.Upstream
	}
	if next.Persona != nil {
		out.Persona = next.Persona
	}
	if next.Fusion != nil {
		out.Fusion = next.Fusion
	}
	if len(next.Options) > 0 {
		merged := make(map[string]string, len(out.Options)+len(next.Options))
		maps.Copy(merged, out.Options)
		maps.Copy(merged, next.Options)
		out.Options = merged
	}
	return out
}

// relayRecord is the stored provenance of a relayed prompt: the sender, and the
// name it held when the prompt was written. Plain strings, empty when unknown.
type relayRecord struct {
	ID       string `json:"id"`
	Label    string `json:"label,omitempty"`
	Title    string `json:"title,omitempty"`
	Resident bool   `json:"resident,omitempty"`
}

// relayOf answers the record for a message's provenance, nil when it carries
// none.
func relayOf(r valueobject.Relay) *relayRecord {
	if r.ID == "" {
		return nil
	}
	return &relayRecord{ID: r.ID, Label: r.Label, Title: r.Title, Resident: r.Resident}
}

// eventRecord is the stored provenance of a system event line.
type eventRecord struct {
	Key      string `json:"key,omitempty"`
	Source   string `json:"source"`
	Severity string `json:"severity"`
	Title    string `json:"title,omitempty"`
}

// eventOf answers the record for a message's system event, nil when it
// carries none.
func eventOf(e valueobject.SystemEvent) *eventRecord {
	if !e.Set() {
		return nil
	}
	return &eventRecord{Key: e.Key, Source: e.Source, Severity: e.Severity.String(), Title: e.Title}
}

// heartbeatRecord is the stored provenance of a heartbeat report line.
type heartbeatRecord struct {
	Room    string `json:"room"`
	Run     string `json:"run"`
	Routine bool   `json:"routine,omitempty"`
}

// heartbeatOf answers the record for a message's heartbeat reference, nil
// when it carries none.
func heartbeatOf(h valueobject.HeartbeatRef) *heartbeatRecord {
	if !h.Set() {
		return nil
	}
	return &heartbeatRecord{Room: h.Room, Run: h.Run, Routine: h.Routine}
}

// handoffRecord is the stored provenance of a fusion lead's brief.
type handoffRecord struct {
	Kind       string `json:"kind"`
	ID         string `json:"id,omitempty"`
	Label      string `json:"label,omitempty"`
	Title      string `json:"title,omitempty"`
	Checkpoint string `json:"checkpoint,omitempty"`
}

// handoffOf answers the record for a message's handoff, nil when it carries
// none.
func handoffOf(h valueobject.Handoff) *handoffRecord {
	if !h.Set() {
		return nil
	}
	rec := &handoffRecord{Kind: h.Kind.String(), ID: h.ID, Label: h.Label, Title: h.Title}
	if h.Checkpoint != "" {
		rec.Checkpoint = h.Checkpoint.String()
	}
	return rec
}

func dispatchOf(d valueobject.Dispatch) *valueobject.Dispatch {
	if !d.Set() {
		return nil
	}
	return &d
}

// checkpointAnchorRecord is what a compaction checkpoint carries forward by
// code: the requests the room was given and the last open plan.
type checkpointAnchorRecord struct {
	Requests []string         `json:"requests,omitempty"`
	Omitted  int              `json:"omitted,omitempty"`
	Plan     []planStepRecord `json:"plan,omitempty"`
}

type planStepRecord struct {
	Step   string `json:"step"`
	Status string `json:"status"`
}

// checkpointAnchorOf answers the record for a message's checkpoint anchor,
// nil when it carries none.
func checkpointAnchorOf(a valueobject.CheckpointAnchor) *checkpointAnchorRecord {
	if !a.Set() {
		return nil
	}
	rec := &checkpointAnchorRecord{Requests: a.Requests, Omitted: a.Omitted}
	for _, s := range a.Plan {
		rec.Plan = append(rec.Plan, planStepRecord{Step: s.Step, Status: s.Status})
	}
	return rec
}

// chatRecord is the stored provenance of a line a linked chat delivered.
type chatRecord struct {
	Channel string `json:"channel"`
	Sender  string `json:"sender,omitempty"`
	Owner   bool   `json:"owner,omitempty"`
	Quote   string `json:"quote,omitempty"`
	Lost    int    `json:"lost,omitempty"`
	// Actor is the verified sender identity the channel asserted. It is
	// authorization input for a later turn, never display data.
	Actor *valueobject.ChannelActor `json:"actor,omitempty"`
}

// chatOf answers the record for a message's chat source, nil when it carries
// none.
func chatOf(c valueobject.ChatSource) *chatRecord {
	if !c.Set() {
		return nil
	}
	return &chatRecord{Channel: c.Channel, Sender: c.Sender, Owner: c.Owner, Quote: c.Quote, Lost: c.Lost, Actor: c.Actor}
}

// bindingEndpointRecord is one endpoint inside the fallback notice record.
type bindingEndpointRecord struct {
	AgentID    string `json:"agentId,omitempty"`
	ProviderID string `json:"providerId,omitempty"`
	ModelID    string `json:"modelId,omitempty"`
}

// bindingFallbackRecord is the stored routing provenance of one fallback turn.
type bindingFallbackRecord struct {
	Reason string                   `json:"reason,omitempty"`
	Role   string                   `json:"role,omitempty"`
	From   bindingEndpointRecord    `json:"from"`
	To     bindingEndpointRecord    `json:"to"`
	Combo  *valueobject.ComboSwitch `json:"combo,omitempty"`
}

func endpointRecord(e valueobject.BindingEndpoint) bindingEndpointRecord {
	return bindingEndpointRecord{AgentID: e.AgentID, ProviderID: e.ProviderID, ModelID: e.ModelID}
}

// guardFeedbackOf answers the record for a message's guard denial, nil when it
// carries none.
func guardFeedbackOf(m entity.Message) *valueobject.GuardFeedback {
	f, ok := m.GuardFeedback()
	if !ok {
		return nil
	}
	return &f
}

// bindingFallbackOf answers the record for a message's fallback provenance,
// nil when it carries none.
func bindingFallbackOf(m entity.Message) *bindingFallbackRecord {
	f, ok := m.BindingFallback()
	if !ok {
		return nil
	}
	return &bindingFallbackRecord{Reason: f.Reason.String(), Role: f.Role, From: endpointRecord(f.From), To: endpointRecord(f.To), Combo: f.Combo}
}
