package appcontact

import (
	"slices"
	"testing"
)

func TestDirectoryPageCarriesOwner(t *testing.T) {
	a, _, ctx := setup(t)
	owner, err := a.Create(ctx, CreateInput{Name: "Owner", Policy: "owner"})
	if err != nil {
		t.Fatal(err)
	}
	guest, err := a.Create(ctx, CreateInput{Name: "Ana", Policy: "trusted"})
	if err != nil {
		t.Fatal(err)
	}
	a.UseDirectory(fakeDirectory{})

	ownerKey := func(t *testing.T, p DirectoryPage) {
		t.Helper()
		if p.Owner == nil || p.Owner.Key != "contact:"+owner.ID {
			t.Fatalf("owner %+v want contact:%s", p.Owner, owner.ID)
		}
	}

	p0, err := a.DirectoryPage(ctx, DirectoryQuery{Kind: "person", Limit: 200})
	if err != nil {
		t.Fatal(err)
	}
	ownerKey(t, p0)
	if p0.Items[0].Key != "contact:"+owner.ID {
		t.Fatalf("items[0] = %s want owner first", p0.Items[0].Key)
	}
	if p0.Counts.People != 2 {
		t.Fatalf("counts people %d", p0.Counts.People)
	}

	pq, err := a.DirectoryPage(ctx, DirectoryQuery{Kind: "person", Query: "nope", Limit: 200})
	if err != nil {
		t.Fatal(err)
	}
	ownerKey(t, pq)
	if slices.Contains(pageKeys(t, pq), "contact:"+guest.ID) {
		t.Fatal("query should drop guest from items")
	}

	pb, err := a.DirectoryPage(ctx, DirectoryQuery{Kind: "person", Filter: "blocked", Limit: 200})
	if err != nil {
		t.Fatal(err)
	}
	ownerKey(t, pb)

	p1, err := a.DirectoryPage(ctx, DirectoryQuery{Kind: "person", Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	ownerKey(t, p1)
	p2, err := a.DirectoryPage(ctx, DirectoryQuery{Kind: "person", Limit: 1, Cursor: p1.Next})
	if err != nil {
		t.Fatal(err)
	}
	ownerKey(t, p2)

	gp, err := a.DirectoryPage(ctx, DirectoryQuery{Kind: "group", Limit: 200})
	if err != nil {
		t.Fatal(err)
	}
	if gp.Owner != nil {
		t.Fatalf("group owner %v", gp.Owner)
	}
}

func TestDirectoryPageOwnerNilWithoutContact(t *testing.T) {
	a, _, ctx := setup(t)
	guest, err := a.Create(ctx, CreateInput{Name: "Ana", Policy: "trusted"})
	if err != nil {
		t.Fatal(err)
	}
	a.UseDirectory(fakeDirectory{})
	p, err := a.DirectoryPage(ctx, DirectoryQuery{Kind: "person", Limit: 200})
	if err != nil {
		t.Fatal(err)
	}
	if p.Owner != nil {
		t.Fatalf("owner %v", p.Owner)
	}
	if p.Items[0].Key != "contact:"+guest.ID {
		t.Fatalf("items %v", pageKeys(t, p))
	}
}
