package job

import (
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// An automation's send on a fusion that no longer exists fails naming the
// id — it must not fall back to the explicit runtime picks the way an
// interactive first binding does.
func TestAutomationSendOnMissingFusionFailsNamingIt(t *testing.T) {
	spy := &selectionSpy{}
	d := hydrationDeps(t, spy)
	d.Fusions = &memFusions{m: map[string]*aggregate.Fusion{}}
	err := sendInRoom(t, d, "freshroom", SendOptions{
		Fusion: "fusion_gone",
		Origin: valueobject.TurnOrigin{Kind: enum.TurnOriginAutomation, Name: "Pair"},
	})
	if err == nil || !strings.Contains(err.Error(), "fusion_gone") {
		t.Fatalf("err = %v, want the missing fusion named", err)
	}
}

// The same send on a room already leading that fusion passes the guard;
// once the fusion is deleted mid-flight the turn's own fusion read fails
// closed instead of devolving the room to its lead alone.
func TestAutomationSendOnReboundRoomIsRefused(t *testing.T) {
	spy := &selectionSpy{}
	d := hydrationDeps(t, spy)
	d.Fusions = &memFusions{m: map[string]*aggregate.Fusion{}}
	conv := seedRoom(t, d.Convs, "room", "hi")
	if err := conv.SetFusion("fusion_t"); err != nil {
		t.Fatal(err)
	}
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	opts := SendOptions{
		Fusion: "fusion_other",
		Origin: valueobject.TurnOrigin{Kind: enum.TurnOriginAutomation, Name: "Pair"},
	}
	err := sendInRoom(t, d, "room", opts)
	if err == nil || apperror.As(err).StatusCode() != 409 || !strings.Contains(err.Error(), "fusion_other") {
		t.Fatalf("err = %v, want a 409 naming the required fusion", err)
	}
}

// A kept room still leading the required fusion whose fusion was deleted
// before the turn's side resolution fails the turn rather than running
// the lead's picks alone.
func TestAutomationSendOnDeletedFusionFailsClosed(t *testing.T) {
	spy := &selectionSpy{}
	d := hydrationDeps(t, spy)
	fusions := &memFusions{m: map[string]*aggregate.Fusion{}}
	d.Fusions = fusions
	conv := seedRoom(t, d.Convs, "room", "hi")
	if err := conv.SetFusion("fusion_t"); err != nil {
		t.Fatal(err)
	}
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	if err := fusions.Delete(t.Context(), "fusion_t"); err != nil {
		t.Fatal(err)
	}
	err := sendInRoom(t, d, "room", SendOptions{
		Fusion: "fusion_t",
		Origin: valueobject.TurnOrigin{Kind: enum.TurnOriginAutomation, Name: "Pair"},
	})
	if err == nil || !strings.Contains(err.Error(), "fusion_t") {
		t.Fatalf("err = %v, want the deleted fusion named", err)
	}
}
