package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"

	appsetting "github.com/jahrulnr/nusashell/application/setting"
	appskill "github.com/jahrulnr/nusashell/application/skill"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	wsconversation "github.com/jahrulnr/nusashell/infrastructure/delivery/websocket/conversation"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoconfig "github.com/jahrulnr/nusashell/infrastructure/repository/config"
	reposkill "github.com/jahrulnr/nusashell/infrastructure/repository/skill"
)

func TestFinishedHooksReadSkillModeLiveThroughOneHub(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cfg := config.NewConfig()
	cfg.Storage.Dir = t.TempDir()
	cfg.Skills.Improvement = "off"
	cfg.Skills.Review.Cadence = intPtr(1)
	cfg.Skills.Review.Model.Agent = "fixture"
	configPath := writeConfigForTest(t, cfg)
	eng, err := compose(cfg, nil, configPath, t.TempDir(), testCredentials{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		eng.conversations.Shutdown(t.Context())
		eng.logger.Close()
	})

	ctx := context.Background()
	room, err := aggregate.NewConversation("")
	if err != nil {
		t.Fatal(err)
	}
	room.SetTitle("live skill review source")
	if err := eng.convs.Save(ctx, room); err != nil {
		t.Fatal(err)
	}
	appendLiveSkillReviewTurn(t, eng.convs, room.ID(), "first request", "first-call")

	settings := appsetting.New(repoconfig.NewLocal(), configPath)
	setMode := func(mode string) {
		t.Helper()
		if _, err := settings.Set("skills.improvement", `"`+mode+`"`); err != nil {
			t.Fatalf("set skills.improvement=%s: %v", mode, err)
		}
	}

	hub := wsconversation.NewHub(ctx, nil)
	// Shutdown is registered after the engine cleanup so it runs first.
	t.Cleanup(hub.Shutdown)
	reviewDone := make(chan struct{}, 8)
	deps := eng.skillReview(t.TempDir())
	hub.OnFinished(func(convID, _ string, origin valueobject.TurnOrigin, _ bool, err error, _ valueobject.TurnFact) {
		if err == nil {
			appskill.ReviewTrigger(ctx, deps, convID, origin)
		}
		reviewDone <- struct{}{}
	})
	var logs bytes.Buffer
	observeDone := make(chan struct{}, 8)
	editEvidence := wireSkillObserve(eng.skillImprovementMode, func(fn func(string, string, valueobject.TurnOrigin, bool, error, valueobject.TurnFact)) {
		hub.OnFinished(func(convID, kind string, origin valueobject.TurnOrigin, external bool, err error, fact valueobject.TurnFact) {
			fn(convID, kind, origin, external, err, fact)
			observeDone <- struct{}{}
		})
	}, eng.convs, slog.New(slog.NewTextHandler(&logs, nil)))
	eng.conversations.UseEditEvidence(editEvidence)

	fire := func(convID string) {
		t.Helper()
		_, seal, _ := hub.Open(convID, "send", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb})
		if seal == nil {
			t.Fatal("the live hub refused a finished-turn journal")
		}
		seal(true, nil)
		for label, done := range map[string]<-chan struct{}{"review": reviewDone, "observe": observeDone} {
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatalf("the %s OnFinished hook did not return", label)
			}
		}
	}

	states := reposkill.NewReviewStates(eng.db)
	scope := "conv:" + room.ID()
	assertUncounted := func() {
		t.Helper()
		st, found, err := states.Get(ctx, scope)
		if err != nil || found {
			t.Fatalf("off created review state: found=%t state=%+v err=%v", found, st, err)
		}
		progress, found, err := states.RoomIterations(ctx, scope, room.ID())
		if err != nil || found {
			t.Fatalf("off counted review work: found=%t progress=%+v err=%v", found, progress, err)
		}
	}

	fire(room.ID())
	assertUncounted()
	if logs.Len() != 0 {
		t.Fatalf("off emitted observe output: %q", logs.String())
	}

	setMode("suggest")
	appendLiveSkillReviewTurn(t, eng.convs, room.ID(), "second request", "second-call")
	fire(room.ID())
	deadline := time.Now().Add(2 * time.Second)
	var lastPass time.Time
	for time.Now().Before(deadline) {
		st, found, err := states.Get(ctx, scope)
		if err != nil {
			t.Fatal(err)
		}
		progress, counted, err := states.RoomIterations(ctx, scope, room.ID())
		if err != nil {
			t.Fatal(err)
		}
		if found && !st.LastPassAt.IsZero() && counted && progress.Iterations == 0 && !progress.LastReviewedAt.IsZero() {
			lastPass = st.LastPassAt
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if lastPass.IsZero() {
		st, found, _ := states.Get(ctx, scope)
		t.Fatalf("suggest did not run a review pass without restarting: found=%t state=%+v", found, st)
	}

	setMode("off")
	appendLiveSkillReviewTurn(t, eng.convs, room.ID(), "third request", "third-call")
	fire(room.ID())
	st, found, err := states.Get(ctx, scope)
	if err != nil || !found || !st.LastPassAt.Equal(lastPass) {
		t.Fatalf("off moved last_pass_at: found=%t pass=%v want=%v err=%v", found, st.LastPassAt, lastPass, err)
	}
	progress, counted, err := states.RoomIterations(ctx, scope, room.ID())
	if err != nil || !counted || progress.Iterations != 0 || !progress.LastReviewedAt.Equal(lastPass) {
		t.Fatalf("off accumulated review work: found=%t progress=%+v err=%v", counted, progress, err)
	}

	setMode("observe")
	fire("missing-room")
	if got := strings.Count(logs.String(), "skill_observe_failed"); got != 1 {
		t.Fatalf("observe logged %d failed room reads, want 1: %q", got, logs.String())
	}
	setMode("off")
	fire("missing-room")
	if got := strings.Count(logs.String(), "skill_observe_failed"); got != 1 {
		t.Fatalf("off emitted another observe line after observe was disabled: %q", logs.String())
	}
}

func TestSkillManageReadsCatalogBudgetAfterSettingsChange(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cfg := config.NewConfig()
	cfg.Storage.Dir = t.TempDir()
	cfg.Skills.CatalogMaxBytes = intPtr(4096)
	configPath := writeConfigForTest(t, cfg)
	eng, err := compose(cfg, nil, configPath, t.TempDir(), testCredentials{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		eng.conversations.Shutdown(t.Context())
		eng.logger.Close()
	})

	room, err := aggregate.NewConversation("")
	if err != nil {
		t.Fatal(err)
	}
	room.SetTitle("live skill manage source")
	if err := eng.convs.Save(t.Context(), room); err != nil {
		t.Fatal(err)
	}
	appendLiveSkillReviewTurn(t, eng.convs, room.ID(), "please add a deploy checklist skill", "source-call")

	settings := appsetting.New(repoconfig.NewLocal(), configPath)
	// A budget of 1 byte, not 0: a zero budget starts no review pass at all, so
	// the live read would never reach skill_manage. The boot budget is 4096, so
	// a refusal naming 1 can only come from the live setting.
	if _, err := settings.Set("skills.catalog_max_bytes", "1"); err != nil {
		t.Fatal(err)
	}
	tool := eng.tools["skill_manage"]
	if tool == nil {
		t.Fatal("compose did not register skill_manage")
	}
	input, err := json.Marshal(map[string]any{
		"action":      "create",
		"kind":        "method",
		"name":        "deploy-checklist",
		"description": "Use when preparing a deploy",
		"body":        "## Steps\n1. Read the log with `journalctl -u app`.\n2. Group the lines by area.\n\n## Verify\n`sort | uniq -c` shows it worked.\n\n## Verified\n- `sort | uniq -c` grouped the lines on 2026-11-26.",
		"evidence":    map[string]string{"kind": "quote", "quote": "please add a deploy checklist skill"},
	})
	if err != nil {
		t.Fatal(err)
	}
	call, err := entity.NewToolCall("manage-call", "skill_manage", string(input), enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	deps := eng.skillReview(t.TempDir())
	deps.Cadence = func() int { return 1 }
	deps.Mode = func() string { return "suggest" }
	states := reposkill.NewReviewStates(eng.db)
	scope := "conv:" + room.ID()
	done := make(chan string, 1)
	deps.Launch = func(ctx context.Context, req appskill.ReviewLaunch) (string, error) {
		reviewRoom, err := aggregate.NewConversation(req.ConvID)
		if err != nil {
			return "", err
		}
		reviewRoom.SetTitle(req.Title)
		if req.Project != "" {
			_ = reviewRoom.SetProject(req.Project)
		}
		reviewRoom.SetWorkspace(req.Workspace)
		_ = reviewRoom.SetReviewOf(req.ReviewOf)
		if err := eng.convs.Save(ctx, reviewRoom); err != nil {
			return "", err
		}
		result, err := tool.Execute(dservice.WithTurnState(dservice.WithConversationID(ctx, req.ConvID)), call, nil)
		if err != nil {
			return req.ConvID, err
		}
		done <- result.Text
		return req.ConvID, nil
	}
	appskill.ReviewTrigger(context.Background(), deps, room.ID(), valueobject.TurnOrigin{Kind: enum.TurnOriginWeb})
	select {
	case text := <-done:
		if !strings.Contains(text, "the budget is 1") {
			t.Fatalf("skill_manage used its boot-time budget after settings changed: %q", text)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the review pass never reached skill_manage")
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		st, found, err := states.Get(context.Background(), scope)
		if err == nil && found && st.LastResult != "" && !st.InFlightUntil.After(time.Now()) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the review pass did not finish: found=%t state=%+v err=%v", found, st, err)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func appendLiveSkillReviewTurn(t *testing.T, convs interface {
	AppendMessage(context.Context, string, entity.Message) (bool, error)
}, convID, ownerText, callID string) {
	t.Helper()
	appendMessage := func(msg entity.Message) {
		t.Helper()
		if _, err := convs.AppendMessage(context.Background(), convID, msg); err != nil {
			t.Fatal(err)
		}
	}
	owner, err := entity.NewMessage(enum.RoleUser, ownerText)
	if err != nil {
		t.Fatal(err)
	}
	appendMessage(owner)
	call, err := entity.NewToolCall(callID, "read_skill", "{}", enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	assistant, err := entity.NewMessage(enum.RoleAssistant, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := assistant.AddToolCall(call); err != nil {
		t.Fatal(err)
	}
	assistant.SetFinishReason(enum.FinishReasonToolCalls)
	appendMessage(assistant)
	final, err := entity.NewMessage(enum.RoleAssistant, "finished")
	if err != nil {
		t.Fatal(err)
	}
	final.SetFinishReason(enum.FinishReasonStop)
	appendMessage(final)
}
