package repoconversation

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// The part text is opaque to the store — an Ask card's JSON record rides
// verbatim, the same way a steer or elicitation part does inside an
// envelope.
func elicitationPatchPart() entity.MessagePart {
	return entity.MessagePart{
		Kind: entity.MessagePartElicitation,
		Text: `{"id":"eli_1","mode":"question","message":"Pick a lane","action":"accept","resolvedBy":"owner","answerType":"single_select","options":[{"id":"a","label":"A"}],"allowCustom":false,"blocking":true,"content":{"selected":["a"]}}`,
	}
}

func assistantWithPart(t *testing.T, text string) entity.Message {
	t.Helper()
	m, err := entity.NewMessage(enum.RoleAssistant, text)
	if err != nil {
		t.Fatal(err)
	}
	m.SetParts([]entity.MessagePart{{Kind: entity.MessagePartText, Text: text}})
	return m
}

func userMsg(t *testing.T, text string) entity.Message {
	t.Helper()
	m, err := entity.NewMessage(enum.RoleUser, text)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func findMessage(t *testing.T, msgs []entity.Message, id string) entity.Message {
	t.Helper()
	for _, m := range msgs {
		if m.ID() == id {
			return m
		}
	}
	t.Fatalf("message %s not found", id)
	return entity.Message{}
}

// A message_part patch appends to its target's parts in stream order —
// after the parts the envelope already carried — and the line itself
// names the message by id with no envelope, like every other patch.
func TestAppendMessagePartAppendsInOrder(t *testing.T) {
	dir := t.TempDir()
	repo := NewConversationRepository(dir)
	ctx := t.Context()
	if err := repo.Save(ctx, newConv(t, "c1")); err != nil {
		t.Fatal(err)
	}
	m := assistantWithPart(t, "working")
	if _, err := repo.AppendMessage(ctx, "c1", m); err != nil {
		t.Fatal(err)
	}
	first := elicitationPatchPart()
	if err := repo.AppendMessagePart(ctx, "c1", m.ID(), first); err != nil {
		t.Fatal(err)
	}
	second := entity.MessagePart{Kind: entity.MessagePartMedia, Text: `{"uri":"file://shot.png","mediaType":"image/png"}`}
	if err := repo.AppendMessagePart(ctx, "c1", m.ID(), second); err != nil {
		t.Fatal(err)
	}

	lines, err := readLines(filepath.Join(dir, "c1", activeFile))
	if err != nil {
		t.Fatal(err)
	}
	var patches int
	for _, line := range lines[len(lines)-2:] {
		var rec map[string]json.RawMessage
		if err := json.Unmarshal(line, &rec); err != nil {
			t.Fatal(err)
		}
		var kind, msgID string
		if err := json.Unmarshal(rec["type"], &kind); err != nil || kind != lineMessagePart {
			t.Fatalf("patch line type = %q, %v", kind, err)
		}
		if err := json.Unmarshal(rec["messageId"], &msgID); err != nil || msgID != m.ID() {
			t.Fatalf("patch messageId = %q, %v", msgID, err)
		}
		if _, has := rec["data"]; has {
			t.Fatalf("message_part line carries an envelope: %s", line)
		}
		if _, has := rec["part"]; !has {
			t.Fatalf("message_part line lacks its part: %s", line)
		}
		patches++
	}
	if patches != 2 {
		t.Fatalf("found %d trailing patch lines, want 2", patches)
	}

	loaded, err := repo.Load(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	got := findMessage(t, loaded.Messages(), m.ID()).Parts()
	if len(got) != 3 {
		t.Fatalf("parts = %d, want the envelope part plus two patches", len(got))
	}
	if got[0].Kind != entity.MessagePartText || got[0].Text != "working" {
		t.Fatalf("envelope part changed: %+v", got[0])
	}
	if got[1].Kind != entity.MessagePartElicitation || got[1].Text != first.Text {
		t.Fatalf("first patch = %+v", got[1])
	}
	if got[2].Kind != entity.MessagePartMedia || got[2].Text != second.Text {
		t.Fatalf("second patch = %+v", got[2])
	}
}

// Compaction binds a message_part patch by message id, so a patch whose
// target is sealed travels into the segment with it.
func TestMessagePartPatchSealsWithTarget(t *testing.T) {
	repo := newRepo(t)
	ctx := t.Context()
	if err := repo.Save(ctx, newConv(t, "c1")); err != nil {
		t.Fatal(err)
	}
	u1 := userMsg(t, "u1")
	if _, err := repo.AppendMessage(ctx, "c1", u1); err != nil {
		t.Fatal(err)
	}
	m := assistantWithPart(t, "sealed")
	if _, err := repo.AppendMessage(ctx, "c1", m); err != nil {
		t.Fatal(err)
	}
	if err := repo.AppendMessagePart(ctx, "c1", m.ID(), elicitationPatchPart()); err != nil {
		t.Fatal(err)
	}
	u2 := userMsg(t, "u2")
	if _, err := repo.AppendMessage(ctx, "c1", u2); err != nil {
		t.Fatal(err)
	}
	sum := userMsg(t, "S")
	if err := compactAt(t, repo, "c1", sum, 2); err != nil { // seg0=[u1,m,patch], active=[S,u2]
		t.Fatal(err)
	}
	// The sealed era is history, not live context — LoadAt spans segments.
	all, err := repo.LoadAt(ctx, "c1", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	parts := findMessage(t, all, m.ID()).Parts()
	if len(parts) != 2 || parts[1].Kind != entity.MessagePartElicitation {
		t.Fatalf("sealed target lost its patch: %+v", parts)
	}
}

// A patch whose target survives compaction in the retained tail is
// re-emitted right behind that message, not dumped at the tail where a
// later message reusing the id could claim it.
func TestMessagePartPatchStaysWithRetainedTarget(t *testing.T) {
	repo := newRepo(t)
	ctx := t.Context()
	if err := repo.Save(ctx, newConv(t, "c1")); err != nil {
		t.Fatal(err)
	}
	u1 := userMsg(t, "u1")
	if _, err := repo.AppendMessage(ctx, "c1", u1); err != nil {
		t.Fatal(err)
	}
	m := assistantWithPart(t, "retained")
	if _, err := repo.AppendMessage(ctx, "c1", m); err != nil {
		t.Fatal(err)
	}
	if err := repo.AppendMessagePart(ctx, "c1", m.ID(), elicitationPatchPart()); err != nil {
		t.Fatal(err)
	}
	u2 := userMsg(t, "u2")
	if _, err := repo.AppendMessage(ctx, "c1", u2); err != nil {
		t.Fatal(err)
	}
	sum := userMsg(t, "S")
	if err := compactAt(t, repo, "c1", sum, 1); err != nil { // seg0=[u1], active=[S,m,patch,u2]
		t.Fatal(err)
	}
	loaded, err := repo.Load(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	parts := findMessage(t, loaded.Messages(), m.ID()).Parts()
	if len(parts) != 2 || parts[1].Kind != entity.MessagePartElicitation {
		t.Fatalf("retained target lost its patch: %+v", parts)
	}
}

// RewriteFrom keeps non-message lines after the cut, so a patch aimed at
// a dropped message stays in the stream — inert, because its target id
// never reappears.
func TestMessagePartPatchInertAfterRewrite(t *testing.T) {
	repo := newRepo(t)
	ctx := t.Context()
	if err := repo.Save(ctx, newConv(t, "c1")); err != nil {
		t.Fatal(err)
	}
	u := userMsg(t, "orig")
	if _, err := repo.AppendMessage(ctx, "c1", u); err != nil {
		t.Fatal(err)
	}
	m := assistantWithPart(t, "dropped")
	if _, err := repo.AppendMessage(ctx, "c1", m); err != nil {
		t.Fatal(err)
	}
	if err := repo.AppendMessagePart(ctx, "c1", m.ID(), elicitationPatchPart()); err != nil {
		t.Fatal(err)
	}
	if err := repo.RewriteFrom(ctx, "c1", u.ID(), valueobject.UserInput{Text: "edited"}); err != nil {
		t.Fatal(err)
	}
	loaded, err := repo.Load(ctx, "c1")
	if err != nil {
		t.Fatalf("an inert patch must not corrupt the rewrite: %v", err)
	}
	msgs := loaded.Messages()
	if len(msgs) != 1 || msgs[0].ID() != u.ID() || msgs[0].Content() != "edited" {
		t.Fatalf("rewrite result = %+v", msgs)
	}
	if len(msgs[0].Parts()) != 0 {
		t.Fatalf("the dropped message's patch landed on the survivor: %+v", msgs[0].Parts())
	}
}

// The storage boundary rejects what it cannot address — a bad room or
// message id, an empty part kind — while a well-formed patch for a
// message nothing stored yet is accepted and stays inert, the same
// late-patch rule tool outputs follow.
func TestAppendMessagePartValidation(t *testing.T) {
	dir := t.TempDir()
	repo := NewConversationRepository(dir)
	ctx := t.Context()
	if err := repo.Save(ctx, newConv(t, "c1")); err != nil {
		t.Fatal(err)
	}
	m := assistantWithPart(t, "target")
	if _, err := repo.AppendMessage(ctx, "c1", m); err != nil {
		t.Fatal(err)
	}
	part := elicitationPatchPart()
	for _, tc := range []struct {
		name   string
		convID string
		msgID  string
		part   entity.MessagePart
	}{
		{"empty kind", "c1", m.ID(), entity.MessagePart{Text: "no kind"}},
		{"bad conv id", "../escape", m.ID(), part},
		{"bad msg id", "c1", "../escape", part},
		{"empty msg id", "c1", "", part},
		{"unknown room", "ghost", m.ID(), part},
	} {
		if err := repo.AppendMessagePart(ctx, tc.convID, tc.msgID, tc.part); err == nil {
			t.Fatalf("%s: accepted", tc.name)
		}
	}

	// Unknown message: the patch lands but no read ever applies it.
	if err := repo.AppendMessagePart(ctx, "c1", "m_ghost", part); err != nil {
		t.Fatalf("unknown message must be accepted like a late patch: %v", err)
	}
	loaded, err := repo.Load(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	if got := findMessage(t, loaded.Messages(), m.ID()).Parts(); len(got) != 1 {
		t.Fatalf("ghost patch reached a message: %+v", got)
	}

	// A malformed patch aimed at a missing message is skipped before it
	// decodes — inert, not corrupt.
	f, err := os.OpenFile(filepath.Join(dir, "c1", activeFile), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	bad := `{"type":"message_part","messageId":"m_ghost","part":{"kind":"elicitation","steerAttachments":[{"uri":"","mediaType":"image/png"}]}}` + "\n"
	if _, err := f.WriteString(bad); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Load(ctx, "c1"); err != nil {
		t.Fatalf("malformed patch for a missing message must stay inert: %v", err)
	}
}

// A steer part's SteerInput — the folded input's message id — rides the
// one record shape inside a message envelope and inside a message_part
// patch alike, survives a reload, and is omitted from the JSON when unset.
func TestSteerInputRoundTrips(t *testing.T) {
	dir := t.TempDir()
	repo := NewConversationRepository(dir)
	ctx := t.Context()
	if err := repo.Save(ctx, newConv(t, "c1")); err != nil {
		t.Fatal(err)
	}
	m := assistantWithPart(t, "working")
	m.SetParts([]entity.MessagePart{
		{Kind: entity.MessagePartText, Text: "working"},
		{Kind: entity.MessagePartSteer, Text: "folded", SteerInput: "m_folded_1"},
		{Kind: entity.MessagePartSteer, Text: "older fold"}, // written before the key existed
	})
	if _, err := repo.AppendMessage(ctx, "c1", m); err != nil {
		t.Fatal(err)
	}
	patch := entity.MessagePart{Kind: entity.MessagePartSteer, Text: "patched", SteerInput: "m_folded_2"}
	if err := repo.AppendMessagePart(ctx, "c1", m.ID(), patch); err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(filepath.Join(dir, "c1", activeFile))
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(raw), `"steerInput"`); n != 2 {
		t.Fatalf("stored lines carry %d steerInput fields, want 2:\n%s", n, raw)
	}
	for _, want := range []string{`"steerInput":"m_folded_1"`, `"steerInput":"m_folded_2"`} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("stored lines lack %s:\n%s", want, raw)
		}
	}

	loaded, err := repo.Load(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	parts := findMessage(t, loaded.Messages(), m.ID()).Parts()
	if len(parts) != 4 {
		t.Fatalf("parts = %+v, want envelope parts plus the patch", parts)
	}
	if parts[1].SteerInput != "m_folded_1" || parts[3].SteerInput != "m_folded_2" {
		t.Fatalf("steerInput = %q/%q, want m_folded_1/m_folded_2", parts[1].SteerInput, parts[3].SteerInput)
	}
	if parts[2].SteerInput != "" {
		t.Fatalf("unkeyed part gained steerInput %q", parts[2].SteerInput)
	}
}

// The same malformed patch aimed at a message that is present is a
// corrupt history error — the reader never silently accepts it.
func TestMessagePartPatchMalformedIsCorrupt(t *testing.T) {
	dir := t.TempDir()
	repo := NewConversationRepository(dir)
	ctx := t.Context()
	if err := repo.Save(ctx, newConv(t, "c1")); err != nil {
		t.Fatal(err)
	}
	m := assistantWithPart(t, "target")
	if _, err := repo.AppendMessage(ctx, "c1", m); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(filepath.Join(dir, "c1", activeFile), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	bad := `{"type":"message_part","messageId":"` + m.ID() + `","part":{"kind":"elicitation","steerAttachments":[{"uri":"","mediaType":"image/png"}]}}` + "\n"
	if _, err := f.WriteString(bad); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Load(ctx, "c1"); err == nil || !strings.Contains(err.Error(), "message_part") {
		t.Fatalf("malformed patch on a present message must fail the load, got %v", err)
	}
}
