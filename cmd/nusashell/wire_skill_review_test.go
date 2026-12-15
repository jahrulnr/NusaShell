package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	appsetting "github.com/jahrulnr/nusashell/application/setting"
	appskill "github.com/jahrulnr/nusashell/application/skill"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoconfig "github.com/jahrulnr/nusashell/infrastructure/repository/config"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
)

// resolveReviewModel reads live settings: skills.review.model wins, the
// utility role is the fallback — and an agent-bound utility cannot serve
// the pass, which needs the harness tool surface, so the fallback refuses
// explicitly instead of handing the room an empty provider/model pair.
func TestResolveReviewModel(t *testing.T) {
	engineWith := func(t *testing.T, body string) *engine {
		t.Helper()
		path := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return &engine{configStore: repoconfig.NewLocal(), configPath: path}
	}

	provider, model, err := engineWith(t, `{"models":{"utility":{"provider":"or","model":"m"}}}`).resolveReviewModel(t.Context())
	if err != nil || provider != "or" || model != "m" {
		t.Fatalf("utility provider fallback = (%q, %q, %v)", provider, model, err)
	}

	provider, model, err = engineWith(t, `{"skills":{"review":{"model":{"provider":"or","model":"r"}}},"models":{"utility":{"agent":"claude"}}}`).resolveReviewModel(t.Context())
	if err != nil || provider != "or" || model != "r" {
		t.Fatalf("skills.review.model must win over an agent-bound utility = (%q, %q, %v)", provider, model, err)
	}

	_, _, err = engineWith(t, `{"models":{"utility":{"agent":"claude"}}}`).resolveReviewModel(t.Context())
	if err == nil || !strings.Contains(err.Error(), `models.utility names agent "claude"`) ||
		!strings.Contains(err.Error(), "cannot serve the review pass") || !strings.Contains(err.Error(), "skills.review.model") {
		t.Fatalf("agent-bound utility fallback err = %v, want the explicit refusal", err)
	}
}

// reviewToolCalls is how many tool calls one scripted pass makes before
// its final answer — well past the retired per-pass step ceiling, so a
// pass that completes proves the shared cap governs.
const reviewToolCalls = 13

// A review room's step cap is the shared conversation.max_turn_steps, not
// a per-pass knob: the pass runs its full tool loop, and lowering or
// raising the shared leaf reaches the next pass without a restart. The
// engine is the real compose() output — the live config reload on submit,
// the review mark's allowlist and TurnLimits resolver, the file tools —
// with only the provider scripted. The fixture's config file still carries
// the retired skills.review.max_iterations leaf, so a completed pass also
// proves an old on-disk value never reaches a real launch.
func TestReviewRoomStepCapFollowsSharedConfig(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	// The script answers each provider request in order: a read-only
	// search call while the pass still owes tool calls, then the final
	// report. stall keeps every answer a tool call, so only the step cap
	// can end that phase's turn.
	var mu sync.Mutex
	calls := 0
	stall := false
	var offered [][]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var q e2eRequest
		_ = json.Unmarshal(raw, &q)
		mu.Lock()
		calls++
		n := calls
		stalled := stall
		offered = append(offered, q.toolNames())
		mu.Unlock()

		msg := map[string]any{"role": "assistant", "content": ""}
		reason := "stop"
		if stalled || n <= reviewToolCalls {
			reason = "tool_calls"
			msg["tool_calls"] = []map[string]any{{
				"id":   fmt.Sprintf("call_%d", n),
				"type": "function",
				"function": map[string]any{
					"name":      "search",
					"arguments": `{"pattern":"deploy"}`,
				},
			}}
		} else {
			msg["content"] = "review pass report: the workspace is clean."
		}
		resp, _ := json.Marshal(map[string]any{
			"id": "chatcmpl-e2e", "object": "chat.completion", "created": 0, "model": "m1",
			"choices": []map[string]any{{"index": 0, "message": msg, "finish_reason": reason}},
			"usage":   map[string]any{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15},
		})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(resp)
	}))
	t.Cleanup(srv.Close)

	beginPhase := func(stalled bool) {
		mu.Lock()
		calls = 0
		stall = stalled
		offered = nil
		mu.Unlock()
	}
	// phaseResult reads the finished phase's provider-call count and the
	// tool names each request was offered.
	phaseResult := func() (int, [][]string) {
		mu.Lock()
		defer mu.Unlock()
		return calls, append([][]string(nil), offered...)
	}

	secrets, err := reposecret.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { secrets.Close() })
	cfg := config.NewConfig()
	cfg.Storage.Dir = t.TempDir()
	cfg.Skills.Improvement = "off"
	// The shared default — the ticket's acceptance cap.
	cfg.Conversation.MaxTurnStep = 512
	// The retired leaf stays on disk at a value that would end any pass on
	// its first step if it were still read: a completed pass proves the
	// strict decode drops it before the launch ever sees the file.
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	skills, ok := doc["skills"].(map[string]any)
	if !ok {
		t.Fatal("config document lost the skills section")
	}
	review, ok := skills["review"].(map[string]any)
	if !ok {
		t.Fatal("config document lost the skills.review section")
	}
	review["max_iterations"] = 1
	raw, err = json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(configPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	workspaceRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(workspaceRoot, "notes.txt"), []byte("deploy is green\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	eng, err := compose(cfg, secrets, configPath, workspaceRoot, testCredentials{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		eng.conversations.Shutdown(context.Background())
		eng.logger.Close()
	})

	prov, err := aggregate.NewProvider("prov-review", "review-e2e", srv.URL, enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	prov.SetCredential(valueobject.NewAPIKeyCredential("e2e-key"))
	prov.DisableStream()
	model, err := entity.NewModel("m1")
	if err != nil {
		t.Fatal(err)
	}
	prov.SetModels([]entity.Model{model})
	if err := eng.providerRepo.Save(t.Context(), &prov); err != nil {
		t.Fatal(err)
	}

	// The real launcher: production hands it a fresh room id minted the
	// same way — the pass allocates c_<base32> before the first turn —
	// and refuses an empty one, so each phase mints its room identically.
	sendReview := func() (string, error) {
		room, err := aggregate.NewConversation("") // mints c_<base32>
		if err != nil {
			return "", err
		}
		ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
		defer cancel()
		return eng.launchSkillReview(ctx, appskill.ReviewLaunch{
			ConvID:     room.ID(),
			ProviderID: prov.ID(),
			ModelID:    model.ID(),
			Message:    "REVIEW PASS: audit the workspace's skills surface and report findings.",
			Title:      "skill review step-cap test",
			Workspace:  workspaceRoot,
			ReviewOf:   "conv:src_stepcap",
		})
	}
	// roomOutcome reads the settled room back: the terminal word, the
	// last line's text, and whether a failure was recorded.
	roomOutcome := func(roomID string) (string, string, bool) {
		conv, err := eng.convs.Load(t.Context(), roomID)
		if err != nil {
			t.Fatalf("load review room %s: %v", roomID, err)
		}
		text := ""
		if last := conv.Last(); last != nil {
			text = last.Content()
		}
		_, failed := conv.Failure()
		return conv.Terminal(), text, failed
	}
	setSteps := func(n int) {
		t.Helper()
		if _, err := appsetting.New(repoconfig.NewLocal(), configPath).
			Set("conversation.max_turn_steps", strconv.Itoa(n)); err != nil {
			t.Fatalf("config set conversation.max_turn_steps=%d: %v", n, err)
		}
	}

	// Phase 1 — the shared default cap allows the whole pass: 13 tool
	// calls then the final answer is 14 provider requests, past what the
	// retired per-pass ceiling ever permitted — and the retired leaf still
	// on disk at 1 never reached the launch.
	beginPhase(false)
	roomID, err := sendReview()
	calls, toolsets := phaseResult()
	terminal, last, _ := roomOutcome(roomID)
	t.Logf("phase 1 max_turn_steps=512 legacy_leaf=1: room=%s calls=%d err=%v terminal=%s last=%q",
		roomID, calls, err, terminal, last)
	if err != nil {
		t.Fatalf("review pass under max_turn_steps=512: %v", err)
	}
	if calls != reviewToolCalls+1 {
		t.Fatalf("provider requests = %d, want %d (13 tool calls + final)", calls, reviewToolCalls+1)
	}
	if terminal != "completed" || last != "review pass report: the workspace is clean." {
		t.Fatalf("room outcome = terminal %q last %q, want the completed final report", terminal, last)
	}
	for i, names := range toolsets {
		for _, name := range names {
			if !slices.Contains(dservice.ReviewRoomTools, name) {
				t.Fatalf("request %d offered %q — outside the review allowlist %v", i, name, dservice.ReviewRoomTools)
			}
		}
		if !slices.Contains(names, "search") {
			t.Fatalf("request %d did not offer search: %v", i, names)
		}
	}

	// Phase 2 — lowering the shared leaf cuts the next pass without a
	// restart: cap 5 allows five provider calls, and the fifth still owes
	// tool calls, so the turn dies on "tool loop limit reached".
	setSteps(5)
	beginPhase(true)
	roomID, err = sendReview()
	calls, _ = phaseResult()
	terminal, last, failed := roomOutcome(roomID)
	t.Logf("phase 2 max_turn_steps=5 stall=1: room=%s calls=%d err=%v terminal=%s last=%q failed=%v",
		roomID, calls, err, terminal, last, failed)
	if err == nil || !strings.Contains(err.Error(), "tool loop limit") {
		t.Fatalf("lowered cap err = %v, want the step-cap refusal", err)
	}
	if calls != 5 {
		t.Fatalf("provider requests under cap 5 = %d, want 5", calls)
	}
	if terminal != "failed" || !failed {
		t.Fatalf("room outcome = terminal %q failed=%v, want the recorded step-cap failure", terminal, failed)
	}

	// Phase 3 — raising it again restores the full pass on the next room,
	// still without a restart.
	setSteps(512)
	beginPhase(false)
	roomID, err = sendReview()
	calls, _ = phaseResult()
	terminal, last, _ = roomOutcome(roomID)
	t.Logf("phase 3 max_turn_steps=512: room=%s calls=%d err=%v terminal=%s last=%q",
		roomID, calls, err, terminal, last)
	if err != nil {
		t.Fatalf("review pass after raising max_turn_steps back to 512: %v", err)
	}
	if calls != reviewToolCalls+1 {
		t.Fatalf("provider requests after raise = %d, want %d", calls, reviewToolCalls+1)
	}
	if terminal != "completed" || last != "review pass report: the workspace is clean." {
		t.Fatalf("room outcome = terminal %q last %q, want the completed final report", terminal, last)
	}
}
