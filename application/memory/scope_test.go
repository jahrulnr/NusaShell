package appmemory

import (
	"context"
	"testing"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// Owner memory is the owner's: a contact-scoped turn whose grant carries no
// owner memory is refused on every memory entry point — empty recall,
// named recall, query recall, the index, and writes — while the owner's own
// context keeps working on the same saved rows.
func TestContactScopeDeniesOwnerMemory(t *testing.T) {
	app, _, _ := setup(t, &embedder{})
	ctx := context.Background()
	if _, err := app.Save(ctx, "c_proj", SaveInput{Name: "terse", Type: "feedback", Description: "Owner wants short replies", Body: "Keep it short."}); err != nil {
		t.Fatal(err)
	}

	denied := valueobject.AccessRules{
		Tools:       []valueobject.AccessCategory{valueobject.AccessReadWorkspace},
		Folders:     []string{"/work"},
		MemoryScope: valueobject.MemoryScopeNone,
	}
	scoped := dservice.WithContactAccess(ctx, denied)

	for name, call := range map[string]func() error{
		"recall empty": func() error { _, err := app.Recall(scoped, "c_proj", RecallInput{}); return err },
		"recall named": func() error {
			_, err := app.Recall(scoped, "c_proj", RecallInput{Names: []string{"terse"}})
			return err
		},
		"recall query": func() error { _, err := app.Recall(scoped, "c_proj", RecallInput{Query: "short"}); return err },
		"index":        func() error { _, err := app.Index(scoped, "c_proj"); return err },
		"save": func() error {
			_, err := app.Save(scoped, "c_proj", SaveInput{Name: "x", Type: "user", Description: "d", Body: "b"})
			return err
		},
		"mark":   func() error { _, err := app.Mark(scoped, "c_proj", "terse", "", "", "", ""); return err },
		"forget": func() error { _, err := app.Forget(scoped, "c_proj", "terse", "", "", ""); return err },
	} {
		if err := call(); err == nil || code(err) != 403 {
			t.Errorf("%s under denied scope = %v, want 403", name, err)
		}
	}

	// The owner's unscoped context is untouched by the denial.
	if res, err := app.Recall(ctx, "c_proj", RecallInput{Names: []string{"terse"}}); err != nil || len(res.Memories) != 1 {
		t.Fatalf("owner recall = %v %v, want the saved row", res, err)
	}
}
