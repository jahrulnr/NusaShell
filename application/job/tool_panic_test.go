package job

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	"github.com/jahrulnr/nusashell/infrastructure/system/serverlog"
)

// panicTool crashes the way a real adapter bug does — inside Execute. The
// turn seam must contain it: the call records a failed result and the turn
// goes on, instead of the panic taking the whole job down.
type panicTool struct{ schema valueobject.ToolSchema }

func newPanicTool(t *testing.T, name string) *panicTool {
	t.Helper()
	schema, err := valueobject.NewToolSchema(name, "panics inside Execute",
		json.RawMessage(`{"type":"object"}`), true, enum.ToolPermissionAgent)
	if err != nil {
		t.Fatal(err)
	}
	return &panicTool{schema: schema}
}

func (p *panicTool) Schema() valueobject.ToolSchema { return p.schema }

func (p *panicTool) Execute(context.Context, entity.ToolCall, dservice.ToolEmitter) (dservice.ToolResult, error) {
	panic("synthetic tool panic")
}

// A panicking tool is the call's own failed result: the persisted output is
// the public internal-bug text — no stack, no panic value — the call is
// marked failed, the provider is called again, and the turn completes. The
// stack and panic value land in the job log instead. Mutation target:
// removing the recover at the Execute seam lets the panic kill runTurn —
// red.
func TestToolPanicIsAFailedResultNotAKilledTurn(t *testing.T) {
	panicDir := t.TempDir()
	t.Cleanup(func() { _ = serverlog.ClosePanicFile() })
	if err := serverlog.OpenPanicFile(panicDir); err != nil {
		t.Fatalf("OpenPanicFile: %v", err)
	}
	var logBuf bytes.Buffer
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 4},
		Log:         slog.New(slog.NewTextHandler(&logBuf, nil)),
	}
	tool := newPanicTool(t, "exec")
	bundle := EnvironmentBundle{Tools: map[string]dservice.Tool{"exec": tool}}
	d.Environments = map[enum.Environment]EnvironmentDriver{enum.EnvironmentLocal: bundle}
	conv := seedRoom(t, d.Convs, "room", "hi")

	svc := &callThenAnswerSvc{name: "exec"}
	if err := d.runTurn(t.Context(), "room", conv, bundle, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatalf("a panicking tool must not end the turn: %v", err)
	}
	if svc.calls < 2 {
		t.Fatalf("provider calls = %d — the turn never continued past the panicked tool", svc.calls)
	}

	const want = "error: the tool hit an internal bug (panic); the stack trace is in the server log"
	loaded, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	var found *entity.ToolCall
	for _, m := range loaded.Messages() {
		for i := range m.ToolCalls() {
			c := m.ToolCalls()[i]
			if c.ID() == "call_1" {
				found = &c
			}
		}
	}
	if found == nil {
		t.Fatal("the exec call is not in the persisted history")
	}
	if found.Output() != want {
		t.Fatalf("tool output = %q, want %q", found.Output(), want)
	}
	if !found.Failed() {
		t.Fatal("a panicked call is a failed call — the record must say so")
	}
	if last := loaded.Last(); last == nil || last.Content() != "reviewed" {
		t.Fatalf("last = %+v, want the answer after the panic", last)
	}
	if _, failed := loaded.Failure(); failed {
		t.Fatal("the turn recorded a failure — a tool panic is the call's outcome, not the turn's")
	}

	logs := logBuf.String()
	for _, want := range []string{"tool panicked", "synthetic tool panic", "stack="} {
		if !strings.Contains(logs, want) {
			t.Fatalf("log missing %q:\n%s", want, logs)
		}
	}

	// The seam's recover also reports to panic.log under its site.
	b, err := os.ReadFile(filepath.Join(panicDir, "panic.log"))
	if err != nil {
		t.Fatalf("read panic.log: %v", err)
	}
	if got := string(b); !strings.Contains(got, "job.Deps.finishPending") || !strings.Contains(got, "synthetic tool panic") {
		t.Fatalf("panic.log lacks the site record:\n%s", got)
	}
}
