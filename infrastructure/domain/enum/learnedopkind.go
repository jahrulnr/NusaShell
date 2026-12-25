package enum

// LearnedOpKind is the closed set of operations the learn step's ops
// document may carry against the learned profile.
type LearnedOpKind string

const (
	LearnedOpAdd    LearnedOpKind = "add"
	LearnedOpUpdate LearnedOpKind = "update"
	LearnedOpMerge  LearnedOpKind = "merge"
	LearnedOpDrop   LearnedOpKind = "drop"
)

func (k LearnedOpKind) String() string { return string(k) }

func ParseLearnedOpKind(v string) (LearnedOpKind, bool) {
	switch k := LearnedOpKind(v); k {
	case LearnedOpAdd, LearnedOpUpdate, LearnedOpMerge, LearnedOpDrop:
		return k, true
	}
	return "", false
}
