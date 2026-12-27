package valueobject

import (
	"errors"
	"time"
)

// SidekickRetention is how long a detached fusion sidekick's files remain
// readable to the lead it detached from. The timestamp on the room is the
// authority; every reader and the sweep add this same duration to it.
const SidekickRetention = 24 * time.Hour

// SidekickRetentionDeadline answers the instant a room detached at
// detachedAt stops being retained.
func SidekickRetentionDeadline(detachedAt time.Time) time.Time {
	return detachedAt.Add(SidekickRetention)
}

// RetainedSidekick is a lead room's pointer to its latest detached
// sidekick: the room id and the retention deadline computed when the
// detach committed. Older detached rooms remain readable by id until
// their own deadlines; this value names only the latest one.
type RetainedSidekick struct {
	id        string
	expiresAt time.Time
}

// NewRetainedSidekick validates the pointer a lead stores. The deadline
// must already be the detached room's own deadline; the value object does
// not infer it from the current clock.
func NewRetainedSidekick(id string, expiresAt time.Time) (RetainedSidekick, error) {
	if err := ValidID(id); err != nil {
		return RetainedSidekick{}, err
	}
	if expiresAt.IsZero() {
		return RetainedSidekick{}, errors.New("a retained sidekick needs its retention deadline")
	}
	return RetainedSidekick{id: id, expiresAt: expiresAt.UTC()}, nil
}

// IsZero reports that the lead has no latest detached sidekick pointer.
func (r RetainedSidekick) IsZero() bool { return r.id == "" }

// ID is the detached sidekick room id.
func (r RetainedSidekick) ID() string { return r.id }

// ExpiresAt is the retention deadline the lead renders.
func (r RetainedSidekick) ExpiresAt() time.Time { return r.expiresAt }
