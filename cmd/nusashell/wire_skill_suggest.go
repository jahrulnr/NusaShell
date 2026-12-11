package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"

	appjob "github.com/jahrulnr/nusashell/application/job"
	appskill "github.com/jahrulnr/nusashell/application/skill"
	httpskill "github.com/jahrulnr/nusashell/infrastructure/delivery/http/skill"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	reposkill "github.com/jahrulnr/nusashell/infrastructure/repository/skill"
)

// learnedSkillRoot is the nusashell root, a sibling of builtin-skills.
// The catalog reads it in every mode; off and observe do not create it at
// boot, so a missing root is simply empty. Every mode sweeps write temps a
// crash left behind when the directory already exists — accepts are possible
// in every mode — while only suggest creates the directory at boot. An
// accepted proposal creates it only when its write needs it.
func learnedSkillRoot(mode, storageDir string) (string, error) {
	root := filepath.Join(storageDir, "skills")
	if mode == "suggest" {
		if err := os.MkdirAll(root, 0o755); err != nil {
			return "", err
		}
	}
	if err := reposkill.SweepTemps(root); err != nil {
		return "", err
	}
	return root, nil
}

// learnedWriter is the write port an accept or delete goes through. Pending
// proposals stay decidable in every mode, so a catalog that cannot write
// refuses compose before the database opens, whatever the loop mode is.
func learnedWriter(catalog drepo.Skills) (drepo.SkillWriter, error) {
	writer, ok := catalog.(drepo.SkillWriter)
	if !ok {
		return nil, errors.New("the skill catalog cannot write learned skills, so an accept or delete would have no writer")
	}
	return writer, nil
}

// skillSurface wires the Skills admin surface in every mode. Mode gates
// only the finished-turn loop: suggest additionally records owner rewrites
// and runs one candidate pass per finished turn. Observe keeps the hook
// wireSkillObserve registers; this function does not add one.
type skillSurface struct {
	Page  httpskill.Deps
	Hook  func(convID, kind string, origin valueobject.TurnOrigin, external bool, err error, fact valueobject.TurnFact)
	Edits appjob.EditEvidence
}

func (e *engine) skillSurface(mode, fallback string) skillSurface {
	if e == nil {
		return skillSurface{}
	}
	places := appskill.FolderSources{Conversations: e.convs, Projects: e.projectRepo, Fallback: fallback}
	proposals := reposkill.NewProposals(e.db)
	ownership := reposkill.NewOwnership(e.db)
	decisions := reposkill.NewDecisions(e.db)
	deletions := reposkill.NewDeletions(e.db, e.skillWriter)
	// One figure for the pass and for an accept. Pending proposals stay
	// decidable in every mode, so the budget is read at compose whatever the
	// loop mode is.
	budget := e.skillBudget
	surface := skillSurface{Page: httpskill.Deps{
		Catalog:   e.skills,
		Ownership: ownership,
		Proposals: proposals,
		Decisions: decisions,
		Deletions: deletions,
		Writer:    e.skillWriter,
		Folders:   places,
		Budget:    budget,
		Log:       e.logger,
		Review:    reposkill.NewReviewStates(e.db),
		Rooms:     e.convs,
	}}
	if mode != "suggest" {
		return surface
	}
	// Suggest mode's finished-turn loop is the review pass: it counts each
	// room's tool iterations since the scope's last pass and, at cadence,
	// launches the review room's bounded turn. The one-shot candidate pass
	// it replaced is unwired — the review agent is the learner now.
	review := e.skillReview(fallback)
	pass := &skillPass{run: func(convID, kind string, origin valueobject.TurnOrigin) {
		appskill.ReviewTrigger(context.Background(), review, convID, origin)
	}}
	surface.Hook = pass.hook
	return surface
}

// skillPass serializes learned.pass per conversation. The lock lives here,
// not in the pass, so a test can watch the queue without a model call.
type skillPass struct {
	mu    sync.Mutex
	rooms map[string]*sync.Mutex
	run   func(convID, kind string, origin valueobject.TurnOrigin)
}

func (p *skillPass) lock(id string) *sync.Mutex {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.rooms == nil {
		p.rooms = map[string]*sync.Mutex{}
	}
	m := p.rooms[id]
	if m == nil {
		m = &sync.Mutex{}
		p.rooms[id] = m
	}
	return m
}

func (p *skillPass) hook(convID, kind string, origin valueobject.TurnOrigin, _ bool, err error, _ valueobject.TurnFact) {
	if p == nil || p.run == nil || err != nil || convID == "" {
		return
	}
	go p.one(convID, kind, origin)
}

func (p *skillPass) one(convID, kind string, origin valueobject.TurnOrigin) {
	// One pass is in flight per room. A second finish of this room waits.
	// Two rooms finishing together both run; that cross-room race is accepted.
	p.lock(convID).Lock()
	defer p.lock(convID).Unlock()
	p.run(convID, kind, origin)
}
