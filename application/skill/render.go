package skill

import (
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

func proposalDocument(p *aggregate.SkillProposal) repository.SkillDocument {
	return repository.SkillDocument{Name: p.Name(), Description: p.Description(), Body: p.Body()}
}

// proposalExactFile is the whole file the change writes: the exact bytes a row
// of the retired edit lane kept, otherwise the writer's rendering of the
// admitted document. A stored exact file is never re-rendered.
func proposalExactFile(writer repository.SkillWriter, p *aggregate.SkillProposal) (file, digest, cause string, unreadable bool) {
	if writer == nil {
		return "", "", "the skill file cannot be rendered", true
	}
	if p.CurrentFile() != "" {
		return p.CurrentFile(), writer.DigestFile(p.CurrentFile()), "", false
	}
	return skillFile(writer, proposalDocument(p))
}

// skillFile is the whole file an apply would write. A renderer that fails, or
// that returns an empty file or no digest, is unreadable: the cause is set
// and the file is not returned.
func skillFile(writer repository.SkillWriter, doc repository.SkillDocument) (file, digest, cause string, unreadable bool) {
	if writer == nil {
		return "", "", "the skill file cannot be rendered", true
	}
	file, digest, err := writer.Render(doc)
	if err != nil {
		cause = strings.TrimSpace(err.Error())
		if cause == "" {
			cause = "the skill file cannot be rendered"
		}
		return "", "", cause, true
	}
	if strings.TrimSpace(file) == "" {
		return "", "", "the renderer produced an empty file", true
	}
	if digest == "" {
		return "", "", "the renderer produced no digest", true
	}
	return file, digest, "", false
}
