package toolfile

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"regexp"
	"regexp/syntax"
	"strings"
	"unicode/utf8"

	appfilesearch "github.com/jahrulnr/nusashell/application/filesearch"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// Bounds on one search.
const (
	searchDefaultResults = 100
	searchMaxResults     = 500
	searchFileMax        = 2 << 20 // larger files are data, not source
	searchLineMax        = 240     // runes of a matched line shown
	searchBatch          = 512     // files read per workspace scan
)

// FileSearchTool finds files by path and text by regular expression in
// the turn's workspace, or anywhere an absolute path points. The walk goes
// through the workspace repository, which leaves out what the tree's
// version control ignores, so build output, dependencies and other ignored
// trees never flood the answer.
type FileSearchTool struct {
	dir     string
	store   drepo.Workspace
	schema  valueobject.ToolSchema
	meaning FileMeaning
}

// FileMeaning is the application/filesearch seam meaning mode calls;
// nil answers every meaning query as off.
type FileMeaning interface {
	Meaning(ctx context.Context, root, query string, include func(path string) bool) (appfilesearch.Result, error)
}

// UseFileMeaning binds the meaning-search use case; without it the
// meaning parameter answers off.
func (tool *FileSearchTool) UseFileMeaning(m FileMeaning) { tool.meaning = m }

// NewFileSearchTool binds the tool's default root; a relative path
// resolves inside it and an absolute path anchors where it lives. A
// turn-scoped workspace dir overrides it per call.
func NewFileSearchTool(store drepo.Workspace, root string) (*FileSearchTool, error) {
	abs, err := checkDir(store, root)
	if err != nil {
		return nil, err
	}
	schema, err := valueobject.NewToolSchema(
		"search",
		"Search the workspace's files: text by regular expression (RE2 syntax), paths by glob, or both. With meaning set to true, pattern is a question or topic in natural language, and passages are matched by meaning. Meaning search needs the owner's consent for this folder and an embedding model. Leaves out what .gitignore ignores, .git, binary files and files over 2 MiB. Answers path:line: text for each matching line, or the matching paths when no pattern is given. Meaning results answer path:startLine-endLine with a score, then the passage.",
		json.RawMessage(`{"type":"object","properties":{"pattern":{"type":"string","description":"Regular expression to find in file contents (RE2). Omit to list the files the glob matches"},"glob":{"type":"string","description":"Only files whose path matches, e.g. *.go, src/**/*.ts. Without a slash it matches the file name"},"path":{"type":"string","description":"Folder or file to search, relative to the workspace root, an absolute path anywhere on disk, or ~/… for the owner's home (default: the workspace root)"},"ignore_case":{"type":"boolean","description":"Match letters in either case"},"meaning":{"type":"boolean","description":"Match passages by meaning instead of by regular expression. pattern is then a question or topic in natural language. Needs the folder's consent (Settings → Workspace) and an embedding model; otherwise the answer says why nothing was searched. Default false."},"max_results":{"type":"integer","description":"Most matches to return — default 100, at most 500"}}}`),
		true,
		enum.ToolPermissionAgent,
		valueobject.ReadOnly(),
	)
	if err != nil {
		return nil, err
	}
	return &FileSearchTool{dir: abs, store: store, schema: schema}, nil
}

func (tool *FileSearchTool) Schema() valueobject.ToolSchema { return tool.schema }

// searchInput is the search tool's argument object.
type searchInput struct {
	Pattern    string `json:"pattern"`
	Glob       string `json:"glob"`
	Path       string `json:"path"`
	IgnoreCase bool   `json:"ignore_case"`
	Meaning    bool   `json:"meaning"`
	MaxResults int    `json:"max_results"`
}

func (tool *FileSearchTool) Execute(ctx context.Context, call entity.ToolCall, _ service.ToolEmitter) (service.ToolResult, error) {
	if err := ctx.Err(); err != nil {
		return service.ToolResult{}, err
	}
	var input searchInput
	if err := json.Unmarshal([]byte(call.Input()), &input); err != nil {
		return service.ToolResult{}, fmt.Errorf("invalid search input: %w", err)
	}
	if input.Pattern == "" && input.Glob == "" {
		return service.ToolResult{}, errors.New("give a pattern, a glob, or both")
	}
	if input.Meaning && input.Pattern == "" {
		return service.ToolResult{}, errors.New("meaning search needs a pattern — the question or topic")
	}
	var re *regexp.Regexp
	if input.Pattern != "" && !input.Meaning {
		expr := input.Pattern
		if input.IgnoreCase {
			expr = "(?i)" + expr
		}
		var err error
		if re, err = regexp.Compile(expr); err != nil {
			return service.ToolResult{}, fmt.Errorf("pattern is not a valid RE2 expression: %w", err)
		}
	}
	var glob *regexp.Regexp
	if input.Glob != "" {
		glob = globRegexp(input.Glob)
	}
	limit := input.MaxResults
	if limit <= 0 {
		limit = searchDefaultResults
	}
	limit = min(limit, searchMaxResults)

	root, rel, session, err := placeOf(ctx, tool.store, tool.dir, cmp.Or(input.Path, "."))
	if err != nil {
		return service.ToolResult{}, err
	}
	defer session.Close()
	paths := tool.store.Paths()
	rel = paths.Clean(rel)
	// A path naming a file searches that file alone.
	info, err := session.Stat(rel)
	if err != nil {
		return service.ToolResult{}, fmt.Errorf("%q: %w", input.Path, err)
	}
	if input.Meaning {
		return tool.meaningSearch(ctx, root, rel, !info.IsDir(), glob, input)
	}

	var out []string
	matches, scanned, more := 0, 0, false
	scan := drepo.TextScan{MaxBytes: searchFileMax}
	if re != nil {
		scan.Literals, scan.FoldCase = requiredLiterals(re.String())
	}
	// grep searches the files gathered so far.
	grep := func() error {
		err := tool.store.Scan(ctx, root, scan, func(name string, data []byte) error {
			scanned++
			hits, full := grepText(paths.ToSlash(name), data, re, limit-matches)
			out = append(out, hits...)
			matches += len(hits)
			if full {
				more = true
				return fs.SkipAll
			}
			return nil
		})
		scan.Names = scan.Names[:0]
		return err
	}
	consider := func(name string) error {
		if glob != nil && !glob.MatchString(paths.ToSlash(name)) && !(!strings.Contains(input.Glob, "/") && glob.MatchString(path.Base(paths.ToSlash(name)))) {
			return nil
		}
		if re != nil {
			if scan.Names = append(scan.Names, name); len(scan.Names) < searchBatch {
				return nil
			}
			if err := grep(); err != nil || !more {
				return err
			}
			return fs.SkipAll
		}
		if matches == limit {
			more = true
			return fs.SkipAll
		}
		out = append(out, paths.ToSlash(name))
		matches++
		return nil
	}
	if !info.IsDir() {
		_ = consider(rel)
	} else if err := tool.store.Entries(ctx, paths.Join(root, rel), func(name string, isDir bool) error {
		if isDir {
			return nil
		}
		return consider(paths.Join(rel, name))
	}); err != nil && !errors.Is(err, fs.SkipAll) {
		return service.ToolResult{}, err
	}
	if len(scan.Names) > 0 && !more {
		if err := grep(); err != nil {
			return service.ToolResult{}, err
		}
	}

	if len(out) == 0 {
		return service.ToolResult{Text: "no matches"}, nil
	}
	var b strings.Builder
	for _, line := range out {
		b.WriteString(line)
		b.WriteByte('\n')
	}
	switch {
	case more && re != nil:
		fmt.Fprintf(&b, "[search: first %d matches; narrow the pattern, glob or path for the rest]", matches)
	case more:
		fmt.Fprintf(&b, "[search: first %d files; narrow the glob or path for the rest]", matches)
	case re != nil:
		fmt.Fprintf(&b, "[search: %d matches in %d files searched]", matches, scanned)
	default:
		fmt.Fprintf(&b, "[search: %d files]", matches)
	}
	return service.ToolResult{Text: b.String()}, nil
}

// meaningSearch runs the natural-language path: pattern is a question or
// topic, glob and path keep their meaning, and the answer is the
// meaning/indexing state lines followed by score-ranked passages. Chunk
// paths are indexed relative to the searched folder — the path itself for
// a directory, its parent for a file — and the include predicate maps them
// back to workspace-relative paths so glob filters exactly as the regex
// path's consider does.
func (tool *FileSearchTool) meaningSearch(ctx context.Context, root, rel string, isFile bool, glob *regexp.Regexp, input searchInput) (service.ToolResult, error) {
	paths := tool.store.Paths()
	indexRel := rel
	fileBase := ""
	if isFile {
		indexRel = paths.Dir(rel)
		fileBase = paths.Base(rel)
	}
	prefix := paths.ToSlash(indexRel)
	if prefix == "." {
		prefix = ""
	}
	include := func(p string) bool {
		if fileBase != "" && p != fileBase {
			return false
		}
		if glob == nil {
			return true
		}
		name := p
		if prefix != "" {
			name = prefix + "/" + p
		}
		return glob.MatchString(name) || (!strings.Contains(input.Glob, "/") && glob.MatchString(path.Base(name)))
	}

	res := appfilesearch.Result{State: "off"}
	if tool.meaning != nil {
		var err error
		if res, err = tool.meaning.Meaning(ctx, paths.Join(root, indexRel), input.Pattern, include); err != nil {
			return service.ToolResult{}, err
		}
	}

	var b strings.Builder
	fmt.Fprintf(&b, "meaning: %s\n", res.State)
	if res.Indexing != "" {
		fmt.Fprintf(&b, "indexing: %s\n", res.Indexing)
	}
	if len(res.Hits) == 0 {
		b.WriteString("no passages matched\n")
		return service.ToolResult{Text: b.String()}, nil
	}
	for i, h := range res.Hits {
		if i > 0 {
			b.WriteByte('\n')
		}
		name := h.Path
		if prefix != "" {
			name = prefix + "/" + name
		}
		fmt.Fprintf(&b, "%s:%d-%d  score %.2f\n%s\n", name, h.StartLine, h.EndLine, h.Score, h.Text)
	}
	return service.ToolResult{Text: b.String()}, nil
}

// requiredLiterals answers texts one of which every line expr matches must
// contain, so a remote machine can leave out files before they travel. nil
// means expr names no such text. fold asks for ASCII letters in either
// case.
func requiredLiterals(expr string) (literals []string, fold bool) {
	tree, err := syntax.Parse(expr, syntax.Perl)
	if err != nil {
		return nil, false
	}
	const most = 16
	shortest := func(list []string) int {
		n := len(list[0])
		for _, s := range list {
			n = min(n, len(s))
		}
		return n
	}
	var walk func(t *syntax.Regexp) []string
	walk = func(t *syntax.Regexp) []string {
		switch t.Op {
		case syntax.OpLiteral:
			text := string(t.Rune)
			if t.Flags&syntax.FoldCase != 0 {
				// Go also folds K and S with letters outside ASCII, which a
				// byte comparison does not; the longest run without them is
				// still required.
				best := ""
				for run := range strings.FieldsFuncSeq(text, func(r rune) bool {
					return r >= utf8.RuneSelf || strings.ContainsRune("kKsS", r)
				}) {
					if len(run) > len(best) {
						best = run
					}
				}
				text, fold = best, true
			}
			if text == "" || strings.ContainsAny(text, "\n\x00") {
				return nil
			}
			return []string{text}
		case syntax.OpCapture, syntax.OpPlus:
			return walk(t.Sub[0])
		case syntax.OpRepeat:
			if t.Min > 0 {
				return walk(t.Sub[0])
			}
		case syntax.OpConcat:
			var best []string
			for _, sub := range t.Sub {
				if list := walk(sub); list != nil && (best == nil || shortest(list) > shortest(best)) {
					best = list
				}
			}
			return best
		case syntax.OpAlternate:
			var all []string
			for _, sub := range t.Sub {
				list := walk(sub)
				if list == nil || len(all)+len(list) > most {
					return nil
				}
				all = append(all, list...)
			}
			return all
		}
		return nil
	}
	return walk(tree), fold
}

// grepText answers up to limit "path:line: text" hits for re in one file's
// bytes, and whether it stopped at the limit with more to find. Binary and
// non-UTF-8 data is not text to search.
func grepText(name string, data []byte, re *regexp.Regexp, limit int) ([]string, bool) {
	if bytes.IndexByte(data[:min(len(data), 8000)], 0) >= 0 || !utf8.Valid(data) {
		return nil, false
	}
	var hits []string
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64<<10), searchFileMax)
	for n := 1; sc.Scan(); n++ {
		line := sc.Text()
		if !re.MatchString(line) {
			continue
		}
		if len(hits) == limit {
			return hits, true
		}
		line = strings.TrimSpace(line)
		if utf8.RuneCountInString(line) > searchLineMax {
			line = string([]rune(line)[:searchLineMax]) + "…"
		}
		hits = append(hits, fmt.Sprintf("%s:%d: %s", name, n, line))
	}
	return hits, false
}

// globRegexp turns a glob into an anchored expression over slash paths:
// ** spans folders, * and ? stay within one, {a,b} picks one.
func globRegexp(glob string) *regexp.Regexp {
	var b strings.Builder
	b.WriteString("^")
	glob = filepath.ToSlash(strings.TrimPrefix(glob, "./")) // a Windows owner may write it with backslashes
	depth := 0                                              // inside {…}
	for i := 0; i < len(glob); i++ {
		switch c := glob[i]; c {
		case '*':
			if strings.HasPrefix(glob[i:], "**/") {
				b.WriteString("(?:.*/)?")
				i += 2
			} else if strings.HasPrefix(glob[i:], "**") {
				b.WriteString(".*")
				i++
			} else {
				b.WriteString("[^/]*")
			}
		case '?':
			b.WriteString("[^/]")
		case '{':
			depth++
			b.WriteString("(?:")
		case '}':
			if depth == 0 {
				b.WriteString(regexp.QuoteMeta("}"))
				continue
			}
			depth--
			b.WriteString(")")
		case ',':
			if depth == 0 {
				b.WriteString(",")
				continue
			}
			b.WriteString("|")
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	b.WriteString("$")
	re, err := regexp.Compile(b.String())
	if err != nil {
		return regexp.MustCompile("^" + regexp.QuoteMeta(glob) + "$")
	}
	return re
}
