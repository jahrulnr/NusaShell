package enum

// BindingStatus is the server's verdict on a room's stored binding. The
// stored ids themselves never change; this word says whether they still
// resolve. It is a closed wire vocabulary shared by room projections.
type BindingStatus string

const (
	BindingOK              BindingStatus = "ok"
	BindingMissingProvider BindingStatus = "missing_provider"
	BindingMissingModel    BindingStatus = "missing_model"
	BindingMissingAgent    BindingStatus = "missing_agent"
)

func (s BindingStatus) String() string { return string(s) }

func ParseBindingStatus(v string) (BindingStatus, bool) {
	switch s := BindingStatus(v); s {
	case BindingOK, BindingMissingProvider, BindingMissingModel, BindingMissingAgent:
		return s, true
	}
	return "", false
}
