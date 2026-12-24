// Package filesearch answers the file search tool's meaning mode: with the
// folder's consent on and an embedding model set, it keeps a chunk-vector
// index of the folder's text files current at query time and returns the
// passages closest by meaning. The index refresh is lazy — each query
// hashes the in-scope files, re-embeds only what changed, and drops rows
// for files the walk no longer sees.
package filesearch

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	applocalmodel "github.com/jahrulnr/nusashell/application/localmodel"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Bounds on one meaning query's index work — the same scope rules the
// file search tool applies, plus the contract's caps.
const (
	// indexFileCap is how many changed files one query embeds at most.
	indexFileCap = 500
	// queryBudget bounds the whole refresh-plus-query.
	queryBudget = 20 * time.Second
	// meaningHitLimit caps the passages one query returns.
	meaningHitLimit = 20
	// fileMax is the largest file indexed — larger files are data.
	fileMax = 2 << 20
	// embedBatch is how many chunks one embedding call carries.
	embedBatch = 32
)

// Service is the meaning-search use case behind the file tool's meaning
// parameter and the consent endpoints.
type Service struct {
	store    drepo.FileVectorStore
	files    drepo.Workspace
	tree     drepo.FileTree
	embed    dservice.Embedder
	projects projectLister
	log      *slog.Logger
}

// projectLister is the narrow project read the content declaration needs:
// which projects own a folder overlapping the searched root.
type projectLister interface {
	List(ctx context.Context) ([]aggregate.Project, error)
}

func New(store drepo.FileVectorStore, files drepo.Workspace, tree drepo.FileTree, embed dservice.Embedder, projects projectLister, log *slog.Logger) *Service {
	if log == nil {
		log = slog.Default()
	}
	return &Service{store: store, files: files, tree: tree, embed: embed, projects: projects, log: log}
}

// Result is one meaning query's answer: the state line the tool prints,
// whether indexing finished, and the ranked passages.
type Result struct {
	// State is on, off (no embedding model), unavailable (the embed
	// call failed), or no_consent (the folder's checkbox is off).
	State string
	// Indexing is complete or partial; empty when no index work ran.
	Indexing string
	Hits     []Hit
}

// Hit is one matching passage with its score.
type Hit struct {
	Path      string
	StartLine int
	EndLine   int
	Score     float64
	Text      string
}

// Consent reads the folder's meaning-search consent, returning the
// normalised path and whether it is on. A missing row is off.
func (s *Service) Consent(ctx context.Context, root string) (string, bool, error) {
	path, err := s.readableDir(root)
	if err != nil {
		return "", false, err
	}
	on, err := s.store.FileConsent(ctx, path)
	return path, on, err
}

// SetConsent writes the folder's consent and answers the stored shape.
func (s *Service) SetConsent(ctx context.Context, root string, enabled bool) (string, bool, error) {
	path, err := s.readableDir(root)
	if err != nil {
		return "", false, err
	}
	if err := s.store.SetFileConsent(ctx, path, enabled); err != nil {
		return "", false, err
	}
	return path, enabled, nil
}

// readableDir normalises root and proves it is a readable directory —
// the consent key is the normalised absolute path.
func (s *Service) readableDir(root string) (string, error) {
	if !filepath.IsAbs(root) {
		return "", apperror.New(400, "path must be absolute", nil)
	}
	dir := filepath.Clean(root)
	info, err := s.tree.Stat(dir)
	if err != nil || !info.IsDir() {
		return "", apperror.New(400, "path is not a readable directory", nil)
	}
	if _, err := s.tree.ReadDir(dir); err != nil {
		return "", apperror.New(400, "path is not a readable directory", nil)
	}
	return dir, nil
}

// Meaning runs one meaning query over root: consent first (off reads no
// files and embeds nothing), then the query embed (its model names the
// index), then the refresh, the windowed scan, and the passage reads.
// include, when non-nil, restricts which chunk paths may answer — the
// tool's glob and single-file scope.
func (s *Service) Meaning(ctx context.Context, root, query string, include func(path string) bool) (Result, error) {
	root = filepath.Clean(root)
	on, err := s.store.FileConsent(ctx, root)
	if err != nil {
		return Result{}, err
	}
	if !on {
		return Result{State: "no_consent"}, nil
	}
	// The query and every chunk embed below carry the folder's words;
	// projects whose folders overlap root declare their content so the
	// local-models-only gate can refuse a cloud embedder for them. The
	// room's own project rides the context already.
	ctx, err = s.declareContent(ctx, root)
	if err != nil {
		return Result{State: "unavailable"}, nil
	}
	qvecs, model, err := s.embed.Embed(ctx, []string{query}, dservice.EmbedQuery)
	if err != nil {
		if !errors.Is(err, applocalmodel.ErrRefused) {
			s.log.Warn("filesearch: could not embed the query", "err", err)
		}
		return Result{State: "unavailable"}, nil
	}
	if model == "" || len(qvecs) != 1 {
		return Result{State: "off"}, nil
	}

	qctx, cancel := context.WithTimeout(ctx, queryBudget)
	defer cancel()
	session, err := s.files.Open(qctx, root)
	if err != nil {
		return Result{}, err
	}
	defer session.Close()

	indexing, err := s.refresh(qctx, session, root, model)
	if err != nil {
		return Result{}, err
	}
	rows, err := s.store.FileChunkVectors(qctx, root, model, dservice.FileSearchWindow)
	if err != nil {
		return Result{}, err
	}
	scored := make([]dservice.FileMeaningHit, 0, len(rows))
	for _, r := range rows {
		scored = append(scored, dservice.FileMeaningHit{
			Path: r.Path, StartLine: r.StartLine, EndLine: r.EndLine,
			Score: dservice.Cosine(qvecs[0], r.Vector),
		})
	}
	kept := dservice.FileMeaningFilter(scored, include, meaningHitLimit)

	res := Result{State: "on", Indexing: indexing, Hits: make([]Hit, 0, len(kept))}
	for _, h := range kept {
		text, ok := s.passage(session, h.Path, h.StartLine, h.EndLine)
		if !ok {
			continue
		}
		res.Hits = append(res.Hits, Hit{Path: h.Path, StartLine: h.StartLine, EndLine: h.EndLine, Score: h.Score, Text: text})
	}
	return res, nil
}

// walkedFile is one in-scope file the refresh may re-embed.
type walkedFile struct {
	name  string // session-relative, OS separators
	slash string // slash-separated, the stored chunk path
	hash  string
}

// pendingFile accumulates one changed file's chunk embeddings; its rows
// are written only once every chunk has a vector, so a file is never
// half-indexed.
type pendingFile struct {
	path, hash string
	total      int
	done       int
	rows       []drepo.FileChunkVector
}

type embedItem struct {
	file       *pendingFile
	start, end int
	text       string
}

// refresh walks root's in-scope files, re-embeds the changed ones, and
// deletes rows for files the walk no longer sees. It answers "complete"
// or "partial" — partial when the file cap or the query budget stopped
// the work early.
func (s *Service) refresh(ctx context.Context, session drepo.WorkspaceSession, root, model string) (string, error) {
	var files []walkedFile
	keep := map[string]bool{}
	if err := s.files.Entries(ctx, root, func(rel string, isDir bool) error {
		if isDir {
			return nil
		}
		data, ok := s.readText(session, rel)
		if !ok {
			return nil
		}
		slash := filepath.ToSlash(rel)
		keep[slash] = true
		sum := sha256.Sum256(data)
		files = append(files, walkedFile{name: rel, slash: slash, hash: hex.EncodeToString(sum[:])})
		return nil
	}); err != nil {
		return "", err
	}

	marks, err := s.store.FileChunkMarks(ctx, root)
	if err != nil {
		return "", err
	}
	var changed []walkedFile
	for _, f := range files {
		pairs := marks[f.slash]
		if !(len(pairs) == 1 && pairs[0].FileHash == f.hash && pairs[0].Model == model) {
			changed = append(changed, f)
		}
	}

	// Changed files lose their old rows up front: a file whose embed is
	// cut short is simply absent from the index, and the next query's
	// marks comparison re-embeds it.
	changedPaths := make([]string, len(changed))
	for i, f := range changed {
		changedPaths[i] = f.slash
	}
	if err := s.store.DeleteFileChunks(ctx, root, changedPaths); err != nil {
		return "", err
	}
	if err := s.store.DeleteMissingFileChunks(ctx, root, keep); err != nil {
		s.log.Warn("filesearch: could not delete stale chunk rows", "root", root, "err", err)
	}

	if s.embedChanged(ctx, session, root, changed) {
		return "partial", nil
	}
	return "complete", nil
}

// embedChanged embeds changed files' chunks in batches of embedBatch and
// puts each file's rows once all its chunks are embedded. It answers
// whether a cap — the file limit or the query budget — stopped the work.
func (s *Service) embedChanged(ctx context.Context, session drepo.WorkspaceSession, root string, changed []walkedFile) bool {
	var order []*pendingFile
	var queue []embedItem
	embedded := 0
	partial := false

	flush := func() {
		for len(queue) >= embedBatch {
			batch := queue[:embedBatch]
			queue = queue[embedBatch:]
			s.embedBatch(ctx, root, batch)
		}
	}
	finish := func() {
		for len(queue) > 0 {
			n := min(len(queue), embedBatch)
			batch := queue[:n]
			queue = queue[n:]
			s.embedBatch(ctx, root, batch)
		}
		for _, pf := range order {
			if pf.done == pf.total && len(pf.rows) > 0 {
				if err := s.store.PutFileChunks(ctx, pf.rows); err != nil {
					s.log.Warn("filesearch: could not store chunk vectors", "root", root, "err", err)
				}
			}
		}
	}

	for _, f := range changed {
		if embedded >= indexFileCap || ctx.Err() != nil {
			partial = true
			break
		}
		data, ok := s.readText(session, f.name)
		if !ok {
			continue
		}
		chunks := dservice.FileChunks(string(data))
		if len(chunks) == 0 {
			continue // no indexable passage: its old rows are already gone
		}
		embedded++
		pf := &pendingFile{path: f.slash, hash: f.hash, total: len(chunks)}
		order = append(order, pf)
		for _, c := range chunks {
			queue = append(queue, embedItem{file: pf, start: c.StartLine, end: c.EndLine, text: c.Text})
		}
		flush()
	}
	finish()
	if ctx.Err() != nil {
		partial = true
	}
	return partial
}

// embedBatch embeds one batch of chunk texts and folds the vectors into
// each file's pending rows.
func (s *Service) embedBatch(ctx context.Context, root string, batch []embedItem) {
	texts := make([]string, len(batch))
	for i, it := range batch {
		texts[i] = it.text
	}
	vecs, model, err := s.embed.Embed(ctx, texts, dservice.EmbedDocument)
	if err != nil {
		if !errors.Is(err, applocalmodel.ErrRefused) {
			s.log.Warn("filesearch: could not embed chunks", "err", err)
		}
		return
	}
	if model == "" {
		return
	}
	for i, it := range batch {
		if i >= len(vecs) {
			break
		}
		it.file.rows = append(it.file.rows, drepo.FileChunkVector{
			Root: root, Path: it.file.path, StartLine: it.start, EndLine: it.end,
			FileHash: it.file.hash, Model: model, Vector: vecs[i],
		})
		it.file.done++
	}
}

// readText reads one session file under the search tool's text rules:
// regular, at most fileMax bytes, no NUL in the head, valid UTF-8.
func (s *Service) readText(session drepo.WorkspaceSession, name string) ([]byte, bool) {
	f, info, err := session.OpenRegular(name)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	if info.Size() > fileMax {
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(f, fileMax+1))
	if err != nil || len(data) > fileMax {
		return nil, false
	}
	if bytes.IndexByte(data[:min(len(data), 8000)], 0) >= 0 || !utf8.Valid(data) {
		return nil, false
	}
	return data, true
}

// passage reads the lines startLine through endLine of one indexed file.
func (s *Service) passage(session drepo.WorkspaceSession, path string, startLine, endLine int) (string, bool) {
	f, info, err := session.OpenRegular(filepath.FromSlash(path))
	if err != nil || info.Size() > fileMax {
		return "", false
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, fileMax+1))
	if err != nil || len(data) > fileMax {
		return "", false
	}
	lines := strings.Split(string(data), "\n")
	if startLine < 1 || endLine < startLine || startLine > len(lines) {
		return "", false
	}
	return strings.Join(lines[startLine-1:min(endLine, len(lines))], "\n"), true
}

// declareContent adds every project whose folder overlaps root to the
// call's declared content. The project read is required: a nil dependency
// or a failed list means the declaration cannot be trusted, so the caller
// reports the search unavailable rather than declare less than it carries.
func (s *Service) declareContent(ctx context.Context, root string) (context.Context, error) {
	if s.projects == nil {
		return ctx, errors.New("filesearch: project listing unavailable")
	}
	list, err := s.projects.List(ctx)
	if err != nil {
		return ctx, err
	}
	ids := dservice.ProjectsHolding(list, root)
	if len(ids) == 0 {
		return ctx, nil
	}
	return dservice.WithContentOf(ctx, ids...), nil
}
