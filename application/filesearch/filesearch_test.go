package filesearch

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	repofiletree "github.com/jahrulnr/nusashell/infrastructure/repository/filetree"
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
)

// memStore is an in-memory drepo.FileVectorStore; rows carry an insertion
// sequence standing in for SQLite's rowid so the window scan sees the
// same most-recent-first order.
type memStore struct {
	mu      sync.Mutex
	consent map[string]bool
	rows    []memRow
	seq     int
}

type memRow struct {
	key string
	v   drepo.FileChunkVector
	seq int
}

func newMemStore() *memStore {
	return &memStore{consent: map[string]bool{}}
}

func (m *memStore) FileConsent(_ context.Context, root string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.consent[root], nil
}

func (m *memStore) SetFileConsent(_ context.Context, root string, enabled bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.consent[root] = enabled
	return nil
}

func (m *memStore) live() []memRow {
	out := m.rows[:0]
	for _, r := range m.rows {
		if r.v.Root != "" {
			out = append(out, r)
		}
	}
	return out
}

func (m *memStore) FileChunkMarks(_ context.Context, root string) (map[string][]drepo.FileChunkMark, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string][]drepo.FileChunkMark{}
	for _, r := range m.live() {
		if r.v.Root != root {
			continue
		}
		k := r.v.FileHash + "\x01" + r.v.Model
		dup := false
		for _, mk := range out[r.v.Path] {
			if mk.FileHash+"\x01"+mk.Model == k {
				dup = true
				break
			}
		}
		if !dup {
			out[r.v.Path] = append(out[r.v.Path], drepo.FileChunkMark{FileHash: r.v.FileHash, Model: r.v.Model})
		}
	}
	return out, nil
}

func (m *memStore) PutFileChunks(_ context.Context, rows []drepo.FileChunkVector) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, v := range rows {
		m.seq++
		m.rows = append(m.rows, memRow{key: v.Root + "\x00" + v.Path + "\x00" + fmt.Sprint(v.StartLine), v: v, seq: m.seq})
	}
	return nil
}

func (m *memStore) DeleteFileChunks(_ context.Context, root string, paths []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.rows {
		v := m.rows[i].v
		if v.Root != root {
			continue
		}
		for _, p := range paths {
			if v.Path == p {
				m.rows[i].v.Root = ""
			}
		}
	}
	return nil
}

func (m *memStore) DeleteMissingFileChunks(_ context.Context, root string, keep map[string]bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.rows {
		v := m.rows[i].v
		if v.Root == root && !keep[v.Path] {
			m.rows[i].v.Root = ""
		}
	}
	return nil
}

func (m *memStore) FileChunkVectors(_ context.Context, root, model string, window int) ([]drepo.FileChunkVector, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	live := m.live()
	sort.Slice(live, func(i, j int) bool { return live[i].seq > live[j].seq })
	var out []drepo.FileChunkVector
	for _, r := range live {
		if r.v.Root == root && r.v.Model == model {
			out = append(out, r.v)
			if len(out) >= window {
				break
			}
		}
	}
	return out, nil
}

// fakeEmbed maps keyword-bearing texts to basis vectors so cosine behaves:
// "retry" → [1,0,0], "avatar" → [0,1,0], anything else → [0,0,1].
type fakeEmbed struct {
	model   string
	err     error
	mu      sync.Mutex
	calls   int
	docCall int
}

func (f *fakeEmbed) Embed(_ context.Context, texts []string, purpose dservice.EmbedPurpose) ([][]float32, string, error) {
	f.mu.Lock()
	f.calls++
	if purpose == dservice.EmbedDocument {
		f.docCall++
	}
	f.mu.Unlock()
	if f.err != nil {
		return nil, "", f.err
	}
	if f.model == "" {
		return nil, "", nil
	}
	vecs := make([][]float32, len(texts))
	for i, t := range texts {
		v := []float32{0, 0, 1}
		if strings.Contains(t, "retry") {
			v = []float32{1, 0, 0}
		} else if strings.Contains(t, "avatar") {
			v = []float32{0, 1, 0}
		}
		vecs[i] = v
	}
	return vecs, f.model, nil
}

func (f *fakeEmbed) stats() (int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls, f.docCall
}

func writeFile(t *testing.T, root, name, data string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

const retryDoc = "Login retry rule: after a failed login the client waits five seconds, then retries up to three times before locking the account for review."

type fakeProjects struct{ list []aggregate.Project }

func (f fakeProjects) List(context.Context) ([]aggregate.Project, error) { return f.list, nil }

func newService(t *testing.T, store *memStore, emb *fakeEmbed) *Service {
	t.Helper()
	return New(store, repoworkspace.NewLocal(), repofiletree.NewLocal(), emb, fakeProjects{}, nil)
}

func TestConsentGetSet(t *testing.T) {
	root := t.TempDir()
	s := newService(t, newMemStore(), &fakeEmbed{model: "m"})
	path, on, err := s.Consent(context.Background(), root)
	if err != nil || on || path != filepath.Clean(root) {
		t.Fatalf("get = %q %v %v", path, on, err)
	}
	path, on, err = s.SetConsent(context.Background(), root, true)
	if err != nil || !on || path != filepath.Clean(root) {
		t.Fatalf("set = %q %v %v", path, on, err)
	}
	path, on, err = s.Consent(context.Background(), root)
	if err != nil || !on {
		t.Fatalf("get after set = %q %v %v", path, on, err)
	}
	// not a directory / missing / relative → error
	f := filepath.Join(root, "file.txt")
	writeFile(t, root, "file.txt", "x")
	for _, bad := range []string{f, filepath.Join(root, "missing"), "relative/path"} {
		if _, _, err := s.SetConsent(context.Background(), bad, true); err == nil {
			t.Errorf("SetConsent(%q) succeeded, want error", bad)
		}
	}
}

func TestMeaningNoConsent(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "a.txt", retryDoc)
	store := newMemStore()
	emb := &fakeEmbed{model: "m"}
	s := newService(t, store, emb)
	res, err := s.Meaning(context.Background(), root, "retry rule", nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.State != "no_consent" || len(res.Hits) != 0 {
		t.Fatalf("res = %+v", res)
	}
	if calls, _ := emb.stats(); calls != 0 {
		t.Fatalf("embed calls = %d, want 0 — consent off embeds nothing", calls)
	}
	if marks, _ := store.FileChunkMarks(context.Background(), root); len(marks) != 0 {
		t.Fatal("index written without consent")
	}
}

func TestMeaningStates(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "a.txt", retryDoc)

	// no model → off
	store := newMemStore()
	s := newService(t, store, &fakeEmbed{model: ""})
	// consent lives in the store, not the service — set it there
	_ = store.SetFileConsent(context.Background(), root, true)
	res, err := s.Meaning(context.Background(), root, "retry rule", nil)
	if err != nil || res.State != "off" {
		t.Fatalf("no model res = %+v %v", res, err)
	}

	// failing embed → unavailable
	store2 := newMemStore()
	_ = store2.SetFileConsent(context.Background(), root, true)
	s2 := newService(t, store2, &fakeEmbed{model: "m", err: errors.New("boom")})
	res, err = s2.Meaning(context.Background(), root, "retry rule", nil)
	if err != nil || res.State != "unavailable" {
		t.Fatalf("failing embed res = %+v %v", res, err)
	}
}

func TestMeaningIndexesAndFinds(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "docs/retry.md", retryDoc+"\n\nUnrelated note about the weather and lunch plans for Friday.")
	writeFile(t, root, "avatar.txt", "The avatar picker shows a grid of animal icons for each room in the sidebar list.")
	store := newMemStore()
	_ = store.SetFileConsent(context.Background(), root, true)
	emb := &fakeEmbed{model: "m1"}
	s := newService(t, store, emb)

	res, err := s.Meaning(context.Background(), root, "how does the retry rule work", nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.State != "on" || res.Indexing != "complete" {
		t.Fatalf("res state = %+v", res)
	}
	if len(res.Hits) != 1 || res.Hits[0].Path != "docs/retry.md" {
		t.Fatalf("hits = %+v", res.Hits)
	}
	h := res.Hits[0]
	if h.Score < dservice.ThreadMeaningMinScore || h.StartLine != 1 || h.EndLine != 1 {
		t.Fatalf("hit = %+v", h)
	}
	if !strings.Contains(h.Text, "retry") {
		t.Fatalf("passage = %q", h.Text)
	}

	// second query: unchanged files are skipped — only the query embed runs
	_, docCalls := emb.stats()
	res2, err := s.Meaning(context.Background(), root, "retry again", nil)
	if err != nil {
		t.Fatal(err)
	}
	_, docCalls2 := emb.stats()
	if docCalls2 != docCalls {
		t.Fatalf("doc embed calls grew %d → %d on unchanged files", docCalls, docCalls2)
	}
	if len(res2.Hits) != 1 {
		t.Fatalf("second query hits = %+v", res2.Hits)
	}
}

func TestMeaningEditedFileReembeds(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "a.txt", "The old paragraph talks about nothing relevant to the query at all, just filler words here.")
	store := newMemStore()
	_ = store.SetFileConsent(context.Background(), root, true)
	emb := &fakeEmbed{model: "m1"}
	s := newService(t, store, emb)
	if _, err := s.Meaning(context.Background(), root, "retry rule", nil); err != nil {
		t.Fatal(err)
	}
	// edit: new text now mentions retry
	writeFile(t, root, "a.txt", retryDoc)
	res, err := s.Meaning(context.Background(), root, "retry rule", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Hits) != 1 || res.Hits[0].Path != "a.txt" {
		t.Fatalf("hits after edit = %+v", res.Hits)
	}
	if !strings.Contains(res.Hits[0].Text, "five seconds") {
		t.Fatalf("passage = %q", res.Hits[0].Text)
	}
}

func TestMeaningDeletedFileRowsRemoved(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "gone.txt", retryDoc)
	writeFile(t, root, "stay.txt", "A different paragraph about avatars and icons for the room list.")
	store := newMemStore()
	_ = store.SetFileConsent(context.Background(), root, true)
	s := newService(t, store, &fakeEmbed{model: "m1"})
	if _, err := s.Meaning(context.Background(), root, "retry", nil); err != nil {
		t.Fatal(err)
	}
	marks, _ := store.FileChunkMarks(context.Background(), root)
	if len(marks) != 2 {
		t.Fatalf("marks after first query = %+v", marks)
	}
	if err := os.Remove(filepath.Join(root, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Meaning(context.Background(), root, "retry", nil); err != nil {
		t.Fatal(err)
	}
	marks, _ = store.FileChunkMarks(context.Background(), root)
	if len(marks) != 1 || marks["stay.txt"] == nil {
		t.Fatalf("marks after delete = %+v", marks)
	}
	rows, _ := store.FileChunkVectors(context.Background(), root, "m1", 100)
	for _, r := range rows {
		if r.Path == "gone.txt" {
			t.Fatal("deleted file's rows survived")
		}
	}
}

func TestMeaningIncludeFilter(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "a/retry.md", retryDoc)
	writeFile(t, root, "b/retry2.md", "Another retry paragraph: the retry budget resets after a successful login retry.")
	store := newMemStore()
	_ = store.SetFileConsent(context.Background(), root, true)
	s := newService(t, store, &fakeEmbed{model: "m1"})
	res, err := s.Meaning(context.Background(), root, "retry rule", func(p string) bool {
		return strings.HasPrefix(p, "a/")
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Hits) != 1 || res.Hits[0].Path != "a/retry.md" {
		t.Fatalf("hits = %+v", res.Hits)
	}
}

func TestMeaningFileCapPartial(t *testing.T) {
	root := t.TempDir()
	// indexFileCap+1 changed files → the last one is not embedded
	for i := range indexFileCap + 1 {
		writeFile(t, root, fmt.Sprintf("f%04d.txt", i), retryDoc)
	}
	store := newMemStore()
	_ = store.SetFileConsent(context.Background(), root, true)
	s := newService(t, store, &fakeEmbed{model: "m1"})
	res, err := s.Meaning(context.Background(), root, "retry rule", nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Indexing != "partial" {
		t.Fatalf("indexing = %q, want partial", res.Indexing)
	}
	marks, _ := store.FileChunkMarks(context.Background(), root)
	if len(marks) != indexFileCap {
		t.Fatalf("indexed files = %d, want %d", len(marks), indexFileCap)
	}
}

func TestMeaningModelChangeReembeds(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "a.txt", retryDoc)
	store := newMemStore()
	_ = store.SetFileConsent(context.Background(), root, true)
	emb := &fakeEmbed{model: "m1"}
	s := newService(t, store, emb)
	if _, err := s.Meaning(context.Background(), root, "retry", nil); err != nil {
		t.Fatal(err)
	}
	_, before := emb.stats()
	emb.model = "m2"
	res, err := s.Meaning(context.Background(), root, "retry", nil)
	if err != nil {
		t.Fatal(err)
	}
	_, after := emb.stats()
	if after <= before {
		t.Fatal("model change did not re-embed")
	}
	if res.State != "on" || len(res.Hits) != 1 {
		t.Fatalf("res = %+v", res)
	}
	// rows now carry m2
	rows, _ := store.FileChunkVectors(context.Background(), root, "m2", 100)
	if len(rows) == 0 {
		t.Fatal("no m2 rows")
	}
}

func TestMeaningEmptyIndexNoHits(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "a.txt", "nothing relevant here, just ordinary words about nothing much at all.")
	store := newMemStore()
	_ = store.SetFileConsent(context.Background(), root, true)
	s := newService(t, store, &fakeEmbed{model: "m1"})
	res, err := s.Meaning(context.Background(), root, "retry rule", nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.State != "on" || len(res.Hits) != 0 {
		t.Fatalf("res = %+v", res)
	}
}

func TestMeaningSkipsBinaryAndLarge(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "bin.dat", "retry\x00binary"+strings.Repeat("x", 100))
	big := strings.Repeat("y", fileMax+10)
	writeFile(t, root, "big.txt", big)
	writeFile(t, root, "ok.txt", retryDoc)
	store := newMemStore()
	_ = store.SetFileConsent(context.Background(), root, true)
	s := newService(t, store, &fakeEmbed{model: "m1"})
	res, err := s.Meaning(context.Background(), root, "retry", nil)
	if err != nil {
		t.Fatal(err)
	}
	marks, _ := store.FileChunkMarks(context.Background(), root)
	var names []string
	for p := range marks {
		names = append(names, p)
	}
	sort.Strings(names)
	if len(names) != 1 || names[0] != "ok.txt" {
		t.Fatalf("indexed = %v", names)
	}
	if len(res.Hits) != 1 || res.Hits[0].Path != "ok.txt" {
		t.Fatalf("hits = %+v", res.Hits)
	}
}
