package main

import (
	"os"
	"path/filepath"

	httpskill "github.com/jahrulnr/nusashell/infrastructure/delivery/http/skill"
)

// learnedSkillRoot is the learned skill root — <storage.dir>/skills —
// created at start so the agents' own file tools always find it. The
// catalog reads it as an ordinary skill root; reposkill.Local's
// constructor sweeps the debris an interrupted delete or reset left.
func learnedSkillRoot(storageDir string) (string, error) {
	root := filepath.Join(storageDir, "skills")
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", err
	}
	return root, nil
}

// skillSurface wires the Skills admin surface: the joined catalog the
// page lists, one skill's preview, and the learned root's delete and
// whole-library reset.
func (e *engine) skillSurface() httpskill.Deps {
	if e == nil {
		return httpskill.Deps{}
	}
	return httpskill.Deps{
		Catalog:   e.skills,
		Learned:   e.skillLocal,
		Resources: e.skillResources,
		Log:       e.logger,
	}
}
