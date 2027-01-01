package toolexec

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/system"
)

// cutLabelMax bounds the label a cut session is reported with: a command can
// be a whole script.
const cutLabelMax = 200

// Record keeps a record of every session the store runs from here on. It is
// set once, before the first session opens.
func (s *SessionStore) Record(records drepo.ExecSessions) {
	s.mu.Lock()
	s.records = records
	s.mu.Unlock()
}

// EndLeftovers ends what the previous server left running and answers the
// sessions it cut off. A clean shutdown leaves no process behind, and on
// Windows neither does a crash; elsewhere a killed server's sessions run on,
// where no roster shows them and nobody can stop them. It runs before any turn
// starts, so a resumed turn finds the ports and files its session held free.
func (s *SessionStore) EndLeftovers(ctx context.Context) ([]drepo.ExecSession, error) {
	s.mu.Lock()
	records := s.records
	s.mu.Unlock()
	if records == nil {
		return nil, nil
	}
	cut, err := records.List(ctx)
	if err != nil {
		return nil, err
	}
	for _, rec := range cut {
		mark := dservice.AgentPageWorkEnv + "=" + dservice.AgentPageMarkerConv + rec.ConversationID
		if system.KillLeftover(rec.PID, rec.ProcessStart, mark) {
			slog.Warn("ended an exec session the previous server left running",
				"conversation", rec.ConversationID, "session", rec.SessionID, "pid", rec.PID)
		}
	}
	return cut, nil
}

// SettleCut tells each room that the restart ended its session, then forgets
// the record. An opted-in session may wake its room for it — that is the end
// it asked to hear about; any other waits for the room's next turn.
func (s *SessionStore) SettleCut(ctx context.Context, cut []drepo.ExecSession) {
	s.mu.Lock()
	fn, records := s.onExit, s.records
	s.mu.Unlock()
	for _, rec := range cut {
		if fn != nil {
			detail := "ended by a nusashell restart"
			if rec.Remote {
				detail = "ended by a nusashell restart; it ran on a remote machine, so check there that the process is gone"
			}
			label := []rune(rec.Label)
			if len(label) > cutLabelMax {
				label = append(label[:cutLabelMax], '…')
			}
			fn(rec.ConversationID, dservice.Completion{
				Source: completionSource, ID: strconv.Itoa(rec.SessionID), Status: "stopped",
				Detail: fmt.Sprintf("%s\nIt ran: %s", detail, string(label)), Quiet: !rec.Wake,
			})
		}
		if err := records.Delete(ctx, rec.ConversationID, rec.SessionID); err != nil {
			slog.Warn("exec session record not cleared", "conversation", rec.ConversationID, "session", rec.SessionID, "error", err)
		}
	}
}
