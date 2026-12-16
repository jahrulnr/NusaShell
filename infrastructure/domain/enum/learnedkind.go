package enum

// LearnedKind is what a learned line says: "about" is who the owner is
// and how they work, delivered to every thread; "style" is how the
// assistant should talk with the owner, delivered only to rooms whose
// persona opts in.
type LearnedKind string

const (
	LearnedKindAbout LearnedKind = "about"
	LearnedKindStyle LearnedKind = "style"
)

func (k LearnedKind) String() string {
	return string(k)
}

func ParseLearnedKind(v string) (LearnedKind, bool) {
	switch k := LearnedKind(v); k {
	case LearnedKindAbout, LearnedKindStyle:
		return k, true
	}
	return "", false
}
