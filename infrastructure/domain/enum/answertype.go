package enum

// AnswerType is the shape a question elicitation's answer takes: the owner
// picks one offered option, picks several, or writes free text — with a
// custom answer allowed alongside the picks where the question says so.
type AnswerType string

const (
	// AnswerTypeSingleSelect accepts exactly one selected option, or one
	// custom answer when the question allows it — never both.
	AnswerTypeSingleSelect AnswerType = "single_select"
	// AnswerTypeMultiSelect accepts one or more selected options, with an
	// optional custom answer alongside when allowed.
	AnswerTypeMultiSelect AnswerType = "multi_select"
	// AnswerTypeFreeText accepts a custom answer only; no options are
	// offered.
	AnswerTypeFreeText AnswerType = "free_text"
)

func (t AnswerType) String() string {
	return string(t)
}

func ParseAnswerType(v string) (AnswerType, bool) {
	switch t := AnswerType(v); t {
	case AnswerTypeSingleSelect, AnswerTypeMultiSelect, AnswerTypeFreeText:
		return t, true
	}
	return "", false
}
