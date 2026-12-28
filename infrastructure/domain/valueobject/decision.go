package valueobject

import "github.com/jahrulnr/nusashell/infrastructure/domain/enum"

// DecisionMessage is one message of the trajectory a choice question's
// state carries: who said it and what it says.
type DecisionMessage struct {
	Role    enum.Role
	Content string
}

// ChoiceQuestion is one choice question asked of a decision model: the
// trajectory it judges, how to judge it, and the options it picks from.
type ChoiceQuestion struct {
	State        []DecisionMessage // the trajectory the question judges
	Instructions string
	Criteria     map[string]string // option key → what it means; at least two
}

// ChoiceAnswer is a decision model's pick. A decision model never answers
// free text: only an option key and how sure it is.
type ChoiceAnswer struct {
	Refused       bool               // the model declined to judge; Choice is ""
	Choice        string             // one of the question's Criteria keys
	Confidence    *float64           // the pick's confidence, nil when the model gave none
	Probabilities map[string]float64 // per option, nil when the model gave none
	Usage         Usage
	CostUSD       *float64 // what the provider charged, nil when unreported
	Model         string   // the model id that served the call
}
