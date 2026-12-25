package aggregate

import (
	"fmt"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// Rules a learned skill's supporting files must hold. They are the manifest's
// own invariants — where a file may live, how big the set may be, and that it
// is text — not rules about what the skill says; content review is the
// proposal rules' job.
const (
	SkillRuleFilePath     SkillRule = "file-path"
	SkillRuleFileSize     SkillRule = "file-size"
	SkillRuleFileText     SkillRule = "file-text"
	SkillRuleFileCount    SkillRule = "file-count"
	SkillRuleFileEvidence SkillRule = "file-evidence"
)

// Limits of a skill manifest's supporting files.
const (
	SkillFileMaxBytes  = 128 << 10
	SkillFilesMaxBytes = 256 << 10
	SkillFilesMaxCount = 64
)

// skillFileClasses are the only directory classes a supporting file may live
// under, relative to the skill directory.
var skillFileClasses = map[string]bool{
	"references": true,
	"templates":  true,
	"assets":     true,
	"scripts":    true,
}

// skillFilePathReason reports why one manifest path is not a confined
// relative file path, or "" when it is. The classes are the only roots, the
// path must be clean already (no "./", "..", doubled or trailing slashes),
// no component may be a dotfile, and nothing may be absolute or carry a NUL.
func skillFilePathReason(p string) string {
	switch {
	case p == "":
		return "the path is empty"
	case strings.ContainsRune(p, 0):
		return "the path carries a NUL byte"
	case strings.HasPrefix(p, "/"):
		return "the path is absolute; it is relative to the skill directory"
	case path.Clean(p) != p:
		return "the path is not clean: no ./, .., doubled or trailing slashes"
	}
	parts := strings.Split(p, "/")
	if len(parts) < 2 {
		return "the path names a directory class or nothing; it must name a file inside references/, templates/, assets/, or scripts/"
	}
	if !skillFileClasses[parts[0]] {
		return "the path is outside references/, templates/, assets/, and scripts/"
	}
	for _, part := range parts {
		if part == "" {
			return "the path has an empty component"
		}
		if strings.HasPrefix(part, ".") {
			return "the path has a dotfile component"
		}
	}
	return ""
}

// CheckSkillFiles returns every rule the manifest's supporting files break,
// so the writer and the proposal see all of them at once. It checks shape and
// budget only — path confinement, per-file and total size, file count, valid
// UTF-8 without NUL — never what a file says.
func CheckSkillFiles(files []valueobject.SkillFile) []SkillRuleViolation {
	var out []SkillRuleViolation
	add := func(rule SkillRule, format string, args ...any) {
		out = append(out, SkillRuleViolation{Rule: rule, Message: fmt.Sprintf(format, args...)})
	}
	if len(files) > SkillFilesMaxCount {
		add(SkillRuleFileCount, "the manifest carries %d supporting files; at most %d", len(files), SkillFilesMaxCount)
	}
	total := 0
	seen := map[string]bool{}
	for _, f := range files {
		if why := skillFilePathReason(f.Path); why != "" {
			add(SkillRuleFilePath, "%s: %s", f.Path, why)
		} else if seen[f.Path] {
			add(SkillRuleFilePath, "%s: two files claim the same path", f.Path)
		}
		seen[f.Path] = true
		if n := len(f.Content); n > SkillFileMaxBytes {
			add(SkillRuleFileSize, "%s is %d bytes; at most %d per file", f.Path, n, SkillFileMaxBytes)
		}
		total += len(f.Content)
		if !utf8.ValidString(f.Content) || strings.ContainsRune(f.Content, 0) {
			add(SkillRuleFileText, "%s is not UTF-8 text without NUL bytes", f.Path)
		}
	}
	if total > SkillFilesMaxBytes {
		add(SkillRuleFileSize, "the supporting files total %d bytes; at most %d", total, SkillFilesMaxBytes)
	}
	return out
}

// SkillFilesRequiringEvidence lists the manifest files a change must cite:
// every file the previous manifest does not hold with identical content —
// introduced or rewritten. A file carried over unchanged keeps the evidence
// its own change recorded, so previous nil (a create) cites all of them.
func SkillFilesRequiringEvidence(files []valueobject.SkillFile, previous map[string]string) []valueobject.SkillFile {
	var out []valueobject.SkillFile
	for _, f := range files {
		old, ok := previous[f.Path]
		if !ok || old != f.Content {
			out = append(out, f)
		}
	}
	return out
}

// skillSourceTools are the calls that read a source — the only call
// evidence a reference, template, or asset file may rest on.
var skillSourceTools = map[string]bool{
	"web_fetch":  true,
	"web_search": true,
	"read_file":  true,
}

// CheckSkillFileEvidence returns every rule the files' evidence breaks. A
// file the change introduces or rewrites must carry a citation, and the
// citation's kind must fit its class: scripts/ rests on a call that ran —
// the executed call is the only proof a script works — while references/,
// templates/, and assets/ rest on the owner's words or a cited source: a
// call citation there must name a web_fetch, web_search, or read_file call,
// never raw tool output. Whether the citation proves anything is the
// validator's question; this check is the shape every producer answers to.
func CheckSkillFileEvidence(files []valueobject.SkillFile, previous map[string]string) []SkillRuleViolation {
	var out []SkillRuleViolation
	for _, f := range SkillFilesRequiringEvidence(files, previous) {
		ev := f.Evidence
		if ev == nil {
			out = append(out, SkillRuleViolation{Rule: SkillRuleFileEvidence, Message: fmt.Sprintf("%s carries no evidence: a supporting file a change writes cites what it rests on", f.Path)})
			continue
		}
		kind, ok := enum.ParseSkillEvidenceKind(ev.Kind)
		if !ok {
			out = append(out, SkillRuleViolation{Rule: SkillRuleFileEvidence, Message: fmt.Sprintf("%s cites evidence kind %q, which is not quote, rewrite, repeat, or call", f.Path, ev.Kind)})
			continue
		}
		switch {
		case strings.HasPrefix(f.Path, "scripts/") && kind != enum.SkillEvidenceCall:
			out = append(out, SkillRuleViolation{Rule: SkillRuleFileEvidence, Message: fmt.Sprintf("%s is a script and cites %s evidence; a script rests on the call that ran it — cite the executed call", f.Path, kind)})
		case !strings.HasPrefix(f.Path, "scripts/") && kind == enum.SkillEvidenceCall && !skillSourceTools[ev.Tool]:
			out = append(out, SkillRuleViolation{Rule: SkillRuleFileEvidence, Message: fmt.Sprintf("%s cites a %q call; reference, template, and asset files rest on the owner's words or on the web_fetch, web_search, or read_file call that sourced them", f.Path, ev.Tool)})
		}
	}
	return out
}
