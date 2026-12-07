package valueobject

import "testing"

func TestBoardActors(t *testing.T) {
	owner := OwnerActor()
	if !owner.IsOwner() || owner.IsZero() || owner.Kind != BoardActorKindOwner || owner.ID != "" || owner.Name != "owner" {
		t.Fatalf("owner actor = %+v", owner)
	}
	labeled := ThreadActor("c_1", "fox", "Fox room")
	if labeled.IsOwner() || labeled.Name != "@fox" || labeled.ID != "c_1" {
		t.Fatalf("labeled thread actor = %+v", labeled)
	}
	titled := ThreadActor("c_2", "", "Backend room")
	if titled.Name != "Backend room" {
		t.Fatalf("title fallback = %+v", titled)
	}
	if !(BoardActor{}).IsZero() {
		t.Fatal("zero actor not reported zero")
	}
}
