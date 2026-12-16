package service

import (
	"sort"
	"strings"
)

// FileSearchWindow is the most recently indexed chunks one file meaning
// query scans under its root — the same bound ThreadSearchWindow gives
// thread history.
const FileSearchWindow = 10000

// FileChunk is one indexed passage of a workspace file: its text and the
// 1-based inclusive line span it covers.
type FileChunk struct {
	StartLine int
	EndLine   int
	Text      string
}

// FileChunks cuts file content into the passages meaning search embeds.
// Paragraphs are runs of lines separated by one or more blank lines; a
// paragraph shorter than 20 runes is dropped, and one longer than
// ThreadVectorRunes is cut into pieces of that size. Each chunk keeps the
// first and last line it touches.
func FileChunks(content string) []FileChunk {
	lines := strings.Split(content, "\n")
	var out []FileChunk
	for i := 0; i < len(lines); {
		if strings.TrimSpace(lines[i]) == "" {
			i++
			continue
		}
		start := i
		for i < len(lines) && strings.TrimSpace(lines[i]) != "" {
			i++
		}
		para := lines[start:i]
		text := strings.Join(para, "\n")
		r := []rune(text)
		if len(r) < 20 {
			continue
		}
		if len(r) <= ThreadVectorRunes {
			out = append(out, FileChunk{StartLine: start + 1, EndLine: i, Text: text})
			continue
		}
		// lineStart[k] is the rune offset in text where para line k begins;
		// a separator '\n' belongs to the line before it.
		lineStart := make([]int, len(para))
		off := 0
		for k, ln := range para {
			lineStart[k] = off
			off += len([]rune(ln)) + 1
		}
		lineAt := func(runeOff int) int {
			k := sort.Search(len(lineStart), func(j int) bool { return lineStart[j] > runeOff }) - 1
			if k < 0 {
				k = 0
			}
			return k
		}
		for a := 0; a < len(r); a += ThreadVectorRunes {
			b := min(a+ThreadVectorRunes, len(r))
			out = append(out, FileChunk{
				StartLine: start + lineAt(a) + 1,
				EndLine:   start + lineAt(b-1) + 1,
				Text:      string(r[a:b]),
			})
		}
	}
	return out
}

// FileMeaningHit is one chunk's similarity to a file meaning query: the
// cosine of the query vector and the chunk's stored vector, with the
// passage's location.
type FileMeaningHit struct {
	Path      string
	StartLine int
	EndLine   int
	Score     float64
}

// FileMeaningFilter applies the meaning contract to scored chunks: the
// cosine must reach ThreadMeaningMinScore, a path the caller's scope
// rejects is dropped (include nil admits every path), and the survivors
// come back strongest first, ties by path then line, capped at limit.
func FileMeaningFilter(hits []FileMeaningHit, include func(path string) bool, limit int) []FileMeaningHit {
	var out []FileMeaningHit
	for _, h := range hits {
		if h.Score < ThreadMeaningMinScore {
			continue
		}
		if include != nil && !include(h.Path) {
			continue
		}
		out = append(out, h)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		if out[i].Path != out[j].Path {
			return out[i].Path < out[j].Path
		}
		return out[i].StartLine < out[j].StartLine
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}
