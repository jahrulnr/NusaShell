package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appboss "github.com/jahrulnr/nusashell/application/boss"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
)

// daytime runs the server at noon: between 23:00 and 07:00 a quiet heartbeat
// is skipped before it needs a model.
func daytime(t *testing.T) {
	t.Helper()
	shift := 12 - time.Now().UTC().Hour()
	t.Setenv("TZ", fmt.Sprintf("Etc/GMT%+d", -shift)) // Etc zones name the sign the other way round
}

func (f *serverFixture) boss() appboss.Status {
	f.t.Helper()
	code, raw := f.apiGet("/api/boss")
	var st appboss.Status
	if err := json.Unmarshal(raw, &st); err != nil || code != http.StatusOK {
		f.t.Fatalf("GET /api/boss = %d %v %s", code, err, raw)
	}
	return st
}

// pick is the model picker's write to one room.
func (f *serverFixture) pick(convID, body string) {
	f.t.Helper()
	req, err := http.NewRequest(http.MethodPatch, f.url+"/api/conversations/"+convID, strings.NewReader(body))
	if err != nil {
		f.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", f.url)
	resp, err := f.client.Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	defer resp.Body.Close()
	if raw, _ := io.ReadAll(resp.Body); resp.StatusCode/100 != 2 {
		f.t.Fatalf("PATCH %s = %d %s", convID, resp.StatusCode, raw)
	}
}

// addModel lists a second model on the scripted provider, through the CLI.
func (f *serverFixture) addModel(id string) {
	f.t.Helper()
	cmd := exec.Command(f.bin, "provider", "set", "gw-e2e", "--models", "m1,"+id)
	cmd.Env = f.env()
	cmd.Dir = f.home
	if out, err := cmd.CombinedOutput(); err != nil {
		f.t.Fatalf("provider set: %v\n%s", err, out)
	}
}

func quietScript(string, string, int, []string) scriptAnswer {
	return scriptAnswer{content: "HEARTBEAT_OK"}
}

func TestPickingNusaBossModelStartsItsHeartbeat(t *testing.T) {
	daytime(t)
	f := newServerFixture(t, quietScript)
	st := f.boss()
	if !st.Heartbeat.NeedsModel || st.Heartbeat.Binding != nil {
		t.Fatalf("heartbeat before any pick = %+v; want it to say that it needs a model", st.Heartbeat)
	}
	if code, raw := f.apiPost("/api/boss/heartbeat", "{}"); code != http.StatusConflict || !strings.Contains(string(raw), "heartbeat takes it too") {
		t.Fatalf("heartbeat without a model = %d %s", code, raw)
	}

	// The answer to the pick already finds the heartbeat on the same model.
	f.pick(st.ConversationID, `{"providerId":"gw-e2e","modelId":"m1","effort":"high"}`)
	beat := f.boss().Heartbeat
	if beat.NeedsModel || beat.Binding == nil || *beat.Binding != (appboss.HeartbeatBinding{ProviderID: "gw-e2e", ModelID: "m1"}) {
		t.Fatalf("heartbeat after the pick = %+v", beat)
	}
	code, raw := f.apiGet("/api/conversations/" + st.WatchRoomID)
	if code != http.StatusOK || !strings.Contains(string(raw), `"effort":"high"`) {
		t.Fatalf("the heartbeat's room = %d %s; want the effort that came with the model", code, raw)
	}

	if code, raw := f.apiPost("/api/boss/heartbeat", "{}"); code != http.StatusOK {
		t.Fatalf("heartbeat = %d %s", code, raw)
	}
	waitFor(t, "the heartbeat's answer", func() bool {
		text, _ := f.transcript(st.WatchRoomID)
		return strings.Contains(text, "assistant(): HEARTBEAT_OK")
	})
}

func TestAHeartbeatKeepsTheModelItHas(t *testing.T) {
	f := newServerFixture(t, quietScript)
	f.addModel("m2")
	st := f.boss()
	f.pick(st.WatchRoomID, `{"providerId":"gw-e2e","modelId":"m2"}`)
	f.pick(st.ConversationID, `{"providerId":"gw-e2e","modelId":"m1"}`)
	if b := f.boss().Heartbeat.Binding; b == nil || b.ModelID != "m2" {
		t.Fatalf("heartbeat = %+v; want the model the owner chose for it", b)
	}
}

func TestALaterNusaBossPickLeavesTheHeartbeat(t *testing.T) {
	f := newServerFixture(t, quietScript)
	f.addModel("m2")
	st := f.boss()
	f.pick(st.ConversationID, `{"providerId":"gw-e2e","modelId":"m1"}`)
	f.pick(st.ConversationID, `{"providerId":"gw-e2e","modelId":"m2"}`)
	if b := f.boss().Heartbeat.Binding; b == nil || b.ModelID != "m1" {
		t.Fatalf("heartbeat = %+v; want it to stay on the model it took", b)
	}
}

// An install from before the heartbeat shared NusaBoss's model has one room
// with a model and one without: the start settles it.
func TestAStartGivesAWaitingHeartbeatNusaBossModel(t *testing.T) {
	f := newServerFixture(t, quietScript)
	st := f.boss()
	f.stop()
	convs := repoconversation.NewConversationRepository(filepath.Join(f.storage, "conversations"))
	conv, err := convs.Load(context.Background(), st.ConversationID)
	if err != nil {
		t.Fatal(err)
	}
	conv.SetProviderID("gw-e2e")
	conv.SetModelID("m1")
	if err := convs.Save(context.Background(), conv); err != nil {
		t.Fatal(err)
	}
	f.start()
	waitFor(t, "the heartbeat's model", func() bool {
		b := f.boss().Heartbeat.Binding
		return b != nil && b.ModelID == "m1"
	})
}
