package wsconversation

import (
	"context"
	"encoding/json"
	"testing"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
)

// The activity description reaches the frame the transcript draws and the live
// document a watcher replays. A repeated call for the same id — the subagent
// keys re-announcement, the one repeat the ACP adapter sends — replaces the
// row's name, description, and keys instead of opening a second row; a later
// title/input change never produces that repeat, and reaches history instead.
func TestToolCallDescriptionInFramesAndTheSnapshot(t *testing.T) {
	first, err := entity.NewToolCall("call-1", "exec", `{"description":"Run the control package tests","command":"go test ./application/control/"}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	// The same call re-announced with a subagent key: the name, the input, the
	// description, and the keys all move onto the one row.
	updated, err := entity.NewToolCall("call-1", "read", `{"file_path":"docs/api/contract.md"}`, enum.TooltypeDelegated)
	if err != nil {
		t.Fatal(err)
	}
	updated.SetTitle("Read file")
	updated.SetKind("read")
	updated.SetOptionalContent("acp.subagent.id", "agent-1")
	release := make(chan struct{})
	h := newHub(t, stubSender{fn: func(_ context.Context, convID, _, _, _ string, onEvent event.TurnEventHandler) (appconversation.SendResult, error) {
		onEvent(event.NewToolCallEvent(first))
		onEvent(event.NewToolCallEvent(updated))
		<-release
		onEvent(event.NewToolResultEvent(updated, false))
		return appconversation.SendResult{ConversationID: convID, UserMessagePersisted: true}, nil
	}})
	ws := dial(t, h)
	sendCommand(t, ws, `{"type":"turn.send","requestId":"req-1","payload":{"providerId":"gw1","modelId":"m1","content":"hi"}}`)

	var descriptions []string
	var opened frame
	for len(descriptions) < 2 {
		f := readFrame(t, ws)
		if f.Type == "turn.opened" {
			opened = f
			continue
		}
		if f.Type != "turn.tool_call" {
			continue
		}
		var payload struct {
			CallID      string `json:"callId"`
			Name        string `json:"name"`
			Description string `json:"description"`
		}
		if err := json.Unmarshal(f.Payload, &payload); err != nil {
			t.Fatal(err)
		}
		if payload.CallID != "call-1" {
			t.Fatalf("callId = %q", payload.CallID)
		}
		if payload.Description == "" {
			t.Fatalf("turn.tool_call carries no description: %s", f.Payload)
		}
		descriptions = append(descriptions, payload.Name+" → "+payload.Description)
	}
	if descriptions[0] != "exec → Run the control package tests" || descriptions[1] != "read → Read docs/api/contract.md" {
		t.Fatalf("descriptions = %q", descriptions)
	}

	// A watcher that cannot be served from the journal asks for the live
	// document instead, and reads the same line the last frame carried.
	ws2 := dial(t, h)
	sendCommand(t, ws2, `{"type":"turn.watch","requestId":"req-w","conversationId":"`+opened.ConversationID+`","turnId":"`+opened.TurnID+`","afterSeq":10000}`)
	f := readFrame(t, ws2)
	if f.Type != "turn.resync_required" {
		t.Fatalf("watcher frame %q", f.Type)
	}
	var snapshot struct {
		Parts []struct {
			Kind        string `json:"kind"`
			CallID      string `json:"callId"`
			Name        string `json:"name"`
			Description string `json:"description"`
		} `json:"parts"`
	}
	if err := json.Unmarshal(f.Payload, &snapshot); err != nil {
		t.Fatal(err)
	}
	var toolParts int
	for _, p := range snapshot.Parts {
		if p.Kind != "tool" {
			continue
		}
		toolParts++
		if p.CallID != "call-1" || p.Description != "Read docs/api/contract.md" {
			t.Fatalf("snapshot tool part = %+v", p)
		}
	}
	if toolParts != 1 {
		t.Fatalf("snapshot tool parts = %d, want the one row the frames kept", toolParts)
	}
	close(release)
}
