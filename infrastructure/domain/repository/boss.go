package repository

import (
	"context"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// BossState is the operational state of NusaBoss that must outlive the
// process: the heartbeat's last run, open incidents, report deliveries still
// in flight, the run marker that tells a clean exit from a crash, and how far
// the host crash log was read. The resident room itself is a conversation and
// lives in the conversation store.
type BossState struct {
	Heartbeat  BossHeartbeat   `json:"heartbeat"`
	Incidents  []BossIncident  `json:"incidents"`
	Deliveries []*BossDelivery `json:"deliveries"`
	Run        BossRun         `json:"run"`
	// CrashCursor is the time up to which the host crash log was read.
	CrashCursor time.Time `json:"crashCursor,omitzero"`
}

// BossHeartbeat is the last scheduled check.
type BossHeartbeat struct {
	LastAt      time.Time `json:"lastAt,omitzero"`
	LastOutcome string    `json:"lastOutcome,omitempty"`
	LastError   string    `json:"lastError,omitempty"`
}

// BossIncident is an open condition a source reported, keyed so repeated
// samples update it instead of alerting again.
type BossIncident struct {
	Key      string             `json:"key"`
	Source   string             `json:"source"`
	Severity enum.EventSeverity `json:"severity"`
	Title    string             `json:"title"`
	Since    time.Time          `json:"since"`
	LastSeen time.Time          `json:"lastSeen"`
	// Count is how many samples the incident absorbed.
	Count int `json:"count"`
	// Occurrence is a one-off event, not an ongoing condition.
	Occurrence bool `json:"occurrence,omitempty"`
}

// BossDelivery is one report's trip to one linked chat. Text is the report
// as written, so a retry resends it without running the analysis again.
type BossDelivery struct {
	ID        string              `json:"id"`
	MessageID string              `json:"messageId"`
	Chat      valueobject.ChatRef `json:"-"`
	Display   string              `json:"display"`
	State     string              `json:"state"`
	Urgent    bool                `json:"urgent,omitempty"`
	Attempts  int                 `json:"attempts"`
	Reason    string              `json:"reason,omitempty"`
	CreatedAt time.Time           `json:"createdAt"`
	NextAt    time.Time           `json:"nextAt,omitzero"`
	Text      string              `json:"text"`
}

// BossRun is the marker of the process that last ran NusaBoss. Running stays
// true until a clean shutdown clears it, so a process that died leaves it
// set; AliveAt is its last sign of life and BootAt the host boot it ran in.
type BossRun struct {
	Running   bool      `json:"running"`
	PID       int       `json:"pid,omitempty"`
	StartedAt time.Time `json:"startedAt,omitzero"`
	AliveAt   time.Time `json:"aliveAt,omitzero"`
	BootAt    time.Time `json:"bootAt,omitzero"`
}

// BossStateRepository loads and saves the state as one document. Save
// replaces it atomically: a crash mid-write leaves the previous document.
type BossStateRepository interface {
	Load(ctx context.Context) (BossState, error)
	Save(ctx context.Context, st BossState) error
}
