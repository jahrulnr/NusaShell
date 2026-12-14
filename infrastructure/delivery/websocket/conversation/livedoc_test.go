package wsconversation

import (
	"strings"
	"testing"
)

// A retry replaces the attempt that failed: the document a reconnecting tab
// receives must hold the durable steps and nothing from the withdrawn
// attempt — text, tool calls, and their index slots alike.
func TestLiveDocTruncateTailWithdrawsFailedAttempt(t *testing.T) {
	d := newLiveDoc()
	d.text("text", "step one")
	d.markCommitted()
	d.text("text", "failed attempt")
	d.push(&livePart{Kind: "tool", CallID: "call_1", Status: "requested"})

	d.truncateTail()

	if len(d.parts) != 1 || d.parts[0].Text != "step one" {
		t.Fatalf("parts after truncate = %+v, want the committed step only", d.parts)
	}
	if _, ok := d.tools["call_1"]; ok {
		t.Fatal("a withdrawn call kept its index slot")
	}
	if d.dropped != 0 {
		t.Fatalf("dropped = %d, want 0 — withdrawn output is not partial recovery", d.dropped)
	}
	if want := partBytes(d.parts[0]); d.bytes != want {
		t.Fatalf("bytes = %d, want %d", d.bytes, want)
	}

	// The retried attempt's output is what the document records next.
	d.text("text", "the answer")
	if len(d.parts) != 2 || d.parts[1].Text != "the answer" {
		t.Fatalf("parts after the retry = %+v, want step one then the answer", d.parts)
	}
	if d.dropped != 0 {
		t.Fatalf("dropped = %d after the retry, want 0", d.dropped)
	}
}

// A steer line is persisted before it is announced, so a retry later in the
// turn keeps it: only the attempt's own output is withdrawn.
func TestLiveDocTruncateTailKeepsPersistedSteer(t *testing.T) {
	d := newLiveDoc()
	d.text("text", "step one")
	d.markCommitted()
	d.steer("req-1", "m_rec1", "steer me", nil, steerOrigin{})
	d.markCommitted()
	d.text("text", "failed attempt")

	d.truncateTail()

	if len(d.parts) != 2 {
		t.Fatalf("parts after truncate = %+v, want the step and the steer", d.parts)
	}
	if p := d.parts[1]; p.Kind != "steer" || p.Text != "steer me" || p.InputID != "req-1" || p.RecordID != "m_rec1" {
		t.Fatalf("steer part = %+v, want it kept", p)
	}
}

// Bound trimming removes from the front, so the durable boundary has to move
// with the slice — otherwise a retry would keep speculative output that the
// document no longer has a boundary before.
func TestLiveDocTruncateTailTracksFrontTrim(t *testing.T) {
	d := newLiveDoc()
	d.text("text", "step one")
	d.markCommitted()
	d.push(&livePart{Kind: "text", Text: strings.Repeat("x", liveDocMaxBytes+1024)})
	if len(d.parts) != 1 {
		t.Fatalf("parts = %d, want the committed step trimmed away under the bound", len(d.parts))
	}

	d.truncateTail()

	if len(d.parts) != 0 || d.bytes != 0 {
		t.Fatalf("parts after truncate = %+v (%d bytes), want none — all of it was speculative", d.parts, d.bytes)
	}
}

// Releasing a finished step is not partial recovery: the record holds it, so
// a tab reads it from history and the snapshot must not claim it is missing.
func TestLiveDocTrimOfDurableContentIsNotPartialRecovery(t *testing.T) {
	d := newLiveDoc()
	d.text("text", strings.Repeat("a", liveDocMaxBytes/2))
	d.markCommitted()
	d.text("text", strings.Repeat("b", liveDocMaxBytes/2))
	d.markCommitted()
	d.text("text", strings.Repeat("c", 1024))

	if d.bytes != liveDocMaxBytes {
		t.Fatalf("bytes = %d, want the document trimmed to its bound", d.bytes)
	}
	if got := len(d.parts[0].Text); got != liveDocMaxBytes/2-1024 {
		t.Fatalf("first part holds %d bytes, want the bound to have released 1024 of the finished step", got)
	}
	if d.dropped != 0 {
		t.Fatalf("dropped = %d, want 0 — the released step is in the record", d.dropped)
	}
	if len(d.parts) == 0 || !strings.HasSuffix(d.parts[len(d.parts)-1].Text, "c") {
		t.Fatalf("parts = %+v, want the newest content kept", d.parts)
	}
}

// The unpersisted tail is the only content a tab cannot recover: releasing it
// is what makes the snapshot say earlier output is unavailable.
func TestLiveDocTrimCountsUnpersistedContent(t *testing.T) {
	d := newLiveDoc()
	d.text("text", "step one")
	d.markCommitted()
	d.text("text", strings.Repeat("x", liveDocMaxBytes+1024))

	if d.dropped != 1024 {
		t.Fatalf("dropped = %d, want the 1024 unpersisted bytes the bound released", d.dropped)
	}
	if len(d.parts) != 1 || len(d.parts[0].Text) != liveDocMaxBytes {
		t.Fatalf("parts = %d (%d bytes), want the unpersisted tail at the bound", len(d.parts), len(d.parts[0].Text))
	}
}

// A tool row's activity description is part of what the document holds: it is
// counted with the rest of the part, and a re-announcement that rewrites the
// name and description moves the accounting with it.
func TestLiveDocCountsTheToolDescription(t *testing.T) {
	d := newLiveDoc()
	p := &livePart{Kind: "tool", CallID: "call_1", Name: "exec", Description: "Ran go test ./...", Status: "requested"}
	d.tools["call_1"] = p
	d.push(p)
	if d.bytes != partBytes(p) || d.bytes < len("Ran go test ./...") {
		t.Fatalf("bytes = %d, want the description counted (%d)", d.bytes, partBytes(p))
	}
	before := d.bytes

	// The keys re-announcement replaces the name and description: the count
	// follows, never drifting from what the parts actually hold.
	d.replaceMeta("call_1", "read", "Read /x.go", map[string]string{"acp.subagent.parent": "agent-1"})
	if d.bytes != before-len("Ran go test ./...")-len("exec")+len("Read /x.go")+len("read")+len("acp.subagent.parent")+len("agent-1") {
		t.Fatalf("bytes = %d after the re-announcement, want the delta applied", d.bytes)
	}
	if want := partBytes(p); d.bytes != want {
		t.Fatalf("bytes = %d, want %d (part bytes)", d.bytes, want)
	}
	if p.Name != "read" || p.Description != "Read /x.go" {
		t.Fatalf("part = %+v, want the replaced name and description", p)
	}

	// A shorter description shrinks the count back, and it never goes negative.
	d.replaceMeta("call_1", "read", "", nil)
	if want := partBytes(p); d.bytes != want {
		t.Fatalf("bytes = %d after clearing, want %d", d.bytes, want)
	}
	d.replaceMeta("call_1", "read", "", nil)
	if d.bytes < 0 {
		t.Fatalf("bytes = %d, want non-negative", d.bytes)
	}
}
