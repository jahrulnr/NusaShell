package repoboss

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func TestStoreRoundTrip(t *testing.T) {
	ctx := context.Background()
	s := New(filepath.Join(t.TempDir(), "boss", "state.json"))
	empty, err := s.Load(ctx)
	if err != nil || len(empty.Deliveries) != 0 || empty.Run.Running {
		t.Fatalf("missing file must load empty: %+v %v", empty, err)
	}
	chat, _ := valueobject.NewChatRef("telegram", "42", "7")
	now := time.Now().UTC().Truncate(time.Second)
	in := drepo.BossState{
		Heartbeat:   drepo.BossHeartbeat{LastAt: now, LastOutcome: "ran"},
		Incidents:   []drepo.BossIncident{{Key: "disk.data", Source: "disk", Severity: enum.EventUrgent, Title: "low", Since: now, LastSeen: now, Count: 2}},
		Deliveries:  []*drepo.BossDelivery{{MessageID: "m1", Chat: chat, Display: "Owner", State: "sending", Urgent: true, Attempts: 1, CreatedAt: now, Text: "report"}},
		Run:         drepo.BossRun{Running: true, PID: 9, StartedAt: now, AliveAt: now},
		CrashCursor: now,
	}
	if err := s.Save(ctx, in); err != nil {
		t.Fatal(err)
	}
	out, err := s.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Deliveries) != 1 || out.Deliveries[0].Chat.Key() != chat.Key() || out.Deliveries[0].Text != "report" || out.Deliveries[0].State != "sending" || !out.Deliveries[0].Urgent {
		t.Fatalf("delivery did not survive: %+v", out.Deliveries)
	}
	if len(out.Incidents) != 1 || out.Incidents[0].Count != 2 || !out.Run.Running || !out.CrashCursor.Equal(now) || !out.Heartbeat.LastAt.Equal(now) {
		t.Fatalf("state did not survive: %+v", out)
	}
}
