package appconversation

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// titleHandler answers a turn with "pong" and the title request with a
// title wrapped in the quotes and period models tend to add.
func titleHandler(calls *int) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		content := "pong"
		if strings.Contains(string(raw), "You name chat threads") {
			*calls++
			content = "\"Ping pong check.\""
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": content}, "finish_reason": "stop"}},
		})
	}
}

func TestAutoTitle(t *testing.T) {
	calls := 0
	app, _ := fixture(t, titleHandler(&calls))
	ctx := t.Context()
	title := func(id string) string {
		conv, err := app.deps.Convs.Load(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return conv.Title()
	}
	if _, err := app.Send(ctx, "c_one", "gw1", "m1", "ping", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}

	// No utility model: nothing is asked and the default title stays.
	if err := app.AutoTitle(ctx, "c_one"); err != nil || calls != 0 || title("c_one") != "ping" {
		t.Fatalf("without a utility model: %v, %d calls, %q", err, calls, title("c_one"))
	}

	changed := 0
	app.OnChanged(func(string) { changed++ })
	app.UseUtility(func() UtilityRole { return UtilityRole{Provider: "gw1", Model: "m1"} })
	if err := app.AutoTitle(ctx, "c_one"); err != nil || title("c_one") != "Ping pong check" || changed != 1 {
		t.Fatalf("named: %v, %q, %d changes", err, title("c_one"), changed)
	}

	// Past the first turn, nothing more is asked.
	if _, err := app.Send(ctx, "c_one", "", "", "again", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	if err := app.AutoTitle(ctx, "c_one"); err != nil || calls != 1 {
		t.Fatalf("second turn: %v, %d calls", err, calls)
	}

	// A title the owner set wins.
	if _, err := app.Send(ctx, "c_two", "gw1", "m1", "hello", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	mine := "My name"
	if _, err := app.Annotate(ctx, "c_two", Annotation{Title: &mine}); err != nil {
		t.Fatal(err)
	}
	if err := app.AutoTitle(ctx, "c_two"); err != nil || calls != 1 || title("c_two") != "My name" {
		t.Fatalf("renamed: %v, %d calls, %q", err, calls, title("c_two"))
	}
}

// UtilityWindow reports the assigned utility model's catalog window, capped by
// an owner-set usable window; the fixture's model declares none, so a known
// assignment reads as unknown while an unassigned one keeps Utility's 409.
func TestUtilityWindow(t *testing.T) {
	app, _ := fixture(t, okHandler)
	ctx := t.Context()

	if _, _, err := app.UtilityWindow(ctx); err == nil {
		t.Fatal("want an error with no utility model assigned")
	} else if ae, ok := errors.AsType[apperror.IAppError](err); !ok || ae.StatusCode() != 409 {
		t.Fatalf("want the 409 Utility gives, got %v", err)
	}

	app.UseUtility(func() UtilityRole { return UtilityRole{Provider: "gw1", Model: "m1"} })
	window, maxOut, err := app.UtilityWindow(ctx)
	if err != nil || window != 0 || maxOut != 0 {
		t.Fatalf("catalog-unknown model = (%d, %d, %v), want (0, 0, nil)", window, maxOut, err)
	}

	// A model the catalog does not carry reads as unknown too.
	app.UseUtility(func() UtilityRole { return UtilityRole{Provider: "gw1", Model: "nope"} })
	if window, maxOut, err = app.UtilityWindow(ctx); err != nil || window != 0 || maxOut != 0 {
		t.Fatalf("missing model = (%d, %d, %v), want (0, 0, nil)", window, maxOut, err)
	}

	// The owner's usable window caps the total a utility request is sized to;
	// clearing it returns the catalog maximum.
	prov, err := app.deps.Providers.Load(ctx, "gw1")
	if err != nil {
		t.Fatal(err)
	}
	m, ok := prov.Model("m1")
	if !ok {
		t.Fatal("fixture model missing")
	}
	m.SetContextWindow(1_000_000)
	usable := 256_000
	m.SetUsableContextWindow(&usable)
	prov.SetModels([]entity.Model{m})
	if err := app.deps.Providers.Save(ctx, prov); err != nil {
		t.Fatal(err)
	}
	app.UseUtility(func() UtilityRole { return UtilityRole{Provider: "gw1", Model: "m1"} })
	if window, maxOut, err = app.UtilityWindow(ctx); err != nil || window != usable || maxOut != 0 {
		t.Fatalf("usable window = (%d, %d, %v), want (%d, 0, nil)", window, maxOut, err, usable)
	}
	m.SetUsableContextWindow(nil)
	prov.SetModels([]entity.Model{m})
	if err := app.deps.Providers.Save(ctx, prov); err != nil {
		t.Fatal(err)
	}
	if window, _, err = app.UtilityWindow(ctx); err != nil || window != 1_000_000 {
		t.Fatalf("cleared window = (%d, %v), want the maximum", window, err)
	}

	// An unknown provider fails the lookup itself.
	app.UseUtility(func() UtilityRole { return UtilityRole{Provider: "nope", Model: "m1"} })
	if _, _, err = app.UtilityWindow(ctx); err == nil {
		t.Fatal("want the provider lookup to fail")
	}
}

func TestCleanTitle(t *testing.T) {
	for in, want := range map[string]string{
		"**Fixing the login bug.**":    "Fixing the login bug",
		"# Title: “Deploy plan”\nmore": "Deploy plan",
		"  ":                           "",
		"Hey! I'm SubQ, made by Subquadratic. Here's a quick sense of what I can do:": "",
	} {
		if got := cleanTitle(in); got != want {
			t.Fatalf("cleanTitle(%q) = %q, want %q", in, got, want)
		}
	}
	if got := cleanTitle(strings.Repeat("a", 200)); len([]rune(got)) != titleMaxRunes {
		t.Fatalf("long title has %d runes", len([]rune(got)))
	}
}

// A harness line ahead of the owner's first message is the runtime's own
// word — the title model reads the owner's line, and the harness note
// never counts as a user turn or leaks into the prompt.
func TestAutoTitleSkipsHarnessLine(t *testing.T) {
	var asked atomic.Value
	handler := func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if strings.Contains(string(raw), "You name chat threads") {
			asked.Store(string(raw))
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": "\"Deploy day.\""}, "finish_reason": "stop"}},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": "pong"}, "finish_reason": "stop"}},
		})
	}
	app, _ := fixture(t, handler)
	ctx := t.Context()

	conv, err := aggregate.NewConversation("c_harness")
	if err != nil {
		t.Fatal(err)
	}
	nudge, err := entity.NewMessage(enum.RoleUser, "Continue where you left off.")
	if err != nil {
		t.Fatal(err)
	}
	nudge.SetUserType(enum.LLMUserTypeHarness)
	owner, err := entity.NewMessage(enum.RoleUser, "what day do we deploy?")
	if err != nil {
		t.Fatal(err)
	}
	reply, err := entity.NewMessage(enum.RoleAssistant, "Fridays.")
	if err != nil {
		t.Fatal(err)
	}
	conv.Append(nudge)
	conv.Append(owner)
	conv.Append(reply)
	conv.SetTitle("what day do we deploy?")
	if err := app.deps.Convs.Save(ctx, conv); err != nil {
		t.Fatal(err)
	}
	for _, m := range conv.Messages() {
		if _, err := app.deps.Convs.AppendMessage(ctx, "c_harness", m); err != nil {
			t.Fatal(err)
		}
	}

	app.UseUtility(func() UtilityRole { return UtilityRole{Provider: "gw1", Model: "m1"} })
	if err := app.AutoTitle(ctx, "c_harness"); err != nil {
		t.Fatal(err)
	}
	raw, _ := asked.Load().(string)
	if raw == "" {
		t.Fatal("the title model was never asked — the harness line must not count as the only user turn")
	}
	if strings.Contains(raw, "left off") {
		t.Fatalf("harness line reached the title prompt:\n%s", raw)
	}
	if !strings.Contains(raw, "what day do we deploy?") {
		t.Fatalf("owner line missing from the title prompt:\n%s", raw)
	}
}

// The title request carries the owner's first line alone. Harness notes,
// the assistant's reply, and hydration records may all hold profile or
// instruction text — none of it may reach the title model, and an empty
// owner line keeps the default title instead of asking for an invention.
func TestAutoTitleReadsOwnerLineOnly(t *testing.T) {
	var asked atomic.Value
	var titleCalls atomic.Int32
	handler := func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if strings.Contains(string(raw), "You name chat threads") {
			titleCalls.Add(1)
			asked.Store(string(raw))
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": "\"Deploy day.\""}, "finish_reason": "stop"}},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": "pong"}, "finish_reason": "stop"}},
		})
	}
	app, _ := fixture(t, handler)
	ctx := t.Context()

	conv, err := aggregate.NewConversation("c_title_owner")
	if err != nil {
		t.Fatal(err)
	}
	nudge, err := entity.NewMessage(enum.RoleUser, "Continue where you left off. SENTINEL_SOUL_7731")
	if err != nil {
		t.Fatal(err)
	}
	nudge.SetUserType(enum.LLMUserTypeHarness)
	owner, err := entity.NewMessage(enum.RoleUser, "what day do we deploy?")
	if err != nil {
		t.Fatal(err)
	}
	reply, err := entity.NewMessage(enum.RoleAssistant, "Fridays — SENTINEL_USER_7731 noted.")
	if err != nil {
		t.Fatal(err)
	}
	record, err := entity.NewMessage(enum.RoleSystem, "=== soul.md ===\nSENTINEL_SOUL_7731: cite the profile files.")
	if err != nil {
		t.Fatal(err)
	}
	conv.Append(nudge)
	conv.Append(owner)
	conv.Append(reply)
	conv.Append(record)
	conv.SetTitle("what day do we deploy?")
	if err := app.deps.Convs.Save(ctx, conv); err != nil {
		t.Fatal(err)
	}
	for _, m := range conv.Messages() {
		if _, err := app.deps.Convs.AppendMessage(ctx, "c_title_owner", m); err != nil {
			t.Fatal(err)
		}
	}

	app.UseUtility(func() UtilityRole { return UtilityRole{Provider: "gw1", Model: "m1"} })
	if err := app.AutoTitle(ctx, "c_title_owner"); err != nil {
		t.Fatal(err)
	}
	raw, _ := asked.Load().(string)
	if raw == "" {
		t.Fatal("the title model was never asked")
	}
	if strings.Contains(raw, "SENTINEL") {
		t.Fatalf("harness, answer, or hydration text reached the title prompt:\n%s", raw)
	}
	if strings.Contains(raw, "Assistant:") || strings.Contains(raw, "left off") {
		t.Fatalf("non-owner text reached the title prompt:\n%s", raw)
	}
	if !strings.Contains(raw, "what day do we deploy?") {
		t.Fatalf("owner line missing from the title prompt:\n%s", raw)
	}
	// Quoted, not bare: the request reads as naming, not as a message to answer.
	if !strings.Contains(raw, "do not answer it") {
		t.Fatalf("owner line reached the title model unframed:\n%s", raw)
	}
	got, err := app.deps.Convs.Load(ctx, "c_title_owner")
	if err != nil {
		t.Fatal(err)
	}
	if got.Title() != "Deploy day" {
		t.Fatalf("title = %q, want %q", got.Title(), "Deploy day")
	}

	// An owner line with no text keeps the default title: the model is
	// not asked to invent one.
	empty, err := aggregate.NewConversation("c_title_empty")
	if err != nil {
		t.Fatal(err)
	}
	blank, err := entity.NewMessage(enum.RoleUser, "   ")
	if err != nil {
		t.Fatal(err)
	}
	empty.Append(blank)
	empty.Append(reply)
	empty.SetTitle("")
	if err := app.deps.Convs.Save(ctx, empty); err != nil {
		t.Fatal(err)
	}
	for _, m := range empty.Messages() {
		if _, err := app.deps.Convs.AppendMessage(ctx, "c_title_empty", m); err != nil {
			t.Fatal(err)
		}
	}
	if err := app.AutoTitle(ctx, "c_title_empty"); err != nil {
		t.Fatal(err)
	}
	if got := titleCalls.Load(); got != 1 {
		t.Fatalf("title calls = %d, want 1 — an empty owner line must not reach the model", got)
	}
}
