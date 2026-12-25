package repoplugin

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

func saveAccountPlugin(t *testing.T, r *Repository, name string) valueobject.PluginID {
	t.Helper()
	id, err := valueobject.NewPluginID(name, "direct")
	if err != nil {
		t.Fatal(err)
	}
	source := valueobject.PluginSource{Kind: enum.PluginSourcePath, Path: "/tmp/" + name}
	p, err := aggregate.NewPlugin(id, "1", source, time.Unix(100, 0))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Save(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestPluginAccountsCRUD(t *testing.T) {
	r, _ := openRepository(t)
	ctx := context.Background()
	id := saveAccountPlugin(t, r, "mail")

	account := valueobject.PluginAccount{
		ID:          "work",
		Config:      valueobject.PluginConfigValues{"address": "me@example.com", "allow_write": "true"},
		PasswordRef: "plugin/mail@direct/accounts/work/abc",
	}
	if err := r.SaveAccount(ctx, id, account, true); err != nil {
		t.Fatal(err)
	}
	got, err := r.GetAccount(ctx, id, "work")
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != "work" || got.Config["address"] != "me@example.com" || got.Config["allow_write"] != "true" || got.PasswordRef != account.PasswordRef {
		t.Fatalf("account = %+v", got)
	}

	// Duplicate create is a conflict, update of a missing row a 404.
	if err := r.SaveAccount(ctx, id, account, true); apperror.As(err).StatusCode() != 409 {
		t.Fatalf("duplicate create = %v", err)
	}
	missing := valueobject.PluginAccount{ID: "ghost", Config: valueobject.PluginConfigValues{}}
	if err := r.SaveAccount(ctx, id, missing, false); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("update missing = %v", err)
	}
	if _, err := r.GetAccount(ctx, id, "ghost"); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("get missing = %v", err)
	}

	// Update replaces config and ref wholesale.
	account.Config = valueobject.PluginConfigValues{"address": "other@example.com"}
	account.PasswordRef = ""
	if err := r.SaveAccount(ctx, id, account, false); err != nil {
		t.Fatal(err)
	}
	got, err = r.GetAccount(ctx, id, "work")
	if err != nil {
		t.Fatal(err)
	}
	if got.Config["address"] != "other@example.com" || got.PasswordRef != "" {
		t.Fatalf("updated account = %+v", got)
	}
	if _, ok := got.Config["allow_write"]; ok {
		t.Fatal("update kept a dropped key")
	}

	if err := r.DeleteAccount(ctx, id, "work"); err != nil {
		t.Fatal(err)
	}
	if err := r.DeleteAccount(ctx, id, "work"); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("double delete = %v", err)
	}
}

func TestPluginAccountsListOrderFilterPage(t *testing.T) {
	r, _ := openRepository(t)
	ctx := context.Background()
	id := saveAccountPlugin(t, r, "mail")

	// Insert out of order; listing must come back sorted by id.
	for _, alias := range []string{"zed", "amy", "mike"} {
		account := valueobject.PluginAccount{ID: alias, Config: valueobject.PluginConfigValues{
			"address": alias + "@example.com",
		}}
		if err := r.SaveAccount(ctx, id, account, true); err != nil {
			t.Fatal(err)
		}
	}
	// A second plugin's accounts must not leak into the listing.
	other := saveAccountPlugin(t, r, "other")
	if err := r.SaveAccount(ctx, other, valueobject.PluginAccount{ID: "amy", Config: valueobject.PluginConfigValues{}}, true); err != nil {
		t.Fatal(err)
	}

	all, err := r.ListAccounts(ctx, id, "", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 || all[0].ID != "amy" || all[1].ID != "mike" || all[2].ID != "zed" {
		t.Fatalf("order = %+v", all)
	}

	// Query matches the alias or the address setting, case-insensitively —
	// never the rest of the stored config.
	byAlias, err := r.ListAccounts(ctx, id, "AMY", 0, 0)
	if err != nil || len(byAlias) != 1 || byAlias[0].ID != "amy" {
		t.Fatalf("alias query = %+v %v", byAlias, err)
	}
	byAddress, err := r.ListAccounts(ctx, id, "zed@EXAMPLE", 0, 0)
	if err != nil || len(byAddress) != 1 || byAddress[0].ID != "zed" {
		t.Fatalf("address query = %+v %v", byAddress, err)
	}
	if none, err := r.ListAccounts(ctx, id, "nomatch", 0, 0); err != nil || len(none) != 0 {
		t.Fatalf("miss query = %+v %v", none, err)
	}

	page1, err := r.ListAccounts(ctx, id, "", 2, 0)
	if err != nil || len(page1) != 2 || page1[0].ID != "amy" || page1[1].ID != "mike" {
		t.Fatalf("page1 = %+v %v", page1, err)
	}
	page2, err := r.ListAccounts(ctx, id, "", 2, 2)
	if err != nil || len(page2) != 1 || page2[0].ID != "zed" {
		t.Fatalf("page2 = %+v %v", page2, err)
	}

	// A setting that is not the address never matches the query.
	if err := r.SaveAccount(ctx, id, valueobject.PluginAccount{ID: "note", Config: valueobject.PluginConfigValues{
		"address": "note@example.com", "username": "findme"}}, true); err != nil {
		t.Fatal(err)
	}
	if none, err := r.ListAccounts(ctx, id, "findme", 0, 0); err != nil || len(none) != 0 {
		t.Fatalf("non-address setting query = %+v %v", none, err)
	}
}

func TestPluginAccountsPagingAndScale(t *testing.T) {
	r, _ := openRepository(t)
	ctx := context.Background()
	id := saveAccountPlugin(t, r, "mail")

	const total = 5000
	for i := 0; i < total; i++ {
		alias := fmt.Sprintf("acct_%04d", i)
		account := valueobject.PluginAccount{ID: alias, Config: valueobject.PluginConfigValues{
			"address": fmt.Sprintf("user%d@example.com", i),
		}, PasswordRef: "ref/" + alias}
		if err := r.SaveAccount(ctx, id, account, true); err != nil {
			t.Fatal(err)
		}
	}

	// Page through everything; ids must stay sorted and complete.
	seen := 0
	for offset := 0; ; offset += 500 {
		page, err := r.ListAccounts(ctx, id, "", 500, offset)
		if err != nil {
			t.Fatal(err)
		}
		for i, account := range page {
			want := fmt.Sprintf("acct_%04d", offset+i)
			if account.ID != want {
				t.Fatalf("row %d = %q, want %q", offset+i, account.ID, want)
			}
		}
		seen += len(page)
		if len(page) < 500 {
			break
		}
	}
	if seen != total {
		t.Fatalf("paged %d of %d", seen, total)
	}

	// A filtered scan over the same table stays correct at scale.
	matches, err := r.ListAccounts(ctx, id, "user4999@", 0, 0)
	if err != nil || len(matches) != 1 || matches[0].ID != "acct_4999" {
		t.Fatalf("filtered = %+v %v", matches, err)
	}

	// Deleting the plugin cascades its accounts.
	if err := r.Delete(ctx, id); err != nil {
		t.Fatal(err)
	}
	left, err := r.ListAccounts(ctx, id, "", 0, 0)
	if err != nil || len(left) != 0 {
		t.Fatalf("after cascade = %+v %v", left, err)
	}
}

func TestPluginAccountsHasReadyAccount(t *testing.T) {
	r, _ := openRepository(t)
	ctx := context.Background()
	id := saveAccountPlugin(t, r, "mail")

	ready, err := r.HasReadyAccount(ctx, id)
	if err != nil || ready {
		t.Fatalf("empty = %v %v", ready, err)
	}
	pending := valueobject.PluginAccount{ID: "pending", Config: valueobject.PluginConfigValues{}}
	if err := r.SaveAccount(ctx, id, pending, true); err != nil {
		t.Fatal(err)
	}
	if ready, err = r.HasReadyAccount(ctx, id); err != nil || ready {
		t.Fatalf("pending only = %v %v", ready, err)
	}
	ready1 := valueobject.PluginAccount{ID: "ready1", Config: valueobject.PluginConfigValues{}, PasswordRef: "ref/1"}
	if err := r.SaveAccount(ctx, id, ready1, true); err != nil {
		t.Fatal(err)
	}
	if ready, err = r.HasReadyAccount(ctx, id); err != nil || !ready {
		t.Fatalf("with ref = %v %v", ready, err)
	}

	// ListReadyAccounts returns only ref-bearing rows, ordered by id.
	readyRows, err := r.ListReadyAccounts(ctx, id)
	if err != nil || len(readyRows) != 1 || readyRows[0].ID != "ready1" {
		t.Fatalf("ready rows = %+v %v", readyRows, err)
	}
}
