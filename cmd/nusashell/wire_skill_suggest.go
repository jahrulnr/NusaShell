package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"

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

// skillSurface wires the Skills admin surface and the finished-turn review
// hook in every mode. The hook is always registered: the live mode read
// inside ReviewTrigger is the gate, so suggest switched on after boot starts
// counting the next finished turn without a restart. The page's budget is
// read live for each response; skill_manage reads the same setting when each
// call runs.
type skillSurface struct {
	Page httpskill.Deps
	Hook func(convID, kind string, origin valueobject.TurnOrigin, external bool, err error, fact valueobject.TurnFact)
}

func (e *engine) skillSurface(fallback string) skillSurface {
	if e == nil {
		return skillSurface{}
	}
	places := appskill.FolderSources{Conversations: e.convs, Projects: e.projectRepo, Fallback: fallback}
	// The proposal, ownership, and decision stores are the compose-wide
	// singletons — the same rows skill_manage and boot recovery write.
	proposals := e.skillProposals
	ownership := e.skillOwnership
	decisions := e.skillDecisions
	// Pending proposals stay decidable in every mode, so the page and
	// skill_manage read the budget live whatever the loop mode is.
	surface := skillSurface{Page: httpskill.Deps{
		Catalog:   e.skills,
		Ownership: ownership,
		Proposals: proposals,
		Decisions: decisions,
		Deletions: e.skillDeletions,
		Resets:    e.skillResets,
		Writer:    e.skillWriter,
		Resources: e.skillResources,
		Folders:   places,
		Budget:    e.skillCatalogBudget,
		Log:       e.logger,
		Review:    reposkill.NewReviewStates(e.db),
		Rooms:     e.convs,
		Library:   e.skillLibrary,
		Build:     e.startSkillBuild,
		Submit:    e.submitSkillBuild,
	}}
	// The finished-turn loop is the review pass: it counts each room's tool
	// iterations since the scope's last pass and, at cadence, launches the
	// review room's bounded turn. ReviewTrigger's live mode read decides
	// whether a turn counts at all — this hook runs in every mode.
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
