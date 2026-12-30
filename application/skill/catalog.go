package skill

import (
	"context"

	"github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

// LearnedInfo is the learned root as the Skills page reports it: Dir is the
// root's absolute path, Count the folders in it — hidden ones excluded,
// matching the folders a reset removes.
type LearnedInfo struct {
	Dir   string
	Count int
}

// learnedInfo reads the learned root's folder count through the port —
// storage I/O stays behind LearnedSkills, and the count is the same rule
// the reset reports.
func learnedInfo(ctx context.Context, learned repository.LearnedSkills) (LearnedInfo, error) {
	if learned == nil {
		return LearnedInfo{}, nil
	}
	info := LearnedInfo{Dir: learned.Dir()}
	count, err := learned.Count(ctx)
	info.Count = count
	return info, err
}
