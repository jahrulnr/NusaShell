package appgit

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// The commit-message prompt's budget follows the utility model's context
// window: the model sees the whole shape of the change — every staged file's
// line counts, the recent commits' style — and as much of the diffs as the
// window can carry, shared so no alphabetically-early file starves the rest.
const (
	// messageCommits is how many earlier commit messages the prompt carries.
	messageCommits = 8
	// messageCommitBody bounds one earlier commit's body, the ellipsis
	// included, in bytes.
	messageCommitBody = 600
	// unknownWindow is the token window assumed when the catalog does not
	// know the utility model's.
	unknownWindow = 64_000
	// outputReserve is tokens kept for the commit message the model writes.
	outputReserve = 4_000
	// bytesPerToken is the conservative byte cost of one token: code
	// tokenizes denser than prose.
	bytesPerToken = 3
	// maxDiffRead bounds the raw staged diff read even for a huge window.
	maxDiffRead = 16 << 20
	// commitsSectionCap bounds the Recent commits section on its own; the
	// budget can tighten it further.
	commitsSectionCap = 6 << 10
	// excerptMinShare is the smallest per-file share water-filling will
	// hand out; below it the remaining files get no excerpt at all.
	excerptMinShare = 512
	// closingNotes bounds the two notes that can follow the excerpts, so the
	// excerpt budget can reserve their room up front.
	closingNotes = 256
)

// messageBudget is how many bytes of user message fit the utility model:
// the window minus the answer's reserve, a 5% margin for estimation error,
// and the system prompt — floored so a tiny or unknown window still gets a
// usable prompt.
func messageBudget(window, maxOutput, systemBytes int) int {
	w := window
	if w <= 0 {
		w = unknownWindow
	}
	out := outputReserve
	if maxOutput > 0 && maxOutput < out {
		out = maxOutput
	}
	tokens := w - out - w/20
	return max(tokens*bytesPerToken-systemBytes, 8<<10)
}

// messageInput builds the user message the commit-message prompt expects:
// Branch, Recent commits, Staged files, Staged diff — in that order. stats
// is the index's per-file line count, diff the staged diff cut at readLimit
// (diffCut says it was longer), commits the recent messages newest first,
// and budget the bytes messageBudget allowed — the sections share it:
// commits and the file list take small slices, the diff excerpts the rest.
func messageInput(branch string, commits []dservice.GitCommitText, stats []dservice.GitStat, diff string, diffCut bool, budget, readLimit int) string {
	commitsCap := min(commitsSectionCap, budget/20)
	filesCap := budget / 10

	var b strings.Builder
	b.WriteString("Branch: " + branch + "\n\n")
	if len(commits) == 0 {
		b.WriteString("Recent commits: none\n\n")
	} else {
		b.WriteString("Recent commits:\n" + commitsText(commits, commitsCap) + "\n")
	}
	if len(stats) == 0 {
		b.WriteString("Staged files: none\n\n")
	} else {
		b.WriteString("Staged files:\n" + filesText(stats, filesCap) + "\n")
	}
	b.WriteString("Staged diff:\n")
	diffRoom := budget - b.Len() - closingNotes
	b.WriteString(diffText(stats, diff, diffCut, max(diffRoom, 0), readLimit))
	return b.String()
}

// commitsText renders the recent commits for the prompt: "- subject" with
// the body indented two spaces under it, blocks separated by a blank line,
// the whole section bounded by cap bytes.
func commitsText(commits []dservice.GitCommitText, cap int) string {
	var blocks []string
	used := 0
	for _, c := range commits {
		block := "- " + c.Subject
		if body := cutCommitBody(c.Body); body != "" {
			var b strings.Builder
			b.WriteString(block)
			for _, line := range strings.Split(body, "\n") {
				if line == "" {
					b.WriteString("\n")
				} else {
					b.WriteString("\n  " + line)
				}
			}
			block = b.String()
		}
		if used+len(block)+2 > cap && len(blocks) > 0 {
			break
		}
		blocks = append(blocks, block)
		used += len(block) + 2
	}
	return strings.Join(blocks, "\n\n") + "\n"
}

// cutCommitBody bounds one commit's body to messageCommitBody bytes,
// rune-safe, on a line boundary when the window holds one, ending with an
// ellipsis when it had to cut.
func cutCommitBody(body string) string {
	body = strings.TrimSpace(body)
	if len(body) <= messageCommitBody {
		return body
	}
	window := body[:messageCommitBody-len("…")]
	for len(window) > 0 && !utf8.RuneStart(window[len(window)-1]) {
		window = window[:len(window)-1]
	}
	if i := strings.LastIndexByte(window, '\n'); i >= 0 {
		window = window[:i]
	}
	return strings.TrimRight(window, " \t\r\n") + "…"
}

// filesText renders the Staged files list, biggest change first: "+A -D
// path" per file, "binary path" when git cannot count lines, bounded by cap
// bytes — what does not fit folds into a counted tail.
func filesText(stats []dservice.GitStat, cap int) string {
	sorted := sortedStats(stats)
	var b strings.Builder
	used, shown := 0, 0
	// The tail note is reserved so lines plus note stay within cap.
	for _, st := range sorted {
		var line string
		if st.Binary {
			line = "binary " + st.Path + "\n"
		} else {
			line = fmt.Sprintf("+%d -%d %s\n", st.Added, st.Deleted, st.Path)
		}
		if used+len(line) > cap-72 {
			break
		}
		b.WriteString(line)
		used += len(line)
		shown++
	}
	if shown < len(sorted) {
		var added, deleted int
		for _, st := range sorted[shown:] {
			added += st.Added
			deleted += st.Deleted
		}
		fmt.Fprintf(&b, "… and %d more files (+%d -%d lines)\n", len(sorted)-shown, added, deleted)
	}
	return b.String()
}

// sortedStats orders the staged files by the size of their change, largest
// first; ties keep git's own (path) order.
func sortedStats(stats []dservice.GitStat) []dservice.GitStat {
	sorted := slices.Clone(stats)
	slices.SortStableFunc(sorted, func(a, b dservice.GitStat) int {
		return (b.Added + b.Deleted) - (a.Added + a.Deleted)
	})
	return sorted
}

// diffText cuts the staged diff into per-file excerpts shown in the Staged
// files order (largest change first) while the budget is shared fairly:
// when every excerpt fits they go in whole; otherwise the files are dealt
// shares smallest-first, so a small file is never cut while a huge one takes
// more than its share. Files whose diffs are noise — lockfiles, vendored
// trees, minified assets, binaries — get no excerpt but stay in the file
// list. What the budget cannot reach, and a raw diff that hit readLimit,
// close with a note.
func diffText(stats []dservice.GitStat, diff string, diffCut bool, budget, readLimit int) string {
	if diff == "" || budget <= 0 {
		return ""
	}
	chunks := diffChunks(diff)
	sorted := sortedStats(stats)

	// eligible lists the files whose chunks may be excerpted, in presentation
	// order; sizes holds their chunk lengths for the allocation pass.
	var eligible []dservice.GitStat
	var sizes []int
	total := 0
	for _, st := range sorted {
		chunk, ok := chunks[st.Path]
		if !ok || !excerptable(st, chunk) {
			continue
		}
		eligible = append(eligible, st)
		sizes = append(sizes, len(chunk))
		total += len(chunk)
	}
	if len(eligible) == 0 {
		return ""
	}

	takes := map[string]int{}
	if total <= budget {
		// Everything fits: every excerpt goes in whole.
		for i, st := range eligible {
			takes[st.Path] = sizes[i]
		}
	} else {
		// Water-filling: deal the budget to the smallest chunks first, so
		// files smaller than their share go in whole and only the large ones
		// are cut — to an equal share, never more.
		idx := make([]int, len(eligible))
		for i := range idx {
			idx[i] = i
		}
		slices.SortStableFunc(idx, func(a, b int) int { return sizes[a] - sizes[b] })
		remaining, left := budget, len(idx)
		for _, i := range idx {
			share := remaining / left
			if share < excerptMinShare {
				break
			}
			take := min(sizes[i], share)
			takes[eligible[i].Path] = take
			remaining -= take
			left--
		}
	}

	var b strings.Builder
	for _, st := range sorted {
		chunk, ok := chunks[st.Path]
		if !ok || !excerptable(st, chunk) {
			continue
		}
		take, shown := takes[st.Path]
		if !shown {
			continue
		}
		b.WriteString(cutChunk(chunk, take))
	}
	if shown := len(takes); shown < len(eligible) {
		fmt.Fprintf(&b, "[the diff of %d more files is not shown — see Staged files]\n", len(eligible)-shown)
	}
	if diffCut {
		fmt.Fprintf(&b, "[the staged diff is larger than %s; files past that point are not shown]\n", sizeLabel(readLimit))
	}
	return b.String()
}

// sizeLabel renders a byte count the way the cut note names it.
func sizeLabel(n int) string {
	const mib = 1 << 20
	if n >= mib && n%mib == 0 {
		return fmt.Sprintf("%d MiB", n/mib)
	}
	return fmt.Sprintf("%.1f MiB", float64(n)/mib)
}

// excerptable reports whether a file's diff chunk is worth showing: not a
// noise path, not a binary either side recognized.
func excerptable(st dservice.GitStat, chunk string) bool {
	if st.Binary || noisePath(st.Path) {
		return false
	}
	head := chunk
	if len(head) > 512 {
		head = head[:512]
	}
	return !strings.Contains(head, "Binary files ") && !strings.Contains(head, "GIT binary patch")
}

// noisePath names the paths whose diffs teach the model nothing about the
// change's shape: dependency lockfiles, vendored trees, and minified assets.
func noisePath(p string) bool {
	base := p
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		base = p[i+1:]
	}
	switch base {
	case "go.sum", "package-lock.json", "yarn.lock", "pnpm-lock.yaml", "Cargo.lock", "composer.lock":
		return true
	}
	if strings.HasSuffix(base, ".min.js") || strings.HasSuffix(base, ".min.css") {
		return true
	}
	for seg := range strings.SplitSeq(p, "/") {
		if seg == "vendor" || seg == "node_modules" {
			return true
		}
	}
	return false
}

// cutChunk keeps the head of one file's diff chunk within take bytes, on a
// line boundary when the window holds one, trailed by a counted note when it
// had to cut.
func cutChunk(chunk string, take int) string {
	if len(chunk) <= take {
		if !strings.HasSuffix(chunk, "\n") {
			return chunk + "\n"
		}
		return chunk
	}
	// The note is reserved up front so the excerpt plus its note stays within
	// take; a take too small for the note degrades to a plain rune-safe cut.
	window := take - 48
	if window < 1 {
		window = take
	}
	cut := strings.LastIndexByte(chunk[:min(window, len(chunk))], '\n')
	if cut >= 0 {
		cut++
	} else {
		cut = min(window, len(chunk))
		for cut > 0 && !utf8.RuneStart(chunk[cut]) {
			cut--
		}
	}
	part := chunk[:cut]
	if window == take {
		return part
	}
	return part + fmt.Sprintf("[… %d more lines in this file]\n", countLines(chunk[cut:]))
}

// countLines counts the lines of s: newline-terminated ones plus a trailing
// partial line.
func countLines(s string) int {
	if s == "" {
		return 0
	}
	n := strings.Count(s, "\n")
	if !strings.HasSuffix(s, "\n") {
		n++
	}
	return n
}

// diffChunks splits a staged diff into one chunk per file, keyed by the
// path the "diff --git" header names. With --no-renames both sides of the
// header spell the same path, so either one identifies the chunk.
func diffChunks(diff string) map[string]string {
	chunks := map[string]string{}
	var cur strings.Builder
	curPath := ""
	flush := func() {
		if cur.Len() > 0 {
			chunks[curPath] = cur.String()
			cur.Reset()
		}
	}
	for _, line := range strings.SplitAfter(diff, "\n") {
		if strings.HasPrefix(line, "diff --git ") {
			flush()
			curPath = diffPath(line)
		}
		cur.WriteString(line)
	}
	flush()
	return chunks
}

// diffPath reads the path out of a "diff --git a/P b/P" header. Paths with
// spaces arrive unquoted, so the a and b sides are matched by their shared
// suffix; paths with control bytes or quotes arrive C-quoted.
func diffPath(line string) string {
	rest := strings.TrimPrefix(line, "diff --git ")
	rest = strings.TrimSuffix(rest, "\n")
	if strings.HasPrefix(rest, "\"") {
		if _, b, ok := quotedPair(rest); ok {
			return diffSide(b)
		}
		return ""
	}
	// Unquoted: rest is "a/P b/P". P is what makes both sides equal.
	if !strings.HasPrefix(rest, "a/") {
		return ""
	}
	body := rest[2:]
	for off := 0; ; {
		i := strings.Index(body[off:], " b/")
		if i < 0 {
			return ""
		}
		i += off
		p := body[:i]
		if body[i+3:] == p {
			return p
		}
		off = i + 1
	}
}

// quotedPair splits a '"a/P" "b/P"' header into its two C-quoted tokens.
func quotedPair(s string) (a, b string, ok bool) {
	tok, rest := quotedToken(s)
	if tok == "" {
		return "", "", false
	}
	tok2, _ := quotedToken(strings.TrimLeft(rest, " "))
	if tok2 == "" {
		return "", "", false
	}
	return unquotePath(tok), unquotePath(tok2), true
}

// quotedToken reads one "..."-quoted token, honoring backslash escapes.
func quotedToken(s string) (tok, rest string) {
	if !strings.HasPrefix(s, "\"") {
		return "", s
	}
	for i := 1; i < len(s); i++ {
		if s[i] == '\\' {
			i++
			continue
		}
		if s[i] == '"' {
			return s[:i+1], s[i+1:]
		}
	}
	return "", s
}

// unquotePath decodes git's C-style quoting: the standard escapes plus
// three-digit octal for raw bytes, which keeps non-UTF-8 paths byte-equal
// to what numstat -z reports.
func unquotePath(s string) string {
	if len(s) < 2 || s[0] != '"' || s[len(s)-1] != '"' {
		return s
	}
	s = s[1 : len(s)-1]
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 >= len(s) {
			b.WriteByte(s[i])
			continue
		}
		i++
		switch s[i] {
		case 'a':
			b.WriteByte('\a')
		case 'b':
			b.WriteByte('\b')
		case 'f':
			b.WriteByte('\f')
		case 'n':
			b.WriteByte('\n')
		case 'r':
			b.WriteByte('\r')
		case 't':
			b.WriteByte('\t')
		case 'v':
			b.WriteByte('\v')
		case '\\', '"':
			b.WriteByte(s[i])
		default:
			if s[i] >= '0' && s[i] <= '7' {
				v := int(s[i] - '0')
				for j := 0; j < 2 && i+1 < len(s) && s[i+1] >= '0' && s[i+1] <= '7'; j++ {
					i++
					v = v*8 + int(s[i]-'0')
				}
				b.WriteByte(byte(v))
			} else {
				b.WriteByte(s[i])
			}
		}
	}
	return b.String()
}

// diffSide strips the "a/" or "b/" prefix a diff header puts on a path.
func diffSide(tok string) string {
	return strings.TrimPrefix(unquotePath(tok), "b/")
}
