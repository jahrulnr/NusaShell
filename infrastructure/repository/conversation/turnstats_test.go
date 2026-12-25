package repoconversation

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// What the completed turn measured survives a reload on the reply that
// closed it.
func TestTurnStatsRoundTrips(t *testing.T) {
	dir := t.TempDir()
	repo := NewConversationRepository(dir)
	room := newConv(t, "c_turnstats")
	if err := repo.Save(t.Context(), room); err != nil {
		t.Fatal(err)
	}
	reply, err := entity.NewMessage(enum.RoleAssistant, "done")
	if err != nil {
		t.Fatal(err)
	}
	want := valueobject.TurnStats{DurationMS: 42000, AnswerTokens: 840, OutputSpanMS: 4000}
	reply.SetTurnStats(want)
	if _, err := repo.AppendMessage(t.Context(), room.ID(), reply); err != nil {
		t.Fatal(err)
	}
	history, err := NewConversationRepository(dir).LoadAt(t.Context(), room.ID(), 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 1 || history[0].TurnStats() != want {
		t.Fatalf("history = %+v, want turnStats %+v", history, want)
	}
}

// A record without the field loads zero, and encoding it writes no key —
// older replies keep their old bytes.
func TestTurnStatsAbsentStaysAbsent(t *testing.T) {
	m, err := entity.NewMessage(enum.RoleAssistant, "old reply")
	if err != nil {
		t.Fatal(err)
	}
	rec := encodeMessage(m)
	if rec.TurnStats != nil {
		t.Fatalf("record carries turnStats: %+v", rec.TurnStats)
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "turnStats") {
		t.Fatalf("encoded record names turnStats: %s", raw)
	}
	back, err := decodeMessage(rec)
	if err != nil {
		t.Fatal(err)
	}
	if !back.TurnStats().IsZero() {
		t.Fatalf("decoded turnStats = %+v, want zero", back.TurnStats())
	}
}
