package enum

// Checkpoint is the point of a change a fusion lead asks its critic to
// review: the plan before the work starts, or the finished result.
type Checkpoint string

const (
	CheckpointPlan   Checkpoint = "plan"
	CheckpointResult Checkpoint = "result"
)

func (c Checkpoint) String() string { return string(c) }

// ParseCheckpoint reads a stored or submitted checkpoint; anything else is
// not one.
func ParseCheckpoint(v string) (Checkpoint, bool) {
	switch c := Checkpoint(v); c {
	case CheckpointPlan, CheckpointResult:
		return c, true
	}
	return "", false
}
