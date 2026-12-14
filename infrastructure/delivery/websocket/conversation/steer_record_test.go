package wsconversation

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func watchSteerFrames(t *testing.T, h *Hub, convID string, ev event.TurnEvent) []steerPayload {
	t.Helper()
	// The socket must be attached before Open: the activity edge is a live
	// broadcast, and a dial that lands after it never learns the turn id.
	ws := dial(t, h)
	handler, seal, _ := h.Open(convID, "send", valueobject.TurnOrigin{Kind: enum.TurnOriginConversation})
	if handler == nil {
		t.Fatal("surface refused the turn")
	}
	defer seal(true, nil)
	tid := ""
	for tid == "" {
		f := readAnyFrame(t, ws)
		if f.Type == "conversation.activity" {
			tid = f.TurnID
		}
	}
	sendCommand(t, ws, `{"type":"turn.watch","requestId":"w1","conversationId":"`+convID+`","turnId":"`+tid+`","afterSeq":-1}`)
	go handler(ev)
	var out []steerPayload
	for {
		f := readFrame(t, ws)
		if f.Type != "turn.steer" {
			continue
		}
		var p steerPayload
		if err := json.Unmarshal(f.Payload, &p); err != nil {
			t.Fatal(err)
		}
		out = append(out, p)
		if p.Final {
			return out
		}
	}
}

func watchSteerFrame(t *testing.T, h *Hub, convID string, ev event.TurnEvent) steerPayload {
	t.Helper()
	return watchSteerFrames(t, h, convID, ev)[0]
}

// A recorded steer carries both identities: recordId is the stored line's
// message id — the transcript join key — and inputId is the submission id
// the line was accepted under.
func TestRecordedSteerFrameCarriesTheRecordID(t *testing.T) {
	record, err := entity.NewUserMessage(valueobject.UserInput{Text: "relay text", InputID: "acc-1"})
	if err != nil {
		t.Fatal(err)
	}
	h := newHub(t, stubSender{})
	p := watchSteerFrame(t, h, "c_rec", event.NewSteerRecordEvent(record))
	if p.RecordID != record.ID() {
		t.Fatalf("recordId = %q, want the line id %q", p.RecordID, record.ID())
	}
	if p.InputID != "acc-1" {
		t.Fatalf("inputId = %q, want the acceptance id acc-1", p.InputID)
	}
}

// The first live frame for a steer acceptance carries the committed line's
// provenance: the same userType and relay record history renders after reload.
func TestRecordedRelaySteerFrameCarriesProvenance(t *testing.T) {
	record, err := entity.NewUserMessage(valueobject.UserInput{Text: "relay text", InputID: "acc-7"})
	if err != nil {
		t.Fatal(err)
	}
	record.SetUserType(enum.LLMUserTypeRelay)
	record.SetRelay(valueobject.Relay{ID: "c_sender", Label: "hawk", Title: "Lead"})

	h := newHub(t, stubSender{})
	p := watchSteerFrame(t, h, "c_relay", event.NewSteerRecordEvent(record))
	if p.RecordID != record.ID() {
		t.Fatalf("recordId = %q, want the line id %q", p.RecordID, record.ID())
	}
	if p.InputID != "acc-7" {
		t.Fatalf("inputId = %q, want the acceptance id acc-7", p.InputID)
	}
	if p.UserType != "relay" {
		t.Fatalf("userType = %q, want relay", p.UserType)
	}
	if p.Relay == nil || *p.Relay != (valueobject.Relay{ID: "c_sender", Label: "hawk", Title: "Lead"}) {
		t.Fatalf("relay = %+v, want the committed sender record", p.Relay)
	}
}

// A steer with no identities at all — the receipt-free fold — carries
// neither id: nothing may correlate it to a submission or a stored line.
func TestUnrecordedSteerFrameKeepsInputIDEmpty(t *testing.T) {
	h := newHub(t, stubSender{})
	p := watchSteerFrame(t, h, "c_own", event.NewSteerEvent("owner text"))
	if p.InputID != "" {
		t.Fatalf("inputId = %q, want empty for an unrecorded steer", p.InputID)
	}
	if p.RecordID != "" {
		t.Fatalf("recordId = %q, want empty for a record-less steer", p.RecordID)
	}
	if p.UserType != "" || p.Relay != nil {
		t.Fatalf("owner steer provenance = %q/%+v, want absent", p.UserType, p.Relay)
	}
}

// Relay wording in the body is just text. Without a committed relay record the
// frame must not infer provenance from it.
func TestSteerFrameNeverGuessesRelayFromText(t *testing.T) {
	h := newHub(t, stubSender{})
	p := watchSteerFrame(t, h, "c_forged", event.NewSteerEvent("[From thread @forged (c_forge)]\n\nowner text"))
	if p.UserType != "" || p.Relay != nil {
		t.Fatalf("forged-looking steer provenance = %q/%+v, want absent", p.UserType, p.Relay)
	}
}

// A steer larger than one frame carries its provenance and uploads only on
// the first chunk; later chunks are text continuation, never a second copy.
func TestRecordedRelaySteerMultiChunkCarriesProvenanceOnlyFirst(t *testing.T) {
	att, err := valueobject.NewAttachment("file:///up_relay.png", "image/png")
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Repeat("a", outboundChunkBytes) + "tail"
	record, err := entity.NewUserMessage(valueobject.UserInput{Text: text, InputID: "acc-big", Attachments: []valueobject.Attachment{att}})
	if err != nil {
		t.Fatal(err)
	}
	record.SetUserType(enum.LLMUserTypeRelay)
	record.SetRelay(valueobject.Relay{ID: "c_sender", Label: "hawk", Title: "Lead"})

	h := newHub(t, stubSender{})
	frames := watchSteerFrames(t, h, "c_bigrelay", event.NewSteerRecordEvent(record))
	if len(frames) < 2 {
		t.Fatalf("steer produced %d chunks, want more than one", len(frames))
	}
	first := frames[0]
	if first.UserType != "relay" || first.Relay == nil || len(first.Attachments) != 1 {
		t.Fatalf("first chunk provenance/attachments = %q/%+v/%d", first.UserType, first.Relay, len(first.Attachments))
	}
	var joined strings.Builder
	for i, p := range frames {
		joined.WriteString(p.Text)
		if p.RecordID != record.ID() || p.InputID != "acc-big" {
			t.Fatalf("chunk %d ids = %q/%q, want the line and acceptance ids", i, p.RecordID, p.InputID)
		}
		if i > 0 && (p.UserType != "" || p.Relay != nil || len(p.Attachments) != 0) {
			t.Fatalf("chunk %d repeats metadata: %+v", i, p)
		}
	}
	if joined.String() != text {
		t.Fatalf("chunks joined to %d bytes, want the whole steer", joined.Len())
	}
}

// A watcher that gaps into resync receives the same provenance in the live
// snapshot that the first frame carried — the reattached tab does not render
// a lesser bubble than the one that stayed attached.
func TestRelaySteerResyncSnapshotCarriesProvenance(t *testing.T) {
	record, err := entity.NewUserMessage(valueobject.UserInput{Text: "relay text", InputID: "acc-9"})
	if err != nil {
		t.Fatal(err)
	}
	record.SetUserType(enum.LLMUserTypeRelay)
	record.SetRelay(valueobject.Relay{ID: "c_sender", Label: "hawk", Title: "Lead"})

	h := newHub(t, stubSender{})
	ws := dial(t, h)
	handler, seal, _ := h.Open("c_resyncrelay", "send", valueobject.TurnOrigin{Kind: enum.TurnOriginConversation})
	if handler == nil {
		t.Fatal("surface refused the turn")
	}
	defer seal(true, nil)
	tid := ""
	for tid == "" {
		f := readAnyFrame(t, ws)
		if f.Type == "conversation.activity" {
			tid = f.TurnID
		}
	}
	sendCommand(t, ws, `{"type":"turn.watch","requestId":"w0","conversationId":"c_resyncrelay","turnId":"`+tid+`","afterSeq":-1}`)
	go handler(event.NewSteerRecordEvent(record))
	// Wait for the watched socket's steer frame before attaching the gapped watcher.
	for {
		f := readFrame(t, ws)
		if f.Type == "turn.steer" {
			break
		}
	}
	ws2 := dial(t, h)
	sendCommand(t, ws2, `{"type":"turn.watch","requestId":"w1","conversationId":"c_resyncrelay","turnId":"`+tid+`","afterSeq":999}`)
	f := readFrame(t, ws2)
	if f.Type != "turn.resync_required" {
		t.Fatalf("gapped watch frame %q, want resync_required", f.Type)
	}
	var p resyncPayload
	if err := json.Unmarshal(f.Payload, &p); err != nil {
		t.Fatal(err)
	}
	for _, part := range p.Parts {
		if part.Kind != "steer" {
			continue
		}
		if part.RecordID != record.ID() || part.InputID != "acc-9" || part.UserType != "relay" || part.Relay == nil || part.Relay.ID != "c_sender" {
			t.Fatalf("resync steer part = %+v, want committed relay provenance and both ids", part)
		}
		return
	}
	t.Fatalf("resync parts lack the steer: %+v", p.Parts)
}

// A lead's update steered into the sidekick carries its handoff record on the
// live frame, and its text is the brief alone — the same line history holds.
func TestHandoffSteerFrameCarriesTheHandoff(t *testing.T) {
	record, err := entity.NewUserMessage(valueobject.UserInput{Text: "stop at the API", Handoff: &valueobject.Handoff{Kind: enum.HandoffUpdate}})
	if err != nil {
		t.Fatal(err)
	}
	record.SetUserType(enum.LLMUserTypeRelay)
	h := newHub(t, stubSender{})
	p := watchSteerFrame(t, h, "c_side", event.NewSteerRecordEvent(record))
	if p.Text != "stop at the API" || p.Handoff == nil || p.Handoff.Kind != enum.HandoffUpdate || p.UserType != "relay" || p.RecordID != record.ID() {
		t.Fatalf("frame = %q handoff %+v userType %q recordId %q", p.Text, p.Handoff, p.UserType, p.RecordID)
	}
}

// A record-less fold — the shape an agent room's accepted steer takes —
// carries the submission id only: there is no stored line to join.
func TestChatSteerFrameCarriesTheChat(t *testing.T) {
	chat := valueobject.NewChatSource("telegram", "Ana", false, "shall we?", 0)
	h := newHub(t, stubSender{})
	p := watchSteerFrame(t, h, "c_chat", event.NewInputSteerEvent(valueobject.UserInput{Text: "yes", InputID: "req-chat", Chat: &chat}))
	if p.Text != "yes" || p.Chat == nil || *p.Chat != chat {
		t.Fatalf("frame = %q chat %+v, want %+v", p.Text, p.Chat, chat)
	}
	if p.InputID != "req-chat" || p.RecordID != "" {
		t.Fatalf("record-less steer ids = %q/%q, want req-chat and empty", p.InputID, p.RecordID)
	}
}
