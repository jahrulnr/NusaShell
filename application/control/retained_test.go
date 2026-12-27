package appcontrol

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
)

// retainedLookup seeds the hidden sidekick's history without putting it in
// the broker's visible Info/List projection, then installs the same narrow
// exact-id predicate production wires from the raw repository.
func retainedLookup(t *testing.T, app *App, rooms *fakeRooms, detachedAt time.Time, calls *int) drepo.ConversationInfo {
	t.Helper()
	rooms.add("c_side", enum.RoleUser, "handoff")
	rooms.add("c_side", enum.RoleAssistant, "final handoff")
	info := drepo.ConversationInfo{
		ID:                 "c_side",
		Label:              "fox",
		Title:              "Detached handoff",
		SidekickOf:         "c_self",
		ProjectID:          "p1",
		MessageCount:       2,
		SidekickDetachedAt: detachedAt,
	}
	app.UseRetainedSidekicks(func(_ context.Context, lead, id string) (drepo.ConversationInfo, error) {
		if calls != nil {
			*calls++
		}
		if id != info.ID || !info.RetainedSidekickFor(lead, time.Now().UTC()) {
			return drepo.ConversationInfo{}, apperror.NewNotFoundError("conversation "+id, nil)
		}
		return info, nil
	})
	return info
}

func TestReadRetainedSidekickExactIDBeforeExpiry(t *testing.T) {
	app, rooms, _ := setup(t)
	calls := 0
	retainedLookup(t, app, rooms, time.Now().Add(-time.Hour), &calls)

	out, err := app.Read(context.Background(), "c_self", ReadInput{Thread: "c_side"})
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("retained lookups = %d, want one exact-id fallback", calls)
	}
	thread := out["thread"].(Thread)
	if thread.ID != "c_side" || thread.Label != "fox" {
		t.Fatalf("retained thread = %+v", thread)
	}
	msgs := out["messages"].([]Message)
	if len(msgs) != 2 || msgs[1].Text != "final handoff" {
		t.Fatalf("retained messages = %+v", msgs)
	}
}

func TestRetainedSidekickFallbackRefusesExpiryOtherLeadScopedAndLabels(t *testing.T) {
	app, rooms, _ := setup(t)
	now := time.Now().UTC()
	calls := 0
	retainedLookup(t, app, rooms, now.Add(-time.Hour), &calls)
	ctx := context.Background()

	if _, err := app.Read(ctx, "c_other", ReadInput{Thread: "c_side"}); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("other lead read err=%v, want 404", err)
	}
	if calls != 1 {
		t.Fatalf("other-lead lookup count = %d, want the exact hook consulted once", calls)
	}

	expired := drepo.ConversationInfo{ID: "c_expired", SidekickOf: "c_self", SidekickDetachedAt: now.Add(-valueobject.SidekickRetention)}
	app.UseRetainedSidekicks(func(_ context.Context, lead, id string) (drepo.ConversationInfo, error) {
		if id == expired.ID && expired.RetainedSidekickFor(lead, now) {
			return expired, nil
		}
		return drepo.ConversationInfo{}, apperror.NewNotFoundError("conversation "+id, nil)
	})
	if _, err := app.Read(ctx, "c_self", ReadInput{Thread: expired.ID}); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("at-expiry read err=%v, want 404", err)
	}

	calls = 0
	retainedLookup(t, app, rooms, now.Add(-time.Hour), &calls)
	scoped := dservice.WithContactAccess(ctx, valueobject.AccessRules{})
	if _, err := app.Read(scoped, "c_self", ReadInput{Thread: "c_side"}); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("contact-scoped read err=%v, want 404", err)
	}
	if calls != 0 {
		t.Fatalf("scoped fallback lookups = %d, want none", calls)
	}

	if _, err := app.Read(ctx, "c_self", ReadInput{Thread: "@fox"}); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("label read err=%v, want hidden-label 404", err)
	}
	if calls != 0 {
		t.Fatalf("label fallback lookups = %d, want none", calls)
	}
	if _, err := app.Send(ctx, "c_self", SendInput{Thread: "c_side", Text: "wake"}); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("mutation err=%v, want hidden-room 404", err)
	}
	if calls != 0 {
		t.Fatalf("mutation fallback lookups = %d, want none", calls)
	}
}

func TestExportRetainedSidekickOnlyForExplicitSingleThread(t *testing.T) {
	app, rooms, _ := setup(t)
	retainedLookup(t, app, rooms, time.Now().Add(-time.Hour), nil)
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "c_self"), 0o700); err != nil {
		t.Fatal(err)
	}
	outputs, err := repoconversation.NewToolOutputRepository(root)
	if err != nil {
		t.Fatal(err)
	}
	app.outputs = outputs
	ctx := context.Background()

	out, err := app.Export(ctx, "c_self", ExportInput{Thread: "c_side"})
	if err != nil {
		t.Fatal(err)
	}
	path := out["path"].(string)
	if !strings.HasPrefix(path, filepath.Join(root, "c_self")+string(os.PathSeparator)) {
		t.Fatalf("export path = %q, want reserved under the original lead's output store", path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "final handoff") {
		t.Fatalf("export lacks retained handoff: %s", raw)
	}
	thread := out["thread"].(Thread)
	if thread.ID != "c_side" || out["threads"] != 1 {
		t.Fatalf("export identity = %+v threads=%v", thread, out["threads"])
	}

	calls := 0
	retainedLookup(t, app, rooms, time.Now().Add(-time.Hour), &calls)
	if _, err := app.Export(ctx, "c_self", ExportInput{Project: "Site"}); err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatalf("project export fallback lookups = %d, want none", calls)
	}
}
