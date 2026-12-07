package deliverymcp

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appboard "github.com/jahrulnr/nusashell/application/board"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoboard "github.com/jahrulnr/nusashell/infrastructure/repository/board"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	repoupload "github.com/jahrulnr/nusashell/infrastructure/repository/upload"
	"github.com/jahrulnr/nusashell/migration"
)

type boardRooms map[string]drepo.ConversationInfo

func (r boardRooms) Info(_ context.Context, id string) (drepo.ConversationInfo, error) {
	if info, ok := r[id]; ok {
		return info, nil
	}
	return drepo.ConversationInfo{}, apperror.NewNotFoundError("conversation "+id, nil)
}
func (r boardRooms) List(context.Context) ([]drepo.ConversationInfo, error) {
	out := make([]drepo.ConversationInfo, 0, len(r))
	for _, info := range r {
		out = append(out, info)
	}
	return out, nil
}

func boardCatalogFixture(t *testing.T) Catalog {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(context.Background(), filepath.Join(dir, "n.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	files, err := repoupload.New(filepath.Join(dir, "files"))
	if err != nil {
		t.Fatal(err)
	}
	app := appboard.New(repoboard.New(db), boardRooms{
		"c_a":  {ID: "c_a", ProjectID: "p_1", Label: "fox", Title: "Fox"},
		"c_b":  {ID: "c_b", ProjectID: "p_1", Label: "bear", Title: "Bear"},
		"c_no": {ID: "c_no", Label: "free", Title: "Free"},
	}, files, nil, appboard.Options{WakeDelay: time.Second})
	t.Cleanup(app.Close)
	return Board(app, func(context.Context, string, string) (appboard.FileInput, error) {
		return appboard.FileInput{Name: "note.txt", MediaType: "text/plain", Data: []byte("evidence")}, nil
	})
}

func callBoard(t *testing.T, cat Catalog, self, tool, args string) (string, error) {
	t.Helper()
	res, err := cat.Call(context.Background(), self, tool, json.RawMessage(args))
	if err != nil {
		return "", err
	}
	return res.Content[0].Text, nil
}

func TestBoardCatalogScopeCreateListAndMeAssignee(t *testing.T) {
	cat := boardCatalogFixture(t)
	for _, tool := range []string{"list", "get", "create", "update", "comment", "watch", "unwatch", "archive", "restore", "delete"} {
		if !cat.Has(tool) {
			t.Fatalf("missing tool %s", tool)
		}
	}
	if _, err := callBoard(t, cat, "c_no", "list", `{}`); err == nil || !strings.Contains(err.Error(), "not in a project") {
		t.Fatalf("non-project thread err=%v", err)
	}
	out, err := callBoard(t, cat, "c_a", "create", `{"title":"Fix login","body":"owner sees this","kind":"bug","assignee":"me"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"ref": "#1"`) {
		t.Fatalf("create: %s", out)
	}
	out, err = callBoard(t, cat, "c_a", "list", `{"query":"login","assignee":"me"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "1 of 1 tickets") || !strings.Contains(out, "#1 [bug · backlog · medium] Fix login") || !strings.Contains(out, "@fox") {
		t.Fatalf("list: %s", out)
	}
	out, err = callBoard(t, cat, "c_a", "get", `{"ref":"#1"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"watching": true`) || !strings.Contains(out, `"description"`) && !strings.Contains(out, `"body"`) {
		t.Fatalf("get: %s", out)
	}
}
