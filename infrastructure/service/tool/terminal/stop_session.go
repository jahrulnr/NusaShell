package toolexec

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// stopCollectWait bounds how long a stop waits for the last output.
const stopCollectWait = 2 * time.Second

// StopSessionTool ends a session the agent opened. Ctrl-C through write_stdin
// is a request a process may ignore, and Windows has none at all; a session
// has no time limit, so its agent needs an end that always works.
type StopSessionTool struct {
	schema valueobject.ToolSchema
	store  dservice.TerminalSessions
}

func NewStopSessionTool(store dservice.TerminalSessions) (dservice.Tool, error) {
	if store == nil {
		return nil, errors.New("terminal session store is required")
	}
	schema, err := valueobject.NewToolSchema(
		"stop_session",
		"Stop a terminal session opened by exec_session: kills its whole process tree at once and returns the output you have not read yet. Sessions have no time limit, so stop each one you no longer need. To let a program shut down cleanly, send \\u0003 with write_stdin first. An unknown id answers with the sessions still running in this thread.",
		json.RawMessage(`{"type":"object","properties":{"session_id":{"type":"integer","description":"Session id returned by exec_session"}},"required":["session_id"]}`),
		true,
		enum.ToolPermissionAgent,
	)
	if err != nil {
		return nil, err
	}
	return &StopSessionTool{schema: schema, store: store}, nil
}

func (tool *StopSessionTool) Schema() valueobject.ToolSchema { return tool.schema }

func (tool *StopSessionTool) Execute(ctx context.Context, call entity.ToolCall, emit dservice.ToolEmitter) (dservice.ToolResult, error) {
	if err := ctx.Err(); err != nil {
		return dservice.ToolResult{}, err
	}
	convID := dservice.ConversationID(ctx)
	if err := valueobject.ValidID(convID); err != nil {
		return dservice.ToolResult{}, fmt.Errorf("stop_session conversation id: %w", err)
	}
	var input struct {
		SessionID int `json:"session_id"`
	}
	if err := json.Unmarshal([]byte(call.Input()), &input); err != nil {
		return dservice.ToolResult{}, fmt.Errorf("invalid stop_session input: %w", err)
	}
	start := time.Now()
	// The kill takes no turn on the interaction lock: a poll in flight must
	// not hold it back. One that already ended still has its exit to read.
	if err := tool.store.Stop(convID, input.SessionID, dservice.StoppedByAgent); err != nil && !errors.Is(err, dservice.ErrTerminalSessionGone) {
		return dservice.ToolResult{}, fmt.Errorf("session %d could not be stopped and still runs: %w", input.SessionID, err)
	}
	var text string
	err := tool.store.Interact(ctx, convID, input.SessionID, func(sess dservice.TerminalSession) error {
		poll := sess.Collect(ctx, stopCollectWait, emit)
		text = formatPoll(sess.ID(), poll, start, call.OutputWithMiddleTruncateWindow(poll.Output, poll.Output, len(poll.Output), ""))
		if ctx.Err() == nil {
			sess.AcknowledgeExit()
		}
		return nil
	})
	if errors.Is(err, dservice.ErrTerminalSessionGone) {
		return dservice.ToolResult{}, sessionGone(tool.store, convID, input.SessionID)
	}
	if err != nil {
		return dservice.ToolResult{}, err
	}
	return dservice.ToolResult{Text: text}, nil
}

// sessionGone is the answer to an id that names no session of this room. It
// lists what does run: after a compaction or a restart the agent may hold an
// old id, and without this nothing would tell it which ones are live.
func sessionGone(store dservice.TerminalSessions, convID string, id int) error {
	return fmt.Errorf("session %d not found — it ended and was cleared, or a nusashell restart ended it; %s", id, runningSessions(store.Live(convID)))
}

// runningSessionsMax bounds the list an answer names.
const runningSessionsMax = 10

func runningSessions(live []dservice.LiveExecSession) string {
	if len(live) == 0 {
		return "no session is running in this thread"
	}
	var b strings.Builder
	b.WriteString("running in this thread: ")
	for i, s := range live[:min(len(live), runningSessionsMax)] {
		if i > 0 {
			b.WriteString(", ")
		}
		label := []rune(strings.Join(strings.Fields(s.Label), " "))
		if len(label) > 60 {
			label = append(label[:60], '…')
		}
		fmt.Fprintf(&b, "%d (%s)", s.ID, string(label))
	}
	if more := len(live) - runningSessionsMax; more > 0 {
		fmt.Fprintf(&b, ", and %d more", more)
	}
	return b.String()
}

var _ dservice.Tool = (*StopSessionTool)(nil)
