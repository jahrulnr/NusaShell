package skill

import (
	"context"
	"sort"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func proposalDocument(p *aggregate.SkillProposal) repository.SkillDocument {
	return repository.SkillDocument{Name: p.Name(), Description: p.Description(), Body: p.Body(), Files: p.Files()}
}

// manifestFilesOf converts the path-keyed pre-image map the writer reads into
// the slice the manifest digest consumes, sorted by path.
func manifestFilesOf(files map[string]string) []valueobject.SkillFile {
	out := make([]valueobject.SkillFile, 0, len(files))
	for p, c := range files {
		out = append(out, valueobject.SkillFile{Path: p, Content: c})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// manifestFilesMap is manifestFilesOf's inverse, for the writer's file-map
// parameters.
func manifestFilesMap(files []valueobject.SkillFile) map[string]string {
	out := make(map[string]string, len(files))
	for _, f := range files {
		out[f.Path] = f.Content
	}
	return out
}

// contentRiskFields is every labeled text the content scan reads for one
// proposal: the skill's own fields plus each manifest file's path and
// content — a supporting file carries the same standing-instruction risk
// the body does.
func contentRiskFields(p *aggregate.SkillProposal) []aggregate.SkillContentField {
	fields := []aggregate.SkillContentField{
		{Label: "the name", Text: p.Name()},
		{Label: "the description", Text: p.Description()},
		{Label: "the body", Text: p.Body()},
		{Label: "the reason", Text: p.Reason()},
	}
	for _, f := range p.Files() {
		fields = append(fields,
			aggregate.SkillContentField{Label: "file " + f.Path, Text: f.Path},
			aggregate.SkillContentField{Label: "file " + f.Path + " content", Text: f.Content})
	}
	return fields
}

// recordedChangesScan bounds the applied-change history a sweep consults.
// A producing change older than the scan is simply not found, which removes
// nothing — the safe direction.
const recordedChangesScan = 500

// recordedSkillFiles is the supporting-file content the harness last recorded
// for each path of this skill: the newest accepted change's entry wins,
// because a reverted change's manifest describes a state that was undone. It
// is the only set a sweep may draw from, and the content it carries is what
// the sweep compares disk bytes against — a file the owner edited, or
// recreated at a path automation once used, no longer holds the recorded
// bytes and survives by construction.
func recordedSkillFiles(ctx context.Context, proposals repository.SkillProposals, name string) (map[string]string, error) {
	changes, err := proposals.Changes(ctx, recordedChangesScan)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, c := range changes {
		if c.Status() != enum.SkillProposalAccepted {
			continue
		}
		if c.Name() != name && c.TargetName() != name {
			continue
		}
		for _, f := range c.Files() {
			if _, seen := out[f.Path]; !seen {
				out[f.Path] = f.Content
			}
		}
	}
	return out, nil
}

// recordedSweep is the content-checked removal set for a manifest write: of
// the pre-image's supporting files the new manifest does not name, only a
// path whose recorded bytes still sit on disk may go. previousFiles is the
// disk read the caller already holds; the writer re-checks the same content
// against fresh disk at sweep time, so an edit landing between the two reads
// still survives.
func recordedSweep(recorded map[string]string, previousFiles, nextFiles map[string]string) map[string]string {
	out := map[string]string{}
	for path, content := range previousFiles {
		if _, kept := nextFiles[path]; kept {
			continue
		}
		if rec, ok := recorded[path]; ok && rec == content {
			out[path] = rec
		}
	}
	return out
}

// carriedEvidencePrevious is the file-evidence pre-image a merge answers
// to: of the manifest the change writes, only a file whose bytes one of the
// touched skills already held at that same path is carried rather than
// authored, so it keeps the evidence its own change recorded and owes no new
// citation. manifests are the survivor's and every removed source's
// pre-images; a file matching none of them is simply absent from the map,
// which the evidence rules read as introduced — it must cite.
func carriedEvidencePrevious(files []valueobject.SkillFile, manifests ...map[string]string) map[string]string {
	out := map[string]string{}
	for _, f := range files {
		for _, m := range manifests {
			if old, ok := m[f.Path]; ok && old == f.Content {
				out[f.Path] = f.Content
				break
			}
		}
	}
	return out
}

// introducedSweep is the removal set for restoring a pre-image: the paths the
// change's own manifest names that the pre-image does not, each carrying the
// bytes the change recorded — removed only while disk still holds them, so an
// owner file that landed on an introduced path survives the restore.
func introducedSweep(files []valueobject.SkillFile, previousFiles map[string]string) map[string]string {
	out := map[string]string{}
	for _, f := range files {
		if _, kept := previousFiles[f.Path]; !kept {
			out[f.Path] = f.Content
		}
	}
	return out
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
