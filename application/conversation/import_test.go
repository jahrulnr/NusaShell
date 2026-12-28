package appconversation

import (
	"context"
	"encoding/base64"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	repoupload "github.com/jahrulnr/nusashell/infrastructure/repository/upload"
)

// importConvs is the room port plus the live-publication seam the import
// use case asserts. Every method the flow does not own panics through the
// embedded interface.
type importConvs struct {
	drepo.Conversation
	infos      []drepo.ConversationInfo
	loadAt     map[string][]entity.Message
	loadErr    error
	deleteErr  error
	importErr  error
	importCall int
	imported   []drepo.ImportedRoom
	expected   []*drepo.RoomImportVersion
	deleted    []string
}

func (r *importConvs) List(context.Context) ([]drepo.ConversationInfo, error) {
	return r.infos, nil
}

func (r *importConvs) LoadAt(_ context.Context, id string, _, _ int) ([]entity.Message, error) {
	if r.loadErr != nil {
		return nil, r.loadErr
	}
	return r.loadAt[id], nil
}

func (r *importConvs) Delete(_ context.Context, id string) error {
	if r.deleteErr != nil {
		return r.deleteErr
	}
	r.deleted = append(r.deleted, id)
	return nil
}

func (r *importConvs) ImportLive(_ context.Context, room drepo.ImportedRoom, expected *drepo.RoomImportVersion) error {
	r.importCall++
	r.imported = append(r.imported, room)
	r.expected = append(r.expected, expected)
	return r.importErr
}

// importInputs is the durable queue read the confirm makes before it
// publishes; writes panic through the embedded port.
type importInputs struct {
	drepo.InputQueue
	queue    map[string][]entity.AcceptedInput
	claimed  map[string][]entity.AcceptedInput
	queueErr error
	purged   [][2]string
}

func (r *importInputs) Queue(_ context.Context, roomID, generation string, _ time.Time) ([]entity.AcceptedInput, error) {
	if r.queueErr != nil {
		return nil, r.queueErr
	}
	return r.queue[roomID+"@"+generation], nil
}

func (r *importInputs) Claimed(_ context.Context, roomID, generation string) ([]entity.AcceptedInput, error) {
	return r.claimed[roomID+"@"+generation], nil
}

func (r *importInputs) PurgeRoom(_ context.Context, roomID, generation string) error {
	r.purged = append(r.purged, [2]string{roomID, generation})
	return nil
}

func importUseApp(convs *importConvs, projects *planProjects, providers *planProviders, agents *planAgents, role config.ModelRole) *ConversationApp {
	app := &ConversationApp{}
	app.deps.Convs = convs
	app.deps.Projects = projects
	app.deps.Providers = providers
	app.deps.Agents = agents
	app.deps.Models.Threads = role
	return app
}

// importDoc is a valid unbound harness document: no project, no binding
// references, so the plan has nothing to fall back.
func importDoc(id string) ImportDocument {
	doc := planDoc()
	doc.ID = id
	doc.ProviderID, doc.ModelID = "", ""
	return doc
}

func importMsg(t *testing.T, id, content string) entity.Message {
	t.Helper()
	m, err := entity.NewMessage(enum.RoleUser, content)
	if err != nil {
		t.Fatal(err)
	}
	m.SetID(id)
	return m
}

// importFingerprint is the test's equality rule over the exported
// projection: ordered message ids and content.
func importFingerprint(msgs []entity.Message) (string, error) {
	parts := make([]string, 0, len(msgs))
	for _, m := range msgs {
		parts = append(parts, m.ID()+"="+m.Content())
	}
	return strings.Join(parts, "|"), nil
}

func importCoded(t *testing.T, err error, code string, status int) {
	t.Helper()
	ae := apperror.As(err)
	if ae == nil || ae.Code() != code || ae.StatusCode() != status {
		t.Fatalf("err = %v, want coded %s/%d", err, code, status)
	}
}

func TestPreviewImportNewRoom(t *testing.T) {
	convs := &importConvs{}
	app := importUseApp(convs, &planProjects{}, &planProviders{}, &planAgents{}, config.ModelRole{})
	doc := importDoc("c_new")
	doc.Messages = []entity.Message{importMsg(t, "m1", "hello")}

	prev, err := app.PreviewImport(t.Context(), doc, importFingerprint)
	if err != nil {
		t.Fatal(err)
	}
	if prev.ID != "c_new" || prev.Existing || prev.WillOverwrite || prev.NoOp {
		t.Fatalf("preview = %+v", prev)
	}
	if prev.State == "" || prev.Runtime != "harness" || prev.MessageCount != 1 {
		t.Fatalf("preview state/runtime/count = %q/%s/%d", prev.State, prev.Runtime, prev.MessageCount)
	}
	if prev.Label == "" || prev.Title != doc.Title {
		t.Fatalf("names = %q/%q", prev.Label, prev.Title)
	}
	if prev.Renames == nil || prev.Fallbacks == nil || prev.Warnings == nil {
		t.Fatal("preview arrays must be non-nil")
	}
	if !prev.ExportedAt.Equal(doc.ExportedAt) {
		t.Fatal("exportedAt not carried")
	}
	if convs.importCall != 0 || len(convs.deleted) != 0 {
		t.Fatal("preview wrote to the store")
	}
}

func TestImportCreatesRoom(t *testing.T) {
	convs := &importConvs{}
	inputs := &importInputs{}
	app := importUseApp(convs, &planProjects{}, &planProviders{}, &planAgents{}, config.ModelRole{})
	app.deps.Inputs = inputs
	var notified []string
	app.OnChanged(func(id string) { notified = append(notified, id) })

	doc := importDoc("c_new")
	doc.Messages = []entity.Message{importMsg(t, "m1", "hello")}
	usage, err := valueobject.NewUsage(3, 1, 2, 4)
	if err != nil {
		t.Fatal(err)
	}
	doc.Usage = usage
	doc.Pinned = true

	prev, err := app.PreviewImport(t.Context(), doc, importFingerprint)
	if err != nil {
		t.Fatal(err)
	}
	res, err := app.Import(t.Context(), doc, prev.State, importFingerprint)
	if err != nil {
		t.Fatal(err)
	}
	if convs.importCall != 1 {
		t.Fatalf("ImportLive calls = %d", convs.importCall)
	}
	room := convs.imported[0]
	if room.ID != "c_new" || room.Title != prev.Title || room.Label != prev.Label {
		t.Fatalf("room names = %q/%q, preview %q/%q", room.Label, room.Title, prev.Label, prev.Title)
	}
	if room.Environment != "local" || !room.Pinned || room.CreatedAt != doc.CreatedAt || !room.UpdatedAt.Equal(doc.UpdatedAt) {
		t.Fatalf("room fields = %+v", room)
	}
	if room.Usage.InputTokens != 3 || room.Usage.CacheReadTokens != 1 || room.Usage.CacheWriteTokens != 2 || room.Usage.OutputTokens != 4 {
		t.Fatalf("usage = %+v", room.Usage)
	}
	if len(room.Messages) != 1 || room.Messages[0].ID() != "m1" {
		t.Fatal("messages not carried")
	}
	if convs.expected[0] != nil {
		t.Fatal("create carried an expected version")
	}
	if res.Overwritten || res.NoOp || res.Existing {
		t.Fatalf("result = %+v", res.ImportPreview)
	}
	if len(notified) != 1 || notified[0] != "c_new" {
		t.Fatalf("notifications = %v", notified)
	}
	// A create cleans nothing.
	if len(convs.deleted) != 0 || len(inputs.purged) != 0 {
		t.Fatal("create ran removal cleanup")
	}
}

// importStoredRoom builds the stored projection an identical document
// must match field for field.
func importStoredRoom(t *testing.T, doc ImportDocument, generation string, msgs []entity.Message) drepo.ConversationInfo {
	t.Helper()
	u, err := valueobject.NewUsage(doc.Usage.InputTokens(), doc.Usage.CacheReadTokens(), doc.Usage.CacheWriteTokens(), doc.Usage.OutputTokens())
	if err != nil {
		t.Fatal(err)
	}
	return drepo.ConversationInfo{
		ID: doc.ID, Generation: generation, Title: doc.Title, Label: doc.Label,
		ProviderID: doc.ProviderID, ModelID: doc.ModelID,
		ProjectID: doc.ProjectID, Workspace: doc.Workspace,
		Environment: doc.Environment, Runtime: doc.Runtime, Pinned: doc.Pinned,
		Routing: doc.Routing, Usage: u,
		CreatedAt: doc.CreatedAt, UpdatedAt: doc.UpdatedAt,
		MessageCount: len(msgs),
	}
}

func TestImportIdenticalIsNoOp(t *testing.T) {
	doc := importDoc("c1")
	doc.Title, doc.Label = "Room", "foo"
	msgs := []entity.Message{importMsg(t, "m1", "one"), importMsg(t, "m2", "two")}
	doc.Messages = msgs
	info := importStoredRoom(t, doc, "g_old", msgs)

	convs := &importConvs{
		infos:  []drepo.ConversationInfo{info},
		loadAt: map[string][]entity.Message{"c1": msgs},
	}
	app := importUseApp(convs, &planProjects{}, &planProviders{snaps: []drepo.ProviderSnapshot{planProvider(t, "gw1", "m1")}}, &planAgents{}, config.ModelRole{})

	prev, err := app.PreviewImport(t.Context(), doc, importFingerprint)
	if err != nil {
		t.Fatal(err)
	}
	if !prev.Existing || !prev.NoOp || prev.WillOverwrite {
		t.Fatalf("preview = %+v", prev)
	}
	res, err := app.Import(t.Context(), doc, prev.State, importFingerprint)
	if err != nil {
		t.Fatal(err)
	}
	if convs.importCall != 0 {
		t.Fatal("identical import published")
	}
	if res.Overwritten || !res.NoOp {
		t.Fatalf("result = %+v", res.ImportPreview)
	}
}

func TestImportOverwritePublishesAndCleans(t *testing.T) {
	doc := importDoc("c1")
	doc.Title, doc.Label = "Room", "foo"
	oldMsgs := []entity.Message{importMsg(t, "m1", "old")}
	newMsgs := []entity.Message{importMsg(t, "m1", "old"), importMsg(t, "m2", "new")}
	doc.Messages = newMsgs
	info := importStoredRoom(t, doc, "g_old", oldMsgs)
	info.AgentID, info.AgentSession = "ag1", "sess1"

	convs := &importConvs{
		infos:  []drepo.ConversationInfo{info},
		loadAt: map[string][]entity.Message{"c1": oldMsgs},
	}
	inputs := &importInputs{}
	app := importUseApp(convs, &planProjects{}, &planProviders{}, &planAgents{}, config.ModelRole{})
	app.deps.Inputs = inputs
	var deletedRooms []string
	app.deps.OnDeleted = func(id string) { deletedRooms = append(deletedRooms, id) }
	app.mu.Lock()
	app.arrivals = map[string]valueobject.InputArrival{"c1": {}}
	app.machineTurns = map[string]int{"c1": 1}
	app.mu.Unlock()

	prev, err := app.PreviewImport(t.Context(), doc, importFingerprint)
	if err != nil {
		t.Fatal(err)
	}
	if !prev.WillOverwrite || prev.NoOp {
		t.Fatalf("preview = %+v", prev)
	}
	if len(prev.Warnings) == 0 || !strings.Contains(prev.Warnings[0], "picks") {
		t.Fatalf("overwrite warning = %v", prev.Warnings)
	}
	res, err := app.Import(t.Context(), doc, prev.State, importFingerprint)
	if err != nil {
		t.Fatal(err)
	}
	if convs.importCall != 1 {
		t.Fatalf("ImportLive calls = %d", convs.importCall)
	}
	exp := convs.expected[0]
	if exp == nil || exp.Generation != "g_old" || exp.MessageCount != 1 || !exp.CreatedAt.Equal(info.CreatedAt) {
		t.Fatalf("expected version = %+v", exp)
	}
	if !res.Overwritten {
		t.Fatal("overwrite not reported")
	}
	// Post-commit cleanup ran exactly once for the old incarnation.
	if len(deletedRooms) != 1 || deletedRooms[0] != "c1" {
		t.Fatalf("OnDeleted = %v", deletedRooms)
	}
	if len(inputs.purged) != 1 || inputs.purged[0] != [2]string{"c1", "g_old"} {
		t.Fatalf("purged = %v", inputs.purged)
	}
	app.mu.Lock()
	_, arrival := app.arrivals["c1"]
	_, turn := app.machineTurns["c1"]
	app.mu.Unlock()
	if arrival || turn {
		t.Fatal("in-memory room state survived the replacement")
	}
}

func TestImportMissingStateIs428(t *testing.T) {
	convs := &importConvs{}
	app := importUseApp(convs, &planProjects{}, &planProviders{}, &planAgents{}, config.ModelRole{})
	doc := importDoc("c_new")

	if _, err := app.Import(t.Context(), doc, "", importFingerprint); err == nil {
		t.Fatal("missing expected state must fail")
	} else {
		importCoded(t, err, "conversation_import_preview_required", 428)
	}
	if convs.importCall != 0 {
		t.Fatal("missing state reached the store")
	}
}

func TestImportStaleStateIs409(t *testing.T) {
	convs := &importConvs{}
	app := importUseApp(convs, &planProjects{}, &planProviders{}, &planAgents{}, config.ModelRole{})
	doc := importDoc("c_new")

	if _, err := app.PreviewImport(t.Context(), doc, importFingerprint); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Import(t.Context(), doc, "not-the-state", importFingerprint); err == nil {
		t.Fatal("wrong state must fail")
	} else {
		importCoded(t, err, "conversation_import_stale", 409)
	}
	if convs.importCall != 0 {
		t.Fatal("stale state reached the store")
	}
}

// A room that appears between preview and confirm changes the recomputed
// state — the confirm must refuse rather than silently accept it.
func TestImportChangedSincePreviewIsStale(t *testing.T) {
	convs := &importConvs{}
	app := importUseApp(convs, &planProjects{}, &planProviders{}, &planAgents{}, config.ModelRole{})
	doc := importDoc("c_new")

	prev, err := app.PreviewImport(t.Context(), doc, importFingerprint)
	if err != nil {
		t.Fatal(err)
	}
	if prev.Existing {
		t.Fatal("fixture: room unexpectedly exists")
	}
	// The room materializes before the confirm runs.
	convs.infos = []drepo.ConversationInfo{{
		ID: "c_new", Generation: "g1", Title: "Taken", Label: "taken",
		CreatedAt: doc.CreatedAt, UpdatedAt: doc.UpdatedAt, MessageCount: 0,
	}}
	convs.loadAt = map[string][]entity.Message{"c_new": {}}

	if _, err := app.Import(t.Context(), doc, prev.State, importFingerprint); err == nil {
		t.Fatal("changed store must fail the confirm")
	} else {
		importCoded(t, err, "conversation_import_stale", 409)
	}
	if convs.importCall != 0 {
		t.Fatal("stale confirm reached the store")
	}
}

func TestImportRefusesBusyRoom(t *testing.T) {
	for _, mark := range []func(app *ConversationApp, id string){
		func(app *ConversationApp, id string) { app.turning[id] = 1 },
		func(app *ConversationApp, id string) { app.importing[id] = true },
		func(app *ConversationApp, id string) { app.wakeQueued[id] = true },
	} {
		convs := &importConvs{}
		app := importUseApp(convs, &planProjects{}, &planProviders{}, &planAgents{}, config.ModelRole{})
		app.mu.Lock()
		if app.turning == nil {
			app.turning = map[string]int{}
		}
		if app.importing == nil {
			app.importing = map[string]bool{}
		}
		if app.wakeQueued == nil {
			app.wakeQueued = map[string]bool{}
		}
		mark(app, "c_new")
		app.mu.Unlock()

		doc := importDoc("c_new")
		prev, err := app.PreviewImport(t.Context(), doc, importFingerprint)
		if err != nil {
			t.Fatal(err)
		}
		if !prev.Busy {
			t.Fatal("advisory Busy not set for an in-flight room")
		}
		if _, err := app.Import(t.Context(), doc, prev.State, importFingerprint); err == nil {
			t.Fatal("busy room must refuse the import")
		} else {
			busyCode(t, err)
		}
		if convs.importCall != 0 {
			t.Fatal("busy room reached the store")
		}
	}
}

func TestImportRefusesProtectedRoom(t *testing.T) {
	for _, info := range []drepo.ConversationInfo{
		{ID: "c1", Resident: true},
		{ID: "c1", WatchOf: "c_res"},
		{ID: "c1", ReviewOf: "skill_x"},
		{ID: "c1", WorkerOf: "c_lead"},
		{ID: "c1", SidekickOf: "c_lead"},
	} {
		doc := importDoc("c1")
		doc.Title, doc.Label = info.Title, info.Label
		convs := &importConvs{infos: []drepo.ConversationInfo{info}, loadAt: map[string][]entity.Message{"c1": {}}}
		app := importUseApp(convs, &planProjects{}, &planProviders{}, &planAgents{}, config.ModelRole{})

		prev, err := app.PreviewImport(t.Context(), doc, importFingerprint)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := app.Import(t.Context(), doc, prev.State, importFingerprint); err == nil {
			t.Fatalf("protected room %+v must refuse", info)
		} else {
			importCoded(t, err, "conversation_import_protected", 409)
		}
		if convs.importCall != 0 {
			t.Fatal("protected room reached the store")
		}
	}
}

// A runtime-owned worker reporting to the lead makes the lead busy: the
// import must not orphan its settlement.
func TestImportRefusesRoomWithEphemeralWorker(t *testing.T) {
	doc := importDoc("c1")
	convs := &importConvs{infos: []drepo.ConversationInfo{
		{ID: "c1", Title: doc.Title, Label: doc.Label, CreatedAt: doc.CreatedAt, UpdatedAt: doc.UpdatedAt},
		{ID: "w1", WorkerOf: "c1"},
	}, loadAt: map[string][]entity.Message{"c1": {}}}
	app := importUseApp(convs, &planProjects{}, &planProviders{}, &planAgents{}, config.ModelRole{})

	prev, err := app.PreviewImport(t.Context(), doc, importFingerprint)
	if err != nil {
		t.Fatal(err)
	}
	if !prev.Busy {
		t.Fatal("worker presence not advisory-busy")
	}
	if _, err := app.Import(t.Context(), doc, prev.State, importFingerprint); err == nil {
		t.Fatal("lead with a live worker must refuse")
	} else {
		busyCode(t, err)
	}
	if convs.importCall != 0 {
		t.Fatal("worker-owned lead reached the store")
	}
}

func TestImportRemovesAttachedSidekick(t *testing.T) {
	doc := importDoc("c1")
	doc.Title, doc.Label = "Lead", "lead"
	oldMsgs := []entity.Message{importMsg(t, "m1", "old")}
	doc.Messages = append(oldMsgs, importMsg(t, "m2", "new"))
	lead := importStoredRoom(t, doc, "g_lead", oldMsgs)
	sidekick := drepo.ConversationInfo{
		ID: "s1", Generation: "g_side", SidekickOf: "c1",
		Title: "Sidekick", Label: "side", AgentID: "ag1", AgentSession: "sess_s",
		CreatedAt: doc.CreatedAt, UpdatedAt: doc.UpdatedAt, MessageCount: 3,
	}
	convs := &importConvs{
		infos:  []drepo.ConversationInfo{lead, sidekick},
		loadAt: map[string][]entity.Message{"c1": oldMsgs, "s1": {}},
	}
	inputs := &importInputs{}
	app := importUseApp(convs, &planProjects{}, &planProviders{}, &planAgents{}, config.ModelRole{})
	app.deps.Inputs = inputs
	var deletedRooms []string
	app.deps.OnDeleted = func(id string) { deletedRooms = append(deletedRooms, id) }

	prev, err := app.PreviewImport(t.Context(), doc, importFingerprint)
	if err != nil {
		t.Fatal(err)
	}
	res, err := app.Import(t.Context(), doc, prev.State, importFingerprint)
	if err != nil {
		t.Fatal(err)
	}
	if convs.importCall != 1 {
		t.Fatalf("ImportLive calls = %d", convs.importCall)
	}
	// The sidekick's own record was deleted before the shared cleanup ran.
	if len(convs.deleted) != 1 || convs.deleted[0] != "s1" {
		t.Fatalf("sidekick deletes = %v", convs.deleted)
	}
	// OnDeleted fired once per removed room: sidekick then lead.
	if len(deletedRooms) != 2 || deletedRooms[0] != "s1" || deletedRooms[1] != "c1" {
		t.Fatalf("OnDeleted order = %v", deletedRooms)
	}
	// Both generations' queue records were purged.
	want := map[[2]string]bool{{"s1", "g_side"}: true, {"c1", "g_lead"}: true}
	if len(inputs.purged) != 2 {
		t.Fatalf("purged = %v", inputs.purged)
	}
	for _, p := range inputs.purged {
		if !want[p] {
			t.Fatalf("unexpected purge %v", p)
		}
	}
	if !res.Overwritten {
		t.Fatal("overwrite not reported")
	}
}

// Open durable inputs under the replaced generation would be discarded —
// the confirm reports busy instead.
func TestImportRefusesOpenInputs(t *testing.T) {
	doc := importDoc("c1")
	doc.Title, doc.Label = "Room", "foo"
	// A changed history makes this an overwrite — the open-inputs check
	// guards records a replacement would discard, which a no-op never
	// reaches.
	doc.Messages = []entity.Message{importMsg(t, "m1", "old"), importMsg(t, "m2", "new")}
	info := importStoredRoom(t, doc, "g_old", doc.Messages[:1])
	for _, tc := range []struct {
		name   string
		inputs *importInputs
	}{
		{"waiting", &importInputs{queue: map[string][]entity.AcceptedInput{"c1@g_old": {{}}}}},
		{"claimed", &importInputs{claimed: map[string][]entity.AcceptedInput{"c1@g_old": {{}}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			convs := &importConvs{infos: []drepo.ConversationInfo{info}, loadAt: map[string][]entity.Message{"c1": {}}}
			app := importUseApp(convs, &planProjects{}, &planProviders{}, &planAgents{}, config.ModelRole{})
			app.deps.Inputs = tc.inputs

			prev, err := app.PreviewImport(t.Context(), doc, importFingerprint)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := app.Import(t.Context(), doc, prev.State, importFingerprint); err == nil {
				t.Fatal("open inputs must refuse the import")
			} else {
				busyCode(t, err)
			}
			if convs.importCall != 0 {
				t.Fatal("open inputs reached the store")
			}
		})
	}
}

// A storage failure commits nothing: no cleanup, no notifications, and
// the error reaches the caller.
func TestImportLiveFailureRunsNoCleanup(t *testing.T) {
	boom := errors.New("publish exploded")
	doc := importDoc("c1")
	doc.Title, doc.Label = "Room", "foo"
	oldMsgs := []entity.Message{importMsg(t, "m1", "old")}
	doc.Messages = append(oldMsgs, importMsg(t, "m2", "new"))
	info := importStoredRoom(t, doc, "g_old", oldMsgs)
	convs := &importConvs{
		infos:     []drepo.ConversationInfo{info},
		loadAt:    map[string][]entity.Message{"c1": oldMsgs},
		importErr: boom,
	}
	inputs := &importInputs{}
	app := importUseApp(convs, &planProjects{}, &planProviders{}, &planAgents{}, config.ModelRole{})
	app.deps.Inputs = inputs
	var deletedRooms []string
	app.deps.OnDeleted = func(id string) { deletedRooms = append(deletedRooms, id) }

	prev, err := app.PreviewImport(t.Context(), doc, importFingerprint)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.Import(t.Context(), doc, prev.State, importFingerprint); !errors.Is(err, boom) {
		t.Fatalf("import err = %v, want %v", err, boom)
	}
	if len(deletedRooms) != 0 || len(inputs.purged) != 0 {
		t.Fatal("failed publish ran cleanup")
	}
}

func TestImportWithoutImporterPortIs503(t *testing.T) {
	// planConvs has no ImportLive method: the seam is absent.
	convs := &planConvs{}
	app := &ConversationApp{}
	app.deps.Convs = convs
	app.deps.Projects = &planProjects{}
	app.deps.Providers = &planProviders{}
	app.deps.Agents = &planAgents{}

	if _, err := app.Import(t.Context(), importDoc("c_new"), "any", importFingerprint); err == nil {
		t.Fatal("missing importer must fail")
	} else {
		importCoded(t, err, "", 503)
	}
}

func TestImportValidation(t *testing.T) {
	convs := &importConvs{}
	app := importUseApp(convs, &planProjects{}, &planProviders{}, &planAgents{}, config.ModelRole{})

	if _, err := app.PreviewImport(t.Context(), importDoc("c_new"), nil); err == nil {
		t.Fatal("nil fingerprint must fail")
	}
	doc := importDoc("c_new")
	doc.Runtime = enum.RuntimeStudio
	if _, err := app.PreviewImport(t.Context(), doc, importFingerprint); err == nil {
		t.Fatal("studio document without a media binding must fail")
	} else {
		importCoded(t, err, "", 400)
	}
	doc = importDoc("c_new")
	doc.Runtime = enum.RuntimeStudio
	doc.Studio = enum.ModelTypeImage
	doc.AgentID = "ag_1"
	if _, err := app.PreviewImport(t.Context(), doc, importFingerprint); err == nil {
		t.Fatal("studio document with an agent id must fail")
	} else {
		importCoded(t, err, "", 400)
	}
	doc = importDoc("c_new")
	doc.Runtime = enum.RuntimeStudio
	doc.Studio = enum.ModelTypeTranscription
	if _, err := app.PreviewImport(t.Context(), doc, importFingerprint); err == nil {
		t.Fatal("studio document with a non-studio kind must fail")
	} else {
		importCoded(t, err, "", 400)
	}
	doc = importDoc("c_new")
	doc.Runtime = enum.Runtime("bogus")
	if _, err := app.PreviewImport(t.Context(), doc, importFingerprint); err == nil {
		t.Fatal("invalid runtime must fail")
	} else {
		importCoded(t, err, "", 400)
	}
}

// The notify fires only after the reservation is released, so a client's
// reload finds the committed state.
func TestImportNotifiesAfterRelease(t *testing.T) {
	convs := &importConvs{}
	app := importUseApp(convs, &planProjects{}, &planProviders{}, &planAgents{}, config.ModelRole{})
	doc := importDoc("c_new")

	prev, err := app.PreviewImport(t.Context(), doc, importFingerprint)
	if err != nil {
		t.Fatal(err)
	}
	var heldDuringNotify bool
	app.OnChanged(func(id string) {
		app.mu.Lock()
		heldDuringNotify = app.importing[id]
		app.mu.Unlock()
	})
	if _, err := app.Import(t.Context(), doc, prev.State, importFingerprint); err != nil {
		t.Fatal(err)
	}
	if heldDuringNotify {
		t.Fatal("notification fired while the reservation was still held")
	}
}

// An unwired collaborator set still imports: no projects, no inputs, no
// providers catalog — an unbound document needs none of them.
func TestImportWithMinimalDeps(t *testing.T) {
	convs := &importConvs{}
	app := &ConversationApp{}
	app.deps.Convs = convs

	doc := importDoc("c_new")
	prev, err := app.PreviewImport(t.Context(), doc, importFingerprint)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.Import(t.Context(), doc, prev.State, importFingerprint); err != nil {
		t.Fatal(err)
	}
	if convs.importCall != 1 {
		t.Fatal("minimal-deps import did not publish")
	}
}

// importFingerprintAttachments is the export-projection fingerprint the
// attachment tests need: message identity plus every carried reference.
func importFingerprintAttachments(msgs []entity.Message) (string, error) {
	parts := make([]string, 0, len(msgs))
	for _, m := range msgs {
		uris := []string{}
		for _, a := range m.Attachments() {
			uris = append(uris, a.URI())
		}
		for _, a := range m.Media() {
			uris = append(uris, a.URI())
		}
		parts = append(parts, m.ID()+"="+m.Content()+"@"+strings.Join(uris, ","))
	}
	return strings.Join(parts, "|"), nil
}

func importAttachmentMsg(t *testing.T, id, content string, atts ...valueobject.Attachment) entity.Message {
	t.Helper()
	m := importMsg(t, id, content)
	for _, a := range atts {
		m.AddAttachment(a)
	}
	return m
}

func importTestAttachment(t *testing.T, uri, mediaType, name string) valueobject.Attachment {
	t.Helper()
	a, err := valueobject.NewAttachment(uri, mediaType)
	if err != nil {
		t.Fatal(err)
	}
	a.SetName(name)
	return a
}

// A file:// reference shaped like this store's uploads resolves through
// the target store: canonical URI and stored pin, document's display
// name and media type.
func TestImportResolvesPresentUpload(t *testing.T) {
	store, err := repoupload.New(filepath.Join(t.TempDir(), "uploads"))
	if err != nil {
		t.Fatal(err)
	}
	id, stored, err := store.Save(t.Context(), "pixel.png", "image/png", []byte("synthetic-png"))
	if err != nil {
		t.Fatal(err)
	}

	doc := importDoc("c_up")
	source := importTestAttachment(t,
		"file:///foreign/install/data/uploads/"+id+"/pixel.png", "image/png", "pixel.png")
	doc.Messages = []entity.Message{importAttachmentMsg(t, "m1", "see", source)}

	convs := &importConvs{}
	app := importUseApp(convs, &planProjects{}, &planProviders{}, &planAgents{}, config.ModelRole{})
	app.uploads = store

	prev, err := app.PreviewImport(t.Context(), doc, importFingerprintAttachments)
	if err != nil {
		t.Fatal(err)
	}
	if prev.MissingUploads != 0 {
		t.Fatalf("missingUploads = %d", prev.MissingUploads)
	}
	for _, w := range prev.Warnings {
		if strings.Contains(w, "unavailable") {
			t.Fatalf("unexpected warning %q", w)
		}
	}
	if _, err := app.Import(t.Context(), doc, prev.State, importFingerprintAttachments); err != nil {
		t.Fatal(err)
	}
	got := convs.imported[0].Messages[0].Attachments()[0]
	if got.URI() != stored.URI() || got.SHA256() != stored.SHA256() {
		t.Fatalf("resolved attachment = uri %q pin %q, want %q/%q", got.URI(), got.SHA256(), stored.URI(), stored.SHA256())
	}
	if got.Name() != "pixel.png" || got.MediaType() != "image/png" {
		t.Fatalf("display fields = %q/%q", got.Name(), got.MediaType())
	}
}

// An upload-shaped reference the target store does not hold becomes the
// stable missing marker — counted once per distinct id.
func TestImportMissingUploadMarked(t *testing.T) {
	store, err := repoupload.New(filepath.Join(t.TempDir(), "uploads"))
	if err != nil {
		t.Fatal(err)
	}
	doc := importDoc("c_miss")
	missing := importTestAttachment(t,
		"file:///foreign/data/uploads/u_gone000000001/pic.png", "image/png", "pic.png")
	again := importTestAttachment(t,
		"file:///other/place/uploads/u_gone000000001/pic.png", "image/png", "pic.png")
	doc.Messages = []entity.Message{importAttachmentMsg(t, "m1", "x", missing, again)}

	convs := &importConvs{}
	app := importUseApp(convs, &planProjects{}, &planProviders{}, &planAgents{}, config.ModelRole{})
	app.uploads = store

	prev, err := app.PreviewImport(t.Context(), doc, importFingerprintAttachments)
	if err != nil {
		t.Fatal(err)
	}
	if prev.MissingUploads != 1 {
		t.Fatalf("missingUploads = %d, want distinct count 1", prev.MissingUploads)
	}
	found := false
	for _, w := range prev.Warnings {
		if strings.Contains(w, "1 uploaded file") {
			found = true
		}
	}
	if !found {
		t.Fatalf("warnings = %v", prev.Warnings)
	}
	if _, err := app.Import(t.Context(), doc, prev.State, importFingerprintAttachments); err != nil {
		t.Fatal(err)
	}
	atts := convs.imported[0].Messages[0].Attachments()
	for _, a := range atts {
		if a.URI() != "nusashell-missing:upload:u_gone000000001" {
			t.Fatalf("attachment uri = %q", a.URI())
		}
		if a.Name() != "pic.png" || a.MediaType() != "image/png" || a.SHA256() != "" {
			t.Fatalf("marker lost display fields: %+v", a)
		}
	}
}

// Anything that is not an upload-shaped file or a safe inline data: URI
// becomes an inert digest marker — the source path never survives and is
// never followed.
func TestImportUnavailableRefsMarked(t *testing.T) {
	uris := []string{
		"file:///etc/passwd",
		"file://workspace/notes.txt",
		"file:///foreign/data/other/u_x/f.png", // not uploads/-shaped
		"https://example.com/x.png",
		"http://example.com/x.png",
		"javascript:alert(1)",
		"//cdn.example.com/x.png",
		"data:image/png,raw-not-base64",
	}
	doc := importDoc("c_refs")
	atts := make([]valueobject.Attachment, 0, len(uris))
	for i, u := range uris {
		atts = append(atts, importTestAttachment(t, u, "image/png", "f"+string(rune('a'+i))+".png"))
	}
	doc.Messages = []entity.Message{importAttachmentMsg(t, "m1", "x", atts...)}

	convs := &importConvs{}
	app := importUseApp(convs, &planProjects{}, &planProviders{}, &planAgents{}, config.ModelRole{})

	prev, err := app.PreviewImport(t.Context(), doc, importFingerprintAttachments)
	if err != nil {
		t.Fatal(err)
	}
	if prev.MissingUploads != 0 || prev.State == "" {
		t.Fatalf("preview = %+v", prev)
	}
	// unavailableOther is not a public field; the warning carries it.
	if len(prev.Warnings) == 0 {
		t.Fatal("no unavailable warning")
	}
	if _, err := app.Import(t.Context(), doc, prev.State, importFingerprintAttachments); err != nil {
		t.Fatal(err)
	}
	got := convs.imported[0].Messages[0].Attachments()
	if len(got) != len(uris) {
		t.Fatalf("attachments = %d", len(got))
	}
	seen := map[string]bool{}
	for _, a := range got {
		if !strings.HasPrefix(a.URI(), "nusashell-missing:ref:") {
			t.Fatalf("uri = %q, want ref marker", a.URI())
		}
		for _, leak := range []string{"passwd", "etc", "workspace", "example.com", "alert", "foreign"} {
			if strings.Contains(a.URI(), leak) {
				t.Fatalf("marker leaks source %q: %s", leak, a.URI())
			}
		}
		seen[a.URI()] = true
	}
	if len(seen) != len(uris) {
		t.Fatal("distinct refs collapsed")
	}
}

func TestImportDataURIRules(t *testing.T) {
	good := "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte("pngbytes"))
	cases := []struct {
		uri       string
		mediaType string
		keep      bool
	}{
		{good, "image/png", true},
		{"data:image/png;BASE64," + base64.StdEncoding.EncodeToString([]byte("x")), "image/png", true},
		{"data:text/html;base64,PGI+aGk8L2I+", "text/html", false},
		{"data:image/svg+xml;base64,PHN2Zy8+", "image/svg+xml", false},
		{good, "text/plain", false},                     // declared media must match
		{"data:image/png,rawbytes", "image/png", false}, // no base64 flag
		{"data:image/png;base64,!!!", "image/png", false},
		{"data:;base64,AAAA", "image/png", false}, // no media type
	}
	for _, tc := range cases {
		doc := importDoc("c_data")
		doc.Messages = []entity.Message{importAttachmentMsg(t, "m1", "x",
			importTestAttachment(t, tc.uri, tc.mediaType, "f.bin"))}
		convs := &importConvs{}
		app := importUseApp(convs, &planProjects{}, &planProviders{}, &planAgents{}, config.ModelRole{})

		prev, err := app.PreviewImport(t.Context(), doc, importFingerprintAttachments)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := app.Import(t.Context(), doc, prev.State, importFingerprintAttachments); err != nil {
			t.Fatal(err)
		}
		got := convs.imported[0].Messages[0].Attachments()[0]
		if tc.keep && got.URI() != tc.uri {
			t.Fatalf("%s: uri = %q, want passthrough", tc.uri, got.URI())
		}
		if !tc.keep && !strings.HasPrefix(got.URI(), "nusashell-missing:ref:") {
			t.Fatalf("%s: uri = %q, want ref marker", tc.uri, got.URI())
		}
	}
}

// Markers are stable across re-import: they pass through untouched and
// count the same gaps again.
func TestImportMarkersIdempotent(t *testing.T) {
	upload := importTestAttachment(t, "nusashell-missing:upload:u_abc123", "image/png", "u.png")
	ref := importTestAttachment(t,
		"nusashell-missing:ref:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		"image/png", "r.png")
	bad := importTestAttachment(t, "nusashell-missing:bogus", "image/png", "b.png")
	doc := importDoc("c_mark")
	doc.Messages = []entity.Message{importAttachmentMsg(t, "m1", "x", upload, ref, bad)}

	convs := &importConvs{}
	app := importUseApp(convs, &planProjects{}, &planProviders{}, &planAgents{}, config.ModelRole{})
	prev, err := app.PreviewImport(t.Context(), doc, importFingerprintAttachments)
	if err != nil {
		t.Fatal(err)
	}
	if prev.MissingUploads != 1 {
		t.Fatalf("missingUploads = %d", prev.MissingUploads)
	}
	if _, err := app.Import(t.Context(), doc, prev.State, importFingerprintAttachments); err != nil {
		t.Fatal(err)
	}
	got := convs.imported[0].Messages[0].Attachments()
	if got[0].URI() != upload.URI() || got[1].URI() != ref.URI() {
		t.Fatal("valid markers were rewritten")
	}
	// A malformed marker is not trusted: it becomes a digest ref and the
	// bad text never survives.
	if !strings.HasPrefix(got[2].URI(), "nusashell-missing:ref:") || strings.Contains(got[2].URI(), "bogus") {
		t.Fatalf("bad marker uri = %q", got[2].URI())
	}
}

// The decisive no-op case: the live room holds this install's canonical
// upload URI while the export carries the source install's path to the
// same upload. After normalization both sides agree — nothing is
// overwritten.
func TestImportNoOpStableAcrossNormalization(t *testing.T) {
	store, err := repoupload.New(filepath.Join(t.TempDir(), "uploads"))
	if err != nil {
		t.Fatal(err)
	}
	id, stored, err := store.Save(t.Context(), "pixel.png", "image/png", []byte("synthetic-png"))
	if err != nil {
		t.Fatal(err)
	}

	storedMsg := importAttachmentMsg(t, "m1", "see", stored)
	docMsg := importAttachmentMsg(t, "m1", "see",
		importTestAttachment(t, "file:///foreign/data/uploads/"+id+"/pixel.png", "image/png", "pixel.png"))

	doc := importDoc("c1")
	doc.Title, doc.Label = "Room", "foo"
	doc.Messages = []entity.Message{docMsg}
	info := importStoredRoom(t, doc, "g_old", []entity.Message{storedMsg})

	convs := &importConvs{
		infos:  []drepo.ConversationInfo{info},
		loadAt: map[string][]entity.Message{"c1": {storedMsg}},
	}
	app := importUseApp(convs, &planProjects{}, &planProviders{}, &planAgents{}, config.ModelRole{})
	app.uploads = store

	prev, err := app.PreviewImport(t.Context(), doc, importFingerprintAttachments)
	if err != nil {
		t.Fatal(err)
	}
	if !prev.NoOp {
		t.Fatalf("preview = %+v, want no-op across normalization", prev)
	}
	res, err := app.Import(t.Context(), doc, prev.State, importFingerprintAttachments)
	if err != nil {
		t.Fatal(err)
	}
	if convs.importCall != 0 || res.Overwritten {
		t.Fatal("normalization-equivalent import overwrote the room")
	}
}

// A failed sidekick delete is a response warning, not a silent log.
func TestImportSidekickDeleteFailureWarns(t *testing.T) {
	doc := importDoc("c1")
	doc.Title, doc.Label = "Lead", "lead"
	oldMsgs := []entity.Message{importMsg(t, "m1", "old")}
	doc.Messages = append(oldMsgs, importMsg(t, "m2", "new"))
	lead := importStoredRoom(t, doc, "g_lead", oldMsgs)
	sidekick := drepo.ConversationInfo{
		ID: "s1", Generation: "g_side", SidekickOf: "c1",
		Title: "Sidekick", Label: "side",
		CreatedAt: doc.CreatedAt, UpdatedAt: doc.UpdatedAt, MessageCount: 3,
	}
	convs := &importConvs{
		infos:     []drepo.ConversationInfo{lead, sidekick},
		loadAt:    map[string][]entity.Message{"c1": oldMsgs, "s1": {}},
		deleteErr: errors.New("sidekick store refused"),
	}
	app := importUseApp(convs, &planProjects{}, &planProviders{}, &planAgents{}, config.ModelRole{})
	var deletedRooms []string
	app.deps.OnDeleted = func(id string) { deletedRooms = append(deletedRooms, id) }

	prev, err := app.PreviewImport(t.Context(), doc, importFingerprint)
	if err != nil {
		t.Fatal(err)
	}
	res, err := app.Import(t.Context(), doc, prev.State, importFingerprint)
	if err != nil {
		t.Fatal(err)
	}
	if convs.importCall != 1 {
		t.Fatal("lead import did not publish")
	}
	warned := false
	for _, w := range res.Warnings {
		if strings.Contains(w, "s1") {
			warned = true
		}
	}
	if !warned {
		t.Fatalf("warnings = %v, want the sidekick failure", res.Warnings)
	}
	// The lead's own cleanup still ran; the sidekick's did not.
	if len(deletedRooms) != 1 || deletedRooms[0] != "c1" {
		t.Fatalf("OnDeleted = %v", deletedRooms)
	}
}

// The exported workspace is a source-install path: it is never persisted.
// A new room lands with an empty binding so the matched project or the
// environment driver's own default applies, and both adjustments surface
// as preview warnings bound into the state.
func TestImportEnvironmentNewRoomDropsWorkspace(t *testing.T) {
	convs := &importConvs{}
	app := importUseApp(convs, &planProjects{}, &planProviders{}, &planAgents{}, config.ModelRole{})
	// No environments registered: docker has no driver here.

	doc := importDoc("c_new")
	doc.Workspace = "/foreign/machine/workspace"
	doc.Environment = enum.EnvironmentDocker
	doc.Messages = []entity.Message{importMsg(t, "m1", "hello")}

	plan, err := app.planImport(t.Context(), doc)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Document.Workspace != "" {
		t.Fatalf("workspace = %q, want empty", plan.Document.Workspace)
	}
	if plan.Document.Environment != aggregate.DefaultEnvironment {
		t.Fatalf("environment = %q, want default", plan.Document.Environment)
	}
	if !plan.WorkspaceAdjusted || !plan.EnvironmentFallback {
		t.Fatalf("flags = %+v", plan)
	}

	prev, err := app.PreviewImport(t.Context(), doc, importFingerprint)
	if err != nil {
		t.Fatal(err)
	}
	var sawWorkspace, sawEnv bool
	for _, w := range prev.Warnings {
		if strings.Contains(w, "workspace") {
			sawWorkspace = true
		}
		if strings.Contains(w, "environment") {
			sawEnv = true
		}
		if strings.Contains(w, "/foreign") {
			t.Fatalf("warning echoes the source path: %q", w)
		}
	}
	if !sawWorkspace || !sawEnv {
		t.Fatalf("warnings = %v", prev.Warnings)
	}

	// A document with no workspace at all plans differently — the flags
	// bind the adjustment into the state, not just the effective values.
	plain := importDoc("c_new")
	plain.Messages = doc.Messages
	prevPlain, err := app.PreviewImport(t.Context(), plain, importFingerprint)
	if err != nil {
		t.Fatal(err)
	}
	if prevPlain.State == prev.State {
		t.Fatal("workspace adjustment did not change the state digest")
	}
}

// A non-default environment survives when this install registers its
// driver — the registry is consulted, never the driver itself.
func TestImportEnvironmentKeepsRegisteredDriver(t *testing.T) {
	convs := &importConvs{}
	app := importUseApp(convs, &planProjects{}, &planProviders{}, &planAgents{}, config.ModelRole{})
	app.deps.Environments = map[enum.Environment]appjob.EnvironmentDriver{
		enum.EnvironmentDocker: appjob.EnvironmentBundle{},
	}

	doc := importDoc("c_new")
	doc.Workspace = "/foreign/machine/workspace"
	doc.Environment = enum.EnvironmentDocker
	doc.Messages = []entity.Message{importMsg(t, "m1", "hello")}

	plan, err := app.planImport(t.Context(), doc)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Document.Workspace != "" {
		t.Fatalf("workspace = %q, want empty", plan.Document.Workspace)
	}
	if plan.Document.Environment != enum.EnvironmentDocker {
		t.Fatalf("environment = %q, want docker kept", plan.Document.Environment)
	}
	if !plan.WorkspaceAdjusted || plan.EnvironmentFallback {
		t.Fatalf("flags = %+v", plan)
	}

	prev, err := app.PreviewImport(t.Context(), doc, importFingerprint)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range prev.Warnings {
		if strings.Contains(w, "environment") {
			t.Fatalf("unexpected environment warning: %q", w)
		}
	}
}

// An existing room keeps the workspace and environment this install
// already selected for it — the exported path and environment are
// irrelevant — so a same-install document stays a no-op.
func TestImportEnvironmentExistingRoomKeepsTargetBinding(t *testing.T) {
	doc := importDoc("c1")
	doc.Workspace = "/foreign/machine/workspace"
	doc.Environment = enum.EnvironmentLocal
	doc.Messages = []entity.Message{importMsg(t, "m1", "one")}

	info := importStoredRoom(t, doc, "g_old", doc.Messages)
	info.Workspace = "/target/selected"
	info.Environment = enum.EnvironmentSSH
	info.EnvironmentTargetID = "ssh_node1"

	convs := &importConvs{
		infos:  []drepo.ConversationInfo{info},
		loadAt: map[string][]entity.Message{"c1": doc.Messages},
	}
	app := importUseApp(convs, &planProjects{}, &planProviders{}, &planAgents{}, config.ModelRole{})

	plan, err := app.planImport(t.Context(), doc)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Document.Workspace != "/target/selected" || plan.Document.Environment != enum.EnvironmentSSH ||
		plan.Document.EnvironmentTargetID != "ssh_node1" {
		t.Fatalf("effective binding = %q/%q/%q", plan.Document.Workspace, plan.Document.Environment, plan.Document.EnvironmentTargetID)
	}
	if !plan.WorkspaceAdjusted || plan.EnvironmentFallback {
		t.Fatalf("flags = %+v", plan)
	}

	prev, err := app.PreviewImport(t.Context(), doc, importFingerprint)
	if err != nil {
		t.Fatal(err)
	}
	if !prev.NoOp || prev.WillOverwrite {
		t.Fatalf("preview = %+v, want no-op", prev)
	}
	var sawWorkspace, sawEnv bool
	for _, w := range prev.Warnings {
		if strings.Contains(w, "workspace") {
			sawWorkspace = true
		}
		if strings.Contains(w, "environment") {
			sawEnv = true
		}
	}
	if !sawWorkspace || sawEnv {
		t.Fatalf("warnings = %v, want workspace note only", prev.Warnings)
	}
}

// An exported ssh binding is kept verbatim — environment and target id —
// even when this install registers no ssh driver: the room stays ssh and
// refuses execution until a target is bound, never downgraded to local.
func TestImportEnvironmentSSHSurvivesWithoutDriver(t *testing.T) {
	convs := &importConvs{}
	app := importUseApp(convs, &planProjects{}, &planProviders{}, &planAgents{}, config.ModelRole{})

	doc := importDoc("c_new")
	doc.Workspace = "/foreign/machine/workspace"
	doc.Environment = enum.EnvironmentSSH
	doc.EnvironmentTargetID = "ssh_node1"
	doc.Messages = []entity.Message{importMsg(t, "m1", "hello")}

	plan, err := app.planImport(t.Context(), doc)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Document.Environment != enum.EnvironmentSSH || plan.Document.EnvironmentTargetID != "ssh_node1" {
		t.Fatalf("binding = %q/%q, want ssh/ssh_node1", plan.Document.Environment, plan.Document.EnvironmentTargetID)
	}
	if plan.Document.Workspace != "" || !plan.WorkspaceAdjusted || plan.EnvironmentFallback {
		t.Fatalf("plan = %+v", plan)
	}

	// A targetless export is just as sticky: ssh with no id imports as
	// the unbound record, still not the default environment.
	unbound := importDoc("c_unbound")
	unbound.Environment = enum.EnvironmentSSH
	unbound.Messages = doc.Messages
	plan2, err := app.planImport(t.Context(), unbound)
	if err != nil {
		t.Fatal(err)
	}
	if plan2.Document.Environment != enum.EnvironmentSSH || plan2.Document.EnvironmentTargetID != "" || plan2.EnvironmentFallback {
		t.Fatalf("unbound plan = %+v", plan2.Document)
	}
}

// A stored ssh room is this install's own record even with no workspace
// and no target: the export cannot rebind it.
func TestImportEnvironmentExistingSSHRoomKeepsBinding(t *testing.T) {
	doc := importDoc("c1")
	doc.Environment = enum.EnvironmentDocker
	doc.Messages = []entity.Message{importMsg(t, "m1", "one")}

	info := importStoredRoom(t, doc, "g_old", doc.Messages)
	info.Environment = enum.EnvironmentSSH
	info.EnvironmentTargetID = ""
	info.Workspace = ""

	convs := &importConvs{
		infos:  []drepo.ConversationInfo{info},
		loadAt: map[string][]entity.Message{"c1": doc.Messages},
	}
	app := importUseApp(convs, &planProjects{}, &planProviders{}, &planAgents{}, config.ModelRole{})

	plan, err := app.planImport(t.Context(), doc)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Document.Environment != enum.EnvironmentSSH || plan.Document.EnvironmentTargetID != "" {
		t.Fatalf("binding = %q/%q, want ssh/unbound", plan.Document.Environment, plan.Document.EnvironmentTargetID)
	}
}

// An existing room without a workspace binding gets the same treatment
// as a new room: the exported path drops and the environment follows the
// driver rules.
func TestImportEnvironmentExistingRoomWithoutWorkspace(t *testing.T) {
	doc := importDoc("c1")
	doc.Workspace = "/foreign/machine/workspace"
	doc.Environment = enum.EnvironmentDocker
	doc.Messages = []entity.Message{importMsg(t, "m1", "one")}

	info := importStoredRoom(t, doc, "g_old", doc.Messages)
	info.Workspace = ""
	info.Environment = enum.EnvironmentLocal

	convs := &importConvs{
		infos:  []drepo.ConversationInfo{info},
		loadAt: map[string][]entity.Message{"c1": doc.Messages},
	}
	app := importUseApp(convs, &planProjects{}, &planProviders{}, &planAgents{}, config.ModelRole{})

	plan, err := app.planImport(t.Context(), doc)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Document.Workspace != "" {
		t.Fatalf("workspace = %q, want empty", plan.Document.Workspace)
	}
	if plan.Document.Environment != aggregate.DefaultEnvironment {
		t.Fatalf("environment = %q, want default fallback", plan.Document.Environment)
	}
	if !plan.WorkspaceAdjusted || !plan.EnvironmentFallback {
		t.Fatalf("flags = %+v", plan)
	}
}

// importStudioDoc is a valid studio document bound to the given pair,
// with generation options and call-owned params.
func importStudioDoc(t *testing.T, id, providerID, modelID string, kind enum.ModelType) ImportDocument {
	t.Helper()
	doc := importDoc(id)
	doc.Runtime = enum.RuntimeStudio
	doc.Studio = kind
	doc.ProviderID, doc.ModelID = providerID, modelID
	doc.StudioOptions, _ = valueobject.NewMediaOptions("up-a", map[string]any{"resolution": "2K"}, nil)
	doc.StudioParams, _ = valueobject.NewStudioParams("16:9", "", "", 2, 0, nil)
	return doc
}

// importStudioProviders is the catalog a healthy studio pair resolves
// through: one provider whose model declares the room's kind.
func importStudioProviders(t *testing.T, providerID, modelID string, kind enum.ModelType) *planProviders {
	t.Helper()
	return &planProviders{snaps: []drepo.ProviderSnapshot{
		planMediaProvider(t, providerID, planMediaModel(t, modelID, kind, valueobject.MediaOptions{})),
	}}
}

// A live studio room re-imported with its exact binding — kind, options,
// and params — is a no-op: nothing publishes, nothing rewrites.
func TestImportStudioIdenticalIsNoOp(t *testing.T) {
	doc := importStudioDoc(t, "c1", "gw_img", "m_img", enum.ModelTypeImage)
	doc.Title, doc.Label = "Studio room", "studio"
	msgs := []entity.Message{importMsg(t, "m1", "one"), importMsg(t, "m2", "two")}
	doc.Messages = msgs

	info := importStoredRoom(t, doc, "g_old", msgs)
	info.Studio, info.StudioOptions, info.StudioParams = doc.Studio, doc.StudioOptions, doc.StudioParams

	convs := &importConvs{
		infos:  []drepo.ConversationInfo{info},
		loadAt: map[string][]entity.Message{"c1": msgs},
	}
	app := importUseApp(convs, &planProjects{}, importStudioProviders(t, "gw_img", "m_img", enum.ModelTypeImage), &planAgents{}, config.ModelRole{})

	prev, err := app.PreviewImport(t.Context(), doc, importFingerprint)
	if err != nil {
		t.Fatal(err)
	}
	if !prev.Existing || !prev.NoOp || prev.WillOverwrite {
		t.Fatalf("preview = %+v", prev)
	}
	if prev.Runtime != enum.RuntimeStudio.String() || prev.Studio != enum.ModelTypeImage.String() {
		t.Fatalf("preview runtime/studio = %s/%s", prev.Runtime, prev.Studio)
	}
	res, err := app.Import(t.Context(), doc, prev.State, importFingerprint)
	if err != nil {
		t.Fatal(err)
	}
	if convs.importCall != 0 {
		t.Fatal("identical studio import published")
	}
	if res.Overwritten || !res.NoOp {
		t.Fatalf("result = %+v", res.ImportPreview)
	}
}

// The state digest binds the whole studio projection: a document that
// differs only in generation options or call-owned params is a different
// state, so a confirm minted for the old bytes is stale.
func TestImportStudioStateBindsOptionsAndParams(t *testing.T) {
	convs := &importConvs{}
	app := importUseApp(convs, &planProjects{}, importStudioProviders(t, "gw_img", "m_img", enum.ModelTypeImage), &planAgents{}, config.ModelRole{})

	doc := importStudioDoc(t, "c_new", "gw_img", "m_img", enum.ModelTypeImage)
	doc.Messages = []entity.Message{importMsg(t, "m1", "one")}
	prev, err := app.PreviewImport(t.Context(), doc, importFingerprint)
	if err != nil {
		t.Fatal(err)
	}

	changed := doc
	changed.StudioOptions, _ = valueobject.NewMediaOptions("up-a", map[string]any{"resolution": "4K"}, nil)
	prev2, err := app.PreviewImport(t.Context(), changed, importFingerprint)
	if err != nil {
		t.Fatal(err)
	}
	if prev.State == prev2.State {
		t.Fatal("options-only change did not move the state digest")
	}

	changedParams := doc
	changedParams.StudioParams, _ = valueobject.NewStudioParams("1:1", "", "", 1, 0, nil)
	prev3, err := app.PreviewImport(t.Context(), changedParams, importFingerprint)
	if err != nil {
		t.Fatal(err)
	}
	if prev.State == prev3.State {
		t.Fatal("params-only change did not move the state digest")
	}

	if _, err := app.Import(t.Context(), changed, prev.State, importFingerprint); err == nil {
		t.Fatal("confirm with a stale options state must fail")
	} else {
		importCoded(t, err, "conversation_import_stale", 409)
	}
}

// With no same-kind pair anywhere the transcript still imports — as an
// unbound harness, with the reset reported through fallbacks and a
// static warning, and no studio kind on the preview.
func TestPreviewImportStudioUnbindsToHarness(t *testing.T) {
	convs := &importConvs{}
	app := importUseApp(convs, &planProjects{}, &planProviders{}, &planAgents{}, config.ModelRole{})

	doc := importStudioDoc(t, "c_new", "gw_gone", "m_gone", enum.ModelTypeImage)
	doc.Messages = []entity.Message{importMsg(t, "m1", "one")}

	prev, err := app.PreviewImport(t.Context(), doc, importFingerprint)
	if err != nil {
		t.Fatal(err)
	}
	if prev.Runtime != enum.RuntimeHarness.String() || prev.Studio != "" {
		t.Fatalf("preview runtime/studio = %s/%q", prev.Runtime, prev.Studio)
	}
	if prev.ProviderID != "" || prev.ModelID != "" {
		t.Fatalf("unbound preview kept a pair: %s/%s", prev.ProviderID, prev.ModelID)
	}
	found := false
	for _, w := range prev.Warnings {
		if strings.Contains(w, "unbound harness") {
			found = true
		}
	}
	if !found {
		t.Fatalf("warnings = %v, want the unbound-harness notice", prev.Warnings)
	}
	fb := fallbackFieldsForPreview(prev)
	if fb["runtime"].To != enum.RuntimeHarness.String() {
		t.Fatalf("fallbacks = %+v", prev.Fallbacks)
	}
}

// A same-kind role fallback keeps the studio runtime and kind, resets
// options to the target model's saved defaults, and says so once.
func TestPreviewImportStudioRoleFallback(t *testing.T) {
	roleOpts, err := valueobject.NewMediaOptions("", map[string]any{"quality": "high"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	providers := &planProviders{snaps: []drepo.ProviderSnapshot{
		planMediaProvider(t, "gw_cfg", planMediaModel(t, "m_cfg", enum.ModelTypeImage, roleOpts)),
	}}
	convs := &importConvs{}
	app := importUseApp(convs, &planProjects{}, providers, &planAgents{}, config.ModelRole{})
	app.deps.Models.Image = config.ModelRole{Provider: "gw_cfg", Model: "m_cfg"}

	doc := importStudioDoc(t, "c_new", "gw_gone", "m_gone", enum.ModelTypeImage)
	doc.Messages = []entity.Message{importMsg(t, "m1", "one")}

	prev, err := app.PreviewImport(t.Context(), doc, importFingerprint)
	if err != nil {
		t.Fatal(err)
	}
	if prev.Runtime != enum.RuntimeStudio.String() || prev.Studio != enum.ModelTypeImage.String() {
		t.Fatalf("preview runtime/studio = %s/%s", prev.Runtime, prev.Studio)
	}
	if prev.ProviderID != "gw_cfg" || prev.ModelID != "m_cfg" {
		t.Fatalf("preview pair = %s/%s", prev.ProviderID, prev.ModelID)
	}
	found := false
	for _, w := range prev.Warnings {
		if strings.Contains(w, "options reset") {
			found = true
		}
	}
	if !found {
		t.Fatalf("warnings = %v, want the options-reset notice", prev.Warnings)
	}

	// Confirm publishes the effective studio binding, not the source's.
	res, err := app.Import(t.Context(), doc, prev.State, importFingerprint)
	if err != nil {
		t.Fatal(err)
	}
	if convs.importCall != 1 {
		t.Fatal("studio fallback import did not publish")
	}
	room := convs.imported[0]
	if room.AgentID != "" || room.Studio != enum.ModelTypeImage ||
		room.ProviderID != "gw_cfg" || room.ModelID != "m_cfg" {
		t.Fatalf("published room = %+v", room)
	}
	if room.StudioParams.AspectRatio() != "16:9" {
		t.Fatalf("params = %+v, want the call-owned values", room.StudioParams)
	}
	if res.Studio != enum.ModelTypeImage.String() {
		t.Fatalf("result studio = %q", res.Studio)
	}
}

func fallbackFieldsForPreview(prev ImportPreview) map[string]ImportFallback {
	out := make(map[string]ImportFallback, len(prev.Fallbacks))
	for _, f := range prev.Fallbacks {
		out[f.Field] = f
	}
	return out
}

// The sandbox mark rides the import document into the stored room
// (#395): the digest covers it so a same-document re-import still
// compares equal, and ImportedRoom carries it to the record writer.
func TestImportCarriesSandboxed(t *testing.T) {
	convs := &importConvs{}
	app := importUseApp(convs, &planProjects{ids: map[string]bool{"p_1": true}}, &planProviders{}, &planAgents{}, config.ModelRole{})

	doc := importDoc("c_sb")
	doc.ProjectID = "p_1"
	doc.Sandboxed = true
	doc.Messages = []entity.Message{importMsg(t, "m1", "hello")}

	prev, err := app.PreviewImport(t.Context(), doc, importFingerprint)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.Import(t.Context(), doc, prev.State, importFingerprint); err != nil {
		t.Fatal(err)
	}
	if convs.importCall != 1 || !convs.imported[0].Sandboxed {
		t.Fatalf("imported room = %+v, want Sandboxed carried", convs.imported)
	}
	if convs.imported[0].ProjectID != "p_1" {
		t.Fatalf("project = %q", convs.imported[0].ProjectID)
	}
}

// A document bound for another machine cannot keep its project — the
// folders it names are this install's, meaningless there. The plan drops
// the reference with one projectId fallback, and the committed room
// loads.
func TestImportRemoteRoomDropsProject(t *testing.T) {
	convs := repoconversation.NewConversationRepository(t.TempDir())
	app := &ConversationApp{}
	app.deps.Convs = convs
	app.deps.Projects = &planProjects{ids: map[string]bool{"p_keep": true}}
	app.deps.Providers = &planProviders{}
	app.deps.Agents = &planAgents{}
	app.deps.Models.Threads = config.ModelRole{}

	doc := importDoc("c_new")
	doc.Environment = enum.EnvironmentSSH
	doc.EnvironmentTargetID = "ssh_node1"
	doc.ProjectID = "p_keep"
	doc.Messages = []entity.Message{importMsg(t, "m1", "hello")}

	prev, err := app.PreviewImport(t.Context(), doc, importFingerprint)
	if err != nil {
		t.Fatal(err)
	}
	if prev.ProjectID != "" {
		t.Fatalf("projectId = %q, want cleared", prev.ProjectID)
	}
	if len(prev.Fallbacks) != 1 {
		t.Fatalf("fallbacks = %+v, want one projectId entry", prev.Fallbacks)
	}
	fb := prev.Fallbacks[0]
	if fb.Field != "projectId" || fb.From != "p_keep" || fb.To != "" {
		t.Fatalf("fallback = %+v, want projectId p_keep → unassigned", fb)
	}

	if _, err := app.Import(t.Context(), doc, prev.State, importFingerprint); err != nil {
		t.Fatal(err)
	}
	conv, err := convs.Load(t.Context(), "c_new")
	if err != nil {
		t.Fatal(err)
	}
	if conv.Environment() != enum.EnvironmentSSH || conv.EnvironmentTargetID() != "ssh_node1" {
		t.Fatalf("env = %q/%q, want ssh/ssh_node1", conv.Environment(), conv.EnvironmentTargetID())
	}
	if conv.ProjectID() != "" {
		t.Fatalf("projectId = %q, want empty", conv.ProjectID())
	}
}
