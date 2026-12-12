package skill

import (
	"sync"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
)

// ReviewPasses holds the evidence each running review pass rests on, keyed
// by the review room. The pass binds its source window's facts before its
// turn starts and releases them when it ends; skill_manage reads them, so a
// citation is proven against the work the brief showed — never against the
// review room's own catalog reads. A restart empties it: a resumed review
// turn then cites nothing, because the pass that owned the evidence is gone.
type ReviewPasses struct {
	mu    sync.Mutex
	facts map[string]Facts
}

func NewReviewPasses() *ReviewPasses { return &ReviewPasses{facts: map[string]Facts{}} }

func (p *ReviewPasses) bind(roomID string, f Facts) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.facts == nil {
		p.facts = map[string]Facts{}
	}
	p.facts[roomID] = f
}

func (p *ReviewPasses) release(roomID string) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.facts, roomID)
}

func (p *ReviewPasses) factsOf(roomID string) (Facts, bool) {
	if p == nil {
		return Facts{}, false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	f, ok := p.facts[roomID]
	return f, ok
}

// passFacts is what a review pass may cite: every owner line of the window
// and every model call in it — the same messages and predicates reviewDigest
// renders from.
func passFacts(since []entity.Message) Facts {
	var f Facts
	for _, m := range since {
		if m.Editable() {
			f.OwnerLines = append(f.OwnerLines, OwnerLine{Turn: m.ID(), At: m.CreatedAt(), Text: m.Content(), OpensTurn: !m.Steer()})
			continue
		}
		for _, tc := range m.ToolCalls() {
			if modelCall(tc) {
				f.Calls = append(f.Calls, tc)
			}
		}
	}
	return f
}
