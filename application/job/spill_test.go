package job

import (
	"bytes"
	"context"
	"crypto/sha256"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
)

// spillSvc asks for one tool call on the first Send, then answers.
type spillSvc struct {
	calls int
	tool  string
}

func (s *spillSvc) Send(_ context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ string, _ string, _ entity.Model, _ event.TurnEventHandler) (entity.TextReply, error) {
	var tr entity.TextReply
	s.calls++
	m, _ := entity.NewMessage(enum.RoleAssistant, "working")
	if s.calls == 1 {
		tc, err := entity.NewToolCall("c1", s.tool, "{}", enum.TooltypeOrigin)
		if err != nil {
			return tr, err
		}
		m.AddToolCall(tc)
		m.SetFinishReason(enum.FinishReasonToolCalls)
	} else {
		m, _ = entity.NewMessage(enum.RoleAssistant, "done")
	}
	tr.Message = &m
	return tr, nil
}

// oversizedTool returns its whole text as the result — a tool that never
// spills on its own, so the turn boundary owns the complete copy.
type oversizedTool struct{ text string }

func (oversizedTool) Schema() valueobject.ToolSchema {
	s, _ := valueobject.NewToolSchema("big", "returns a huge result", nil, true, enum.ToolPermissionAgent)
	return s
}

func (t oversizedTool) Execute(context.Context, entity.ToolCall, dservice.ToolEmitter) (dservice.ToolResult, error) {
	return dservice.ToolResult{Text: t.text}, nil
}

// selfSpillTool writes its own spill file through the same store, then
// reports Spilled — the turn boundary must leave it alone even when the
// returned text still exceeds the budget.
type selfSpillTool struct {
	outputs drepo.ToolOutput
	text    string
}

func (selfSpillTool) Schema() valueobject.ToolSchema {
	s, _ := valueobject.NewToolSchema("selfspill", "spills its own output", nil, true, enum.ToolPermissionAgent)
	return s
}

func (t selfSpillTool) Execute(ctx context.Context, call entity.ToolCall, _ dservice.ToolEmitter) (dservice.ToolResult, error) {
	spill, err := t.outputs.Reserve(ctx, dservice.ConversationID(ctx), call.ID())
	if err != nil {
		return dservice.ToolResult{}, err
	}
	w, err := spill.Open()
	if err != nil {
		return dservice.ToolResult{}, err
	}
	if _, err := w.Write([]byte(t.text)); err != nil {
		_ = w.Close()
		return dservice.ToolResult{}, err
	}
	if err := w.Close(); err != nil {
		return dservice.ToolResult{}, err
	}
	return dservice.ToolResult{Text: t.text, Spilled: true}, nil
}

// lateCancelOversizedTool cancels the turn ctx inside Execute, then
// reports a result bigger than the budget — the shape of an interrupt
// landing between the result and the spill write.
type lateCancelOversizedTool struct {
	schema valueobject.ToolSchema
	do     context.CancelFunc
	text   string
}

func (t lateCancelOversizedTool) Schema() valueobject.ToolSchema { return t.schema }

func (t lateCancelOversizedTool) Execute(context.Context, entity.ToolCall, dservice.ToolEmitter) (dservice.ToolResult, error) {
	t.do()
	return dservice.ToolResult{Text: t.text}, nil
}

// countingOutputs wraps the real store and counts Reserve calls — the
// tool's own spill and the boundary's would both land here.
type countingOutputs struct {
	drepo.ToolOutput
	reserves int
}

func (c *countingOutputs) Reserve(ctx context.Context, convID, callID string) (drepo.ToolOutputSpill, error) {
	c.reserves++
	return c.ToolOutput.Reserve(ctx, convID, callID)
}

// spillFixture builds the turn's deps on one store root: the conversation
// repository and the tool-output repository share it, so a room's
// tool-output folder sits inside its own directory exactly as in
// production.
func spillFixture(t *testing.T, root string, outputs drepo.ToolOutput) (Deps, *aggregate.Conversation, drepo.Conversation) {
	t.Helper()
	repo := repoconversation.NewConversationRepository(root)
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		SummaryTool: mustSummaryTool(t),
		Convs:       honoringConvs{repo},
		ToolOutputs: outputs,
		Config:      config.ConversationConfig{MaxTurnStep: 4},
	}
	conv, _ := aggregate.NewConversation("room")
	user, _ := entity.NewMessage(enum.RoleUser, "hi")
	conv.Append(user)
	if err := repo.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.AppendMessage(t.Context(), "room", user); err != nil {
		t.Fatal(err)
	}
	return d, conv, repo
}

func spillFiles(t *testing.T, root string) []string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(root, "room", "tool-output", "*.log"))
	if err != nil {
		t.Fatal(err)
	}
	return matches
}

// An oversized result from a tool that never spilled gets its complete
// copy written at the turn boundary: the file is byte-identical to what
// the tool returned, the stored call carries the ref, and the view the
// model replays names it in the truncation marker.
func TestTurnSpillsOversizedToolOutput(t *testing.T) {
	root := t.TempDir()
	outputs, err := repoconversation.NewToolOutputRepository(root)
	if err != nil {
		t.Fatal(err)
	}
	d, conv, repo := spillFixture(t, root, outputs)

	big := strings.Repeat("y", 100*1024)
	driver := EnvironmentBundle{Tools: map[string]dservice.Tool{"big": oversizedTool{text: big}}}
	svc := &spillSvc{tool: "big"}
	if err := d.runTurn(t.Context(), "room", conv, driver, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}

	files := spillFiles(t, root)
	if len(files) != 1 {
		t.Fatalf("spill files = %v, want exactly one", files)
	}
	data, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	fileSum := sha256.Sum256(data)
	wantSum := sha256.Sum256([]byte(big))
	if !bytes.Equal(data, []byte(big)) || fileSum != wantSum {
		t.Fatalf("spill file not byte-identical to tool output (%x vs %x)", fileSum, wantSum)
	}
	// Keep a copy outside TempDir when asked, so the report can hash a
	// live path.
	if dir := os.Getenv("NUSASHELL_SPILL_EVIDENCE"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err == nil {
			_ = os.WriteFile(filepath.Join(dir, "spill.log"), data, 0o600)
		}
	}
	t.Logf("spill file: %s\nsha256 file: %x\nsha256 tool output: %x", files[0], fileSum, wantSum)

	stored, err := repo.Load(context.Background(), "room")
	if err != nil {
		t.Fatal(err)
	}
	var got entity.ToolCall
	for _, m := range stored.Messages() {
		for _, tc := range m.ToolCalls() {
			if tc.ID() == "c1" {
				got = tc
			}
		}
	}
	if got.SpillRef() == "" || !strings.Contains(got.SpillRef(), "full output: ") {
		t.Fatalf("stored spillRef = %q", got.SpillRef())
	}
	view := got.OutputWithMiddleTruncate()
	for _, want := range []string{"bytes omitted", "full output: " + files[0]} {
		if !strings.Contains(view, want) {
			t.Fatalf("model view missing %q: %q", want, view)
		}
	}
}

// A tool that already spilled its own output is not spilled again: one
// Reserve total, one file, even though the returned text still exceeds
// the budget.
func TestTurnDoesNotDoubleSpillSelfSpilledResult(t *testing.T) {
	root := t.TempDir()
	inner, err := repoconversation.NewToolOutputRepository(root)
	if err != nil {
		t.Fatal(err)
	}
	outputs := &countingOutputs{ToolOutput: inner}
	d, conv, _ := spillFixture(t, root, outputs)

	big := strings.Repeat("z", 100*1024)
	driver := EnvironmentBundle{Tools: map[string]dservice.Tool{
		"selfspill": selfSpillTool{outputs: outputs, text: big},
	}}
	svc := &spillSvc{tool: "selfspill"}
	if err := d.runTurn(t.Context(), "room", conv, driver, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	if outputs.reserves != 1 {
		t.Fatalf("Reserve calls = %d, want exactly the tool's own spill", outputs.reserves)
	}
	if files := spillFiles(t, root); len(files) != 1 {
		t.Fatalf("spill files = %v, want exactly one", files)
	}
}

// The result is already computed when the ctx dies between Execute and
// the spill write — the same hole the output patch fills with
// WithoutCancel. The complete copy must still land, or the next turn
// replays a clipped result that names no file.
func TestTurnSpillsOversizedResultAfterLateCancel(t *testing.T) {
	root := t.TempDir()
	outputs, err := repoconversation.NewToolOutputRepository(root)
	if err != nil {
		t.Fatal(err)
	}
	d, conv, repo := spillFixture(t, root, outputs)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	big := strings.Repeat("w", 100*1024)
	schema, _ := valueobject.NewToolSchema("big", "huge result", nil, true, enum.ToolPermissionAgent)
	driver := EnvironmentBundle{Tools: map[string]dservice.Tool{
		"big": lateCancelOversizedTool{schema: schema, do: cancel, text: big},
	}}
	svc := &spillSvc{tool: "big"}
	_ = d.runTurn(ctx, "room", conv, driver, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{})

	files := spillFiles(t, root)
	if len(files) != 1 {
		t.Fatalf("spill files = %v, want the complete copy even though the turn ctx died", files)
	}
	data, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, []byte(big)) {
		t.Fatal("spill file is not byte-identical to the tool's result")
	}
	stored, err := repo.Load(context.Background(), "room")
	if err != nil {
		t.Fatal(err)
	}
	var got entity.ToolCall
	for _, m := range stored.Messages() {
		for _, tc := range m.ToolCalls() {
			if tc.ID() == "c1" {
				got = tc
			}
		}
	}
	if !got.HasOutput() {
		t.Fatal("the computed output was not persisted")
	}
	if got.SpillRef() == "" {
		t.Fatal("spillRef empty — a replayed clip would name no complete copy")
	}
	if view := got.OutputWithMiddleTruncate(); !strings.Contains(view, "bytes omitted") || !strings.Contains(view, "full output: ") {
		t.Fatalf("model view = %q", view)
	}
}

// A result inside the budget never touches the spill store.
func TestTurnDoesNotSpillSmallResult(t *testing.T) {
	root := t.TempDir()
	inner, err := repoconversation.NewToolOutputRepository(root)
	if err != nil {
		t.Fatal(err)
	}
	outputs := &countingOutputs{ToolOutput: inner}
	d, conv, _ := spillFixture(t, root, outputs)

	driver := EnvironmentBundle{Tools: map[string]dservice.Tool{"quiet": quietTool{}}}
	svc := &spillSvc{tool: "quiet"}
	if err := d.runTurn(t.Context(), "room", conv, driver, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	if outputs.reserves != 0 {
		t.Fatalf("Reserve calls = %d, want none for a small result", outputs.reserves)
	}
	if files := spillFiles(t, root); len(files) != 0 {
		t.Fatalf("spill files = %v, want none", files)
	}
}
