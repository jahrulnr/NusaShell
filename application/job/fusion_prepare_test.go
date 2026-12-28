package job

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// A plain owner ACP turn reaches its own room store, and nothing selects or
// prepares another room merely because the runtime is ACP.
func TestAgentPromptAttachesItsOwnRoomStore(t *testing.T) {
	spy := &selectionSpy{}
	d := hydrationDeps(t, spy)
	runtime := agentFusionSetup(t, &d)
	conv := seedRoom(t, d.Convs, "room", "hi")
	if err := conv.BindAgent("claude"); err != nil {
		t.Fatal(err)
	}
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	if err := sendAgent(t, d, "room"); err != nil {
		t.Fatal(err)
	}
	if len(runtime.prompts) != 1 {
		t.Fatalf("prompts = %d", len(runtime.prompts))
	}
	folder, err := d.Convs.RoomFolder(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	got := runtime.prompts[0]
	if !slices.Equal(got.RoomFolders, []string{folder}) || !slices.Equal(got.ExtraFolders, []string{folder}) {
		t.Fatalf("room folders = %v extra = %v, want only %q", got.RoomFolders, got.ExtraFolders, folder)
	}
	rooms, err := d.Convs.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(rooms) != 1 {
		t.Fatalf("rooms = %+v, want no prepared companion for a plain room", rooms)
	}
}

// The ACP fusion lead's first turn reserves its sidekick room before the
// lead session opens, so both room stores are already in the same prompt
// roots. The prepared room itself neither loads nor receives a prompt until
// the first handoff activates it.
func TestAgentFusionLeadPreparesSidekickRoomStoreBeforeFirstBrief(t *testing.T) {
	spy := &selectionSpy{}
	d := hydrationDeps(t, spy)
	runtime := agentFusionSetup(t, &d)
	fusions := &memFusions{m: map[string]*aggregate.Fusion{}}
	d.Fusions = fusions
	agentBinding, _ := valueobject.NewAgentBinding("claude", "")
	leadSide, err := valueobject.NewFusionSide(agentBinding, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	fusionWith(t, fusions, leadSide, providerSide(t, enum.Effort("")))
	if err := sendFresh(t, d, "lead", "", "", SendOptions{Fusion: "fusion_t"}); err != nil {
		t.Fatal(err)
	}
	if len(runtime.prompts) != 1 {
		t.Fatalf("prompts = %d, want only the lead's first prompt", len(runtime.prompts))
	}
	side, ok, err := d.Convs.Sidekick(t.Context(), "lead")
	if err != nil || !ok {
		t.Fatalf("prepared sidekick lookup = %+v ok=%v err=%v", side, ok, err)
	}
	if !side.SidekickPrepared || side.SidekickOf != "lead" {
		t.Fatalf("prepared sidekick projection = %+v", side)
	}
	// The reservation names its role: the lead's own label with "-sidekick"
	// after it, so the room never draws an animal the owner's threads share.
	lead, err := d.Convs.Load(t.Context(), "lead")
	if err != nil {
		t.Fatal(err)
	}
	if want := lead.Label() + "-sidekick"; side.Label != want {
		t.Fatalf("prepared sidekick label = %q, want %q", side.Label, want)
	}
	leadFolder, err := d.Convs.RoomFolder(t.Context(), "lead")
	if err != nil {
		t.Fatal(err)
	}
	sideFolder, err := d.Convs.RoomFolder(t.Context(), side.ID)
	if err != nil {
		t.Fatal(err)
	}
	got := runtime.prompts[0]
	if !slices.Equal(got.RoomFolders, []string{leadFolder, sideFolder}) || !slices.Equal(got.ExtraFolders, []string{leadFolder, sideFolder}) {
		t.Fatalf("first lead roots: rooms=%v extra=%v, want lead then sidekick store", got.RoomFolders, got.ExtraFolders)
	}
	if _, err := d.Convs.Load(t.Context(), side.ID); apperror.As(err).StatusCode() != 409 {
		t.Fatalf("prepared Load err = %v, want 409 first-handoff refusal", err)
	}
	rows, err := d.Convs.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("raw rooms = %+v, want lead plus the prepared reservation", rows)
	}
}

// Room stores merge after project folders without repeating the cwd or a
// spelling that differs only by lexical cleanup; first occurrence wins.
func TestMergeRoomFoldersDedupesStableAndDropsCwd(t *testing.T) {
	cwd := filepath.Join(t.TempDir(), "work")
	one := filepath.Join(t.TempDir(), "one")
	two := filepath.Join(t.TempDir(), "two")
	project := filepath.Join(t.TempDir(), "project")
	extra := []string{project, filepath.Join(one, "..", filepath.Base(one))}
	rooms := []string{one, two, cwd, project}
	want := []string{filepath.Clean(project), filepath.Clean(one), filepath.Clean(two)}
	if got := mergeRoomFolders(extra, rooms, cwd); !slices.Equal(got, want) {
		t.Fatalf("merge = %v, want %v", got, want)
	}
}
