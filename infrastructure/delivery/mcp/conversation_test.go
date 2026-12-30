package deliverymcp

import (
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"strings"
	"sync"
	"testing"
	"time"

	appcontrol "github.com/jahrulnr/nusashell/application/control"
	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	appjob "github.com/jahrulnr/nusashell/application/job"
	appproject "github.com/jahrulnr/nusashell/application/project"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/service/mcp"
)

type createProjectStub struct {
	name          string
	folders       []string
	pinned        bool
	editedID      string
	editedName    string
	editedFolders []string
}

func (s *createProjectStub) Create(_ context.Context, in appproject.CreateInput) (appproject.View, error) {
	s.name, s.folders, s.pinned = in.Name, append([]string(nil), in.Folders...), in.Pinned
	at := time.Date(2026, 2, 20, 12, 0, 0, 0, time.UTC)
	return appproject.View{ID: "p_new", Name: in.Name, Folders: in.Folders, Instructions: in.Instructions, Pinned: in.Pinned, CreatedAt: at, UpdatedAt: at}, nil
}

func (s *createProjectStub) Edit(_ context.Context, id string, in appproject.EditPatch) (appproject.View, error) {
	s.editedID = id
	if in.Name != nil {
		s.editedName = *in.Name
	}
	if in.Folders != nil {
		s.editedFolders = append([]string(nil), (*in.Folders)...)
	}
	at := time.Date(2026, 2, 20, 12, 0, 0, 0, time.UTC)
	return appproject.View{ID: id, Name: "Renamed", Folders: s.editedFolders, Instructions: "Keep this guidance.", CreatedAt: at, UpdatedAt: at}, nil
}

func (s *createProjectStub) Delete(context.Context, string) ([]string, error) {
	return nil, apperror.New(503, "project deletion is unavailable", nil)
}

func conversationCatalogForCreateProject(creator *createProjectStub) Catalog {
	app := appcontrol.New(context.Background(), nil, nil, nil, nil, nil, nil, nil, creator, nil, nil, nil, nil, nil)
	return Conversation(app)
}

// conversationCatalogForResidentProject wires the same stub behind a
// resident caller — edit_project is resident-only.
func conversationCatalogForResidentProject(creator *createProjectStub) Catalog {
	app := appcontrol.New(context.Background(), stubRooms{infos: map[string]bool{"c_self": true}}, nil, nil, nil, nil, nil, nil, creator, nil, nil, nil, nil, nil)
	return Conversation(app)
}

// The MCP schema names the contract an agent can act on: existing folders are
// mandatory, name and pinned stay optional, and the description warns that the
// tool neither creates directories nor moves the caller.
func TestCreateProjectToolSchema(t *testing.T) {
	cat := conversationCatalogForCreateProject(&createProjectStub{})
	for _, tool := range cat.Tools {
		if tool.Name != "create_project" {
			continue
		}
		var s struct {
			Properties map[string]struct {
				Type     string `json:"type"`
				MinItems int    `json:"minItems"`
			} `json:"properties"`
			Required []string `json:"required"`
		}
		if err := json.Unmarshal(tool.InputSchema, &s); err != nil {
			t.Fatal(err)
		}
		if len(s.Required) != 1 || s.Required[0] != "folders" {
			t.Fatalf("required = %v, want only folders", s.Required)
		}
		if got := s.Properties["folders"]; got.Type != "array" || got.MinItems != 1 {
			t.Fatalf("folders schema = %+v", got)
		}
		if !strings.Contains(tool.Description, "already exists") || !strings.Contains(tool.Description, "does not move your thread") {
			t.Fatalf("description does not carry the existing-folder and no-move contract: %q", tool.Description)
		}
		return
	}
	t.Fatal("no create_project tool")
}

// The spawn tool opens ordinary threads only: its schema offers no lifecycle,
// envelope, group, or notify field, and its description carries the settled
// text with no trace of the removed worker path.
func TestSpawnToolSchemaAndDescription(t *testing.T) {
	cat := Conversation(nil)
	for _, tool := range cat.Tools {
		if tool.Name != "spawn" {
			continue
		}
		var s struct {
			Properties map[string]json.RawMessage `json:"properties"`
			Required   []string                   `json:"required"`
		}
		if err := json.Unmarshal(tool.InputSchema, &s); err != nil {
			t.Fatal(err)
		}
		for _, gone := range []string{"lifecycle", "envelope", "group", "notify"} {
			if _, ok := s.Properties[gone]; ok {
				t.Fatalf("spawn schema still offers %q", gone)
			}
		}
		for _, want := range []string{"prompt", "title", "agent", "provider", "model", "project", "persona"} {
			if _, ok := s.Properties[want]; !ok {
				t.Fatalf("spawn schema lost %q", want)
			}
		}
		if len(s.Required) != 1 || s.Required[0] != "prompt" {
			t.Fatalf("spawn required = %v, want only prompt", s.Required)
		}
		want := "Open a new thread and start it on a prompt. It runs on agent, or on provider and model; when neither is given, on the model its persona brings, else on the owner's default thread model (Settings → Models, New threads), which may be a fusion. persona sets how the thread works (list them with personas); without it the thread runs the default persona. Returns its id; use wait to follow it."
		if tool.Description != want {
			t.Fatalf("spawn description = %q, want %q", tool.Description, want)
		}
		return
	}
	t.Fatal("no spawn tool")
}

// A thread that still holds the older tool list can send lifecycle "worker"
// beside envelope, group, and notify: the tool answers the same 400 spawn
// gives, before any room exists.
func TestSpawnToolRefusesWorkerLifecycle(t *testing.T) {
	app := appcontrol.New(context.Background(), nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	cat := Conversation(app)
	_, err := cat.Call(t.Context(), "c_self", "spawn",
		json.RawMessage(`{"prompt":"x","lifecycle":"worker","envelope":"read","group":"g","notify":true}`))
	if err == nil {
		t.Fatal("the tool accepted lifecycle worker")
	}
	want := `lifecycle "worker" is not available: spawn opens ordinary threads only. Leave lifecycle out to open one.`
	if ae := apperror.As(err); ae.StatusCode() != 400 || ae.Error() != want {
		t.Fatalf("err = %v (status %d), want 400 %q", err, ae.StatusCode(), want)
	}
}

// The catalog boundary only decodes and renders: the same values reach the
// application, and the write answers a receipt — ok and the project id,
// never the folders or instructions the caller sent.
func TestCreateProjectCallDelegatesAndAnswersTheProject(t *testing.T) {
	creator := &createProjectStub{}
	cat := conversationCatalogForCreateProject(creator)
	res, err := cat.Call(t.Context(), "c_self", "create_project", json.RawMessage(`{"name":"Site","folders":["/tmp/site"],"pinned":true}`))
	if err != nil {
		t.Fatal(err)
	}
	if creator.name != "Site" || len(creator.folders) != 1 || creator.folders[0] != "/tmp/site" || !creator.pinned {
		t.Fatalf("delegated input = %q %v pinned %v", creator.name, creator.folders, creator.pinned)
	}
	var out struct {
		OK   bool   `json:"ok"`
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal([]byte(res.Text()), &out); err != nil {
		t.Fatalf("result is not receipt JSON: %v\n%s", err, res.Text())
	}
	if !out.OK || out.ID != "p_new" || out.Name != "" {
		t.Fatalf("receipt = %+v\n%s", out, res.Text())
	}
	if strings.Contains(res.Text(), "folders") || strings.Contains(res.Text(), "instructions") {
		t.Fatalf("receipt echoes the project: %s", res.Text())
	}

	res, err = conversationCatalogForResidentProject(creator).Call(t.Context(), "c_self", "edit_project", json.RawMessage(`{"id":"p_new","name":"Renamed","folders":["/tmp/other"]}`))
	if err != nil {
		t.Fatal(err)
	}
	if creator.editedID != "p_new" || creator.editedName != "Renamed" || len(creator.editedFolders) != 1 || creator.editedFolders[0] != "/tmp/other" {
		t.Fatalf("delegated edit = %q %q %v", creator.editedID, creator.editedName, creator.editedFolders)
	}
	var edit struct {
		OK   bool   `json:"ok"`
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal([]byte(res.Text()), &edit); err != nil {
		t.Fatalf("edit result is not receipt JSON: %v\n%s", err, res.Text())
	}
	if !edit.OK || edit.ID != "p_new" || edit.Name != "" {
		t.Fatalf("edit receipt = %+v\n%s", edit, res.Text())
	}
	if strings.Contains(res.Text(), "instructions") || strings.Contains(res.Text(), "folders") {
		t.Fatalf("edit receipt echoes the project: %s", res.Text())
	}
}

// stubRooms answers Info/List for the resident gate; every other Rooms
// method is unused by delete and returns its zero value.
type stubRooms struct{ infos map[string]bool }

func (s stubRooms) List(context.Context) ([]drepo.ConversationInfo, error) {
	out := make([]drepo.ConversationInfo, 0, len(s.infos))
	for id, resident := range s.infos {
		out = append(out, drepo.ConversationInfo{ID: id, Marks: valueobject.RoomMarks{Resident: resident}})
	}
	return out, nil
}
func (s stubRooms) Info(_ context.Context, id string) (drepo.ConversationInfo, error) {
	if resident, ok := s.infos[id]; ok {
		return drepo.ConversationInfo{ID: id, Marks: valueobject.RoomMarks{Resident: resident}}, nil
	}
	return drepo.ConversationInfo{}, apperror.NewNotFoundError("conversation "+id, nil)
}
func (s stubRooms) History(context.Context, string, int, int) ([]entity.Message, error) {
	return nil, nil
}
func (s stubRooms) PendingApprovals(string) []valueobject.ApprovalRequest { return nil }
func (s stubRooms) PendingElicitations(string) []valueobject.Elicitation  { return nil }
func (s stubRooms) LiveActivity(string) []appjob.LiveToolCall             { return nil }
func (s stubRooms) AnswerElicitation(string, string, valueobject.ElicitationAnswer) error {
	return nil
}
func (s stubRooms) Annotate(context.Context, string, appconversation.Annotation) (bool, error) {
	return false, nil
}
func (s stubRooms) Environment(context.Context, string) (enum.Environment, error) {
	return enum.EnvironmentLocal, nil
}
func (s stubRooms) OpenFile(context.Context, appconversation.Place, string) (io.ReadCloser, fs.FileInfo, string, error) {
	return nil, nil, "", fs.ErrNotExist
}
func (s stubRooms) Workspace(context.Context, string) (string, error) { return "", nil }
func (s stubRooms) Workers(context.Context, string) ([]drepo.ConversationInfo, error) {
	return nil, nil
}
func (s stubRooms) Continuing(string) bool                       { return false }
func (s stubRooms) ContinuationOwed(drepo.ConversationInfo) bool { return false }

type stubDeleter struct {
	mu     sync.Mutex
	calls  []stubDeleteCall
	report appconversation.DeleteReport
}

type stubDeleteCall struct {
	convID      string
	requireIdle bool
}

func (s *stubDeleter) DeleteReport(_ context.Context, convID string, requireIdle bool) (appconversation.DeleteReport, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, stubDeleteCall{convID, requireIdle})
	return s.report, nil
}

func catalogWithRooms(t *testing.T, rooms stubRooms, deleter *stubDeleter) Catalog {
	t.Helper()
	app := appcontrol.New(context.Background(), rooms, nil, deleter, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	return Conversation(app)
}

func toolNames(tools []mcp.Tool) []string {
	out := make([]string, 0, len(tools))
	for _, t := range tools {
		out = append(out, t.Name)
	}
	return out
}

// delete is registered statically but filtered per room: the resident sees
// it, everyone else does not — and a direct call by name still hits the
// use case's own gate.
func TestDeleteToolVisibilityAndGate(t *testing.T) {
	deleter := &stubDeleter{report: appconversation.DeleteReport{Messages: 4}}
	cat := catalogWithRooms(t, stubRooms{infos: map[string]bool{"c_user": false, "c_boss": true, "c_x": false}}, deleter)

	var sawDelete bool
	for _, tool := range cat.Tools {
		if tool.Name == "delete" {
			sawDelete = true
		}
	}
	if !sawDelete {
		t.Fatal("delete missing from the static catalog")
	}

	userTools, err := cat.FilterTools(t.Context(), "c_user", cat.Tools)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range toolNames(userTools) {
		if name == "delete" {
			t.Fatalf("non-resident list still offers delete: %v", toolNames(userTools))
		}
	}
	bossTools, err := cat.FilterTools(t.Context(), "c_boss", cat.Tools)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, name := range toolNames(bossTools) {
		found = found || name == "delete"
	}
	if !found {
		t.Fatalf("resident list lost delete: %v", toolNames(bossTools))
	}
	// An unknown caller — the probe's empty self — is not resident either.
	anonTools, err := cat.FilterTools(t.Context(), "", cat.Tools)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range toolNames(anonTools) {
		if name == "delete" {
			t.Fatal("empty self must not see delete")
		}
	}

	if _, err := cat.Call(t.Context(), "c_user", "delete", json.RawMessage(`{"thread":"c_x"}`)); err == nil {
		t.Fatal("non-resident delete call must fail")
	} else if apperror.As(err).StatusCode() != 403 {
		t.Fatalf("non-resident delete = %v, want 403", err)
	}
	if len(deleter.calls) != 0 {
		t.Fatal("a refused delete reached the deleter")
	}

	res, err := cat.Call(t.Context(), "c_boss", "delete", json.RawMessage(`{"thread":"c_x"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Text(), `"deleted": true`) || !strings.Contains(res.Text(), `"id": "c_x"`) {
		t.Fatalf("delete result = %s", res.Text())
	}
	if len(deleter.calls) != 1 || deleter.calls[0].convID != "c_x" || !deleter.calls[0].requireIdle {
		t.Fatalf("deleter calls = %+v", deleter.calls)
	}
}
