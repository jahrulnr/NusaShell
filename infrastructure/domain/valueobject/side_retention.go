package valueobject

import (
	"errors"
	"time"
)

// SideRetention is how long a detached side room's files remain
// readable to the lead it detached from. The timestamp on the room is the
// authority; every reader and the sweep add this same duration to it.
const SideRetention = 24 * time.Hour

// SideRetentionDeadline answers the instant a room detached at
// detachedAt stops being retained.
func SideRetentionDeadline(detachedAt time.Time) time.Time {
	return detachedAt.Add(SideRetention)
}

// RetainedSide is a lead room's pointer to its latest detached
// room of one side: the room id and the retention deadline computed when the
// detach committed. Older detached rooms remain readable by id until
// their own deadlines; this value names only the latest one.
type RetainedSide struct {
	id        string
	expiresAt time.Time
}

// NewRetainedSide validates the pointer a lead stores. The deadline
// must already be the detached room's own deadline; the value object does
// not infer it from the current clock.
func NewRetainedSide(id string, expiresAt time.Time) (RetainedSide, error) {
	if err := ValidID(id); err != nil {
		return RetainedSide{}, err
	}
	if expiresAt.IsZero() {
		return RetainedSide{}, errors.New("a retained side room needs its retention deadline")
	}
	return RetainedSide{id: id, expiresAt: expiresAt.UTC()}, nil
}

// IsZero reports that the lead has no such pointer.
func (r RetainedSide) IsZero() bool { return r.id == "" }

// ID is the detached room id.
func (r RetainedSide) ID() string { return r.id }

// ExpiresAt is the retention deadline the lead renders.
func (r RetainedSide) ExpiresAt() time.Time { return r.expiresAt }
