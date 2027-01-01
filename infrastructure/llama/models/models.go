// Package models keeps local model files on disk, one folder per model:
//
//	models/llama/<id>/model.json   what it is and the files it needs
//	models/llama/<id>/<file>       a finished, verified file
//	models/llama/<id>/<file>.part  a download that can go on
//
// The folders are the record: whatever is there is what the app offers, so
// a list that a crash cut short repairs itself on the next read.
package models

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/llama/gguf"
	"github.com/jahrulnr/nusashell/infrastructure/llama/hub"
	"github.com/jahrulnr/nusashell/infrastructure/service/download"
	"github.com/jahrulnr/nusashell/infrastructure/system"
)

const recordFile = "model.json"

// spareDisk stays free beside a download, so a model never fills the disk
// the system runs on.
const spareDisk = 1 << 30

// Store implements the port.
type Store struct {
	dir    string
	client *http.Client

	mu sync.Mutex
}

var _ dservice.LlamaModels = (*Store)(nil)

// New builds the store under the data directory.
func New(dataDir string) *Store {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.ResponseHeaderTimeout = 60 * time.Second
	return &Store{dir: filepath.Join(dataDir, "models", "llama"), client: &http.Client{Transport: t}}
}

type wireFile struct {
	Name   string `json:"name"`
	Path   string `json:"path,omitempty"`
	Role   string `json:"role"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256,omitempty"`
}

type wireModel struct {
	Kind          dservice.LlamaKind `json:"kind"`
	Label         string             `json:"label"`
	Repo          string             `json:"repo"`
	Revision      string             `json:"revision,omitempty"`
	Files         []wireFile         `json:"files"`
	Licence       string             `json:"licence,omitempty"`
	Architecture  string             `json:"architecture,omitempty"`
	TrainContext  int                `json:"trainContext,omitempty"`
	ContextBytes  int64              `json:"contextBytes,omitempty"`
	Context       int                `json:"context,omitempty"`
	Dimensions    int                `json:"dimensions,omitempty"`
	QueryPrefix   string             `json:"queryPrefix,omitempty"`
	PassagePrefix string             `json:"passagePrefix,omitempty"`
	Vision        bool               `json:"vision,omitempty"`
	AddedAt       time.Time          `json:"addedAt"`
	Problem       string             `json:"problem,omitempty"`
}

func (s *Store) folder(id string) string { return filepath.Join(s.dir, id) }

var unsafeName = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// localName is the file's name on disk. Folders inside the repository are
// dropped, since a split model's parts are told apart by their own names,
// and characters the server's list format gives a meaning are replaced.
func localName(f dservice.LlamaModelFile) string {
	return unsafeName.ReplaceAllString(path.Base(f.Name), "-")
}

func (s *Store) local(id string, f dservice.LlamaModelFile) string {
	if f.Path != "" {
		return f.Path
	}
	return filepath.Join(s.folder(id), localName(f))
}

func validID(id string) bool { return id != "" && dservice.LlamaModelID(id) == id }

// Get reads one model.
func (s *Store) Get(id string) (dservice.LlamaModel, bool) {
	if !validID(id) {
		return dservice.LlamaModel{}, false
	}
	raw, err := os.ReadFile(filepath.Join(s.folder(id), recordFile))
	if err != nil {
		return dservice.LlamaModel{}, false
	}
	var w wireModel
	if json.Unmarshal(raw, &w) != nil {
		return dservice.LlamaModel{}, false
	}
	m := dservice.LlamaModel{
		ID: id, Kind: w.Kind, Label: w.Label, Repo: w.Repo, Revision: w.Revision, Licence: w.Licence,
		Architecture: w.Architecture, TrainContext: w.TrainContext, ContextBytes: w.ContextBytes, Context: w.Context, Dimensions: w.Dimensions,
		QueryPrefix: w.QueryPrefix, PassagePrefix: w.PassagePrefix, Vision: w.Vision, AddedAt: w.AddedAt, Problem: w.Problem,
		Complete: len(w.Files) > 0,
	}
	for _, f := range w.Files {
		file := dservice.LlamaModelFile{Name: f.Name, Path: f.Path, Role: f.Role, Size: f.Size, SHA256: f.SHA256}
		m.Files = append(m.Files, file)
		if st, err := os.Stat(s.local(id, file)); err == nil && (f.Path != "" || f.Size == 0 || st.Size() == f.Size) {
			m.HaveBytes += st.Size()
			continue
		}
		m.Complete = false
		if st, err := os.Stat(s.local(id, file) + ".part"); err == nil {
			m.HaveBytes += st.Size()
		}
	}
	return m, true
}

// List reads every model, by name.
func (s *Store) List() []dservice.LlamaModel {
	entries, _ := os.ReadDir(s.dir)
	var out []dservice.LlamaModel
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if m, ok := s.Get(e.Name()); ok {
			out = append(out, m)
		}
	}
	slices.SortFunc(out, func(a, b dservice.LlamaModel) int {
		return cmp.Or(strings.Compare(strings.ToLower(a.Label), strings.ToLower(b.Label)), strings.Compare(a.ID, b.ID))
	})
	return out
}

// Save writes the model's record.
func (s *Store) Save(m dservice.LlamaModel) error {
	if !validID(m.ID) {
		return fmt.Errorf("invalid model id %q", m.ID)
	}
	w := wireModel{
		Kind: m.Kind, Label: m.Label, Repo: m.Repo, Revision: m.Revision, Licence: m.Licence,
		Architecture: m.Architecture, TrainContext: m.TrainContext, ContextBytes: m.ContextBytes, Context: m.Context, Dimensions: m.Dimensions,
		QueryPrefix: m.QueryPrefix, PassagePrefix: m.PassagePrefix, Vision: m.Vision, AddedAt: m.AddedAt, Problem: m.Problem,
	}
	for _, f := range m.Files {
		w.Files = append(w.Files, wireFile{Name: f.Name, Path: f.Path, Role: f.Role, Size: f.Size, SHA256: f.SHA256})
	}
	raw, err := json.MarshalIndent(w, "", "  ")
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(s.folder(m.ID), 0o755); err != nil {
		return err
	}
	return replaceFile(filepath.Join(s.folder(m.ID), recordFile), raw)
}

func replaceFile(dst string, raw []byte) error {
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

// Fetch implements the port. A file that fails its checksum is deleted, so
// the next try starts it afresh; any other failure keeps what arrived.
func (s *Store) Fetch(ctx context.Context, id string, url func(dservice.LlamaModelFile) string, report func(dservice.LlamaProgress)) (dservice.LlamaModel, error) {
	m, ok := s.Get(id)
	if !ok {
		return m, apperror.New(404, "This model is not on this computer.", nil)
	}
	total := m.SizeBytes()
	if free, _, err := system.DiskSpace(s.folder(id)); err == nil {
		need := total - m.HaveBytes
		if int64(free) < need+spareDisk {
			return m, apperror.NewCoded(507, "disk_full", fmt.Sprintf("Not enough disk space: the download needs %s more and %s is free. NusaShell keeps 1 GB free for the system.", dservice.SizeGB(need), dservice.SizeGB(int64(free))), nil)
		}
	}
	var done int64
	for _, f := range m.Files {
		if f.Path != "" {
			// The owner's own file is read where it is, never downloaded.
			if _, err := os.Stat(f.Path); err != nil {
				return m, apperror.NewCoded(409, "file_missing", "The file "+f.Path+" is no longer there.", err)
			}
			done += f.Size
			continue
		}
		dst := s.local(id, f)
		if st, err := os.Stat(dst); err == nil && (f.Size == 0 || st.Size() == f.Size) {
			done += st.Size()
			continue
		}
		part := dst + ".part"
		err := download.Resumable{Client: s.client}.Fetch(ctx, url(f), part, f.Size, func(got int64) {
			report(dservice.LlamaProgress{Phase: dservice.LlamaPhaseDownload, Done: done + got, Total: total})
		})
		if err != nil {
			return m, s.problem(ctx, err)
		}
		report(dservice.LlamaProgress{Phase: dservice.LlamaPhaseVerify, Done: done, Total: total})
		if err := verify(ctx, part, f.SHA256); err != nil {
			if ctx.Err() == nil {
				_ = os.Remove(part)
			}
			return m, err
		}
		if err := os.Rename(part, dst); err != nil {
			return m, err
		}
		done += f.Size
	}
	m, _ = s.Get(id)
	got, err := s.inspect(m)
	if err != nil {
		// The files are all there and still no use: the list says why
		// instead of calling the model ready.
		m.Problem = err.Error()
		return m, errors.Join(err, s.Save(m))
	}
	return got, nil
}

func (s *Store) problem(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, download.ErrDiskFull) {
		return apperror.NewCoded(507, "disk_full", "The disk is full. Free some space, then continue the download.", err)
	}
	if status, ok := errors.AsType[*download.StatusError](err); ok {
		return hub.StatusProblem(status.Code, fmt.Sprint(int(status.RetryAfter.Seconds())))
	}
	return apperror.NewCoded(502, "download_failed", "The download kept breaking off. What arrived is kept, so you can continue it.", err)
}

func verify(ctx context.Context, file, want string) error {
	if want == "" {
		return nil
	}
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	buf := make([]byte, 4<<20)
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		n, err := f.Read(buf)
		h.Write(buf[:n])
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
	}
	if !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), want) {
		return apperror.NewCoded(502, "checksum_mismatch", "The downloaded file is not the one on Hugging Face. It was deleted. Try again.", nil)
	}
	return nil
}

// inspect reads the finished files: what the model says it is decides its
// tab, whatever the search it was found with.
func (s *Store) inspect(m dservice.LlamaModel) (dservice.LlamaModel, error) {
	var main *dservice.LlamaGGUF
	var projector *dservice.LlamaGGUF
	for _, f := range m.Files {
		if f.Role == "model" && main != nil {
			continue // the first part of a split model describes it
		}
		g, err := gguf.ReadFile(s.local(m.ID, f))
		if err != nil {
			return m, apperror.NewCoded(409, "not_a_model", "This download is not a model llama.cpp can read: "+err.Error()+".", err)
		}
		if f.Role == "projector" {
			projector = &g
		} else {
			main = &g
		}
	}
	if main == nil {
		return m, apperror.NewCoded(409, "not_a_model", "This download holds no model.", nil)
	}
	kind, ok := main.Kind(projector)
	if !ok {
		return m, apperror.NewCoded(409, "not_a_model", "This file only adds pictures or sound to another model. Choose the model itself.", nil)
	}
	// A file that names no use at all is what it was found as.
	if asked := m.Kind; kind == dservice.LlamaLLM && !main.ChatTemplate && projector == nil && (asked == dservice.LlamaEmbedding || asked == dservice.LlamaRerank) {
		kind = asked
	}
	m.Kind, m.Architecture, m.TrainContext, m.Dimensions = kind, main.Architecture, main.Context, main.Dimensions
	m.ContextBytes = main.ContextBytes
	m.Vision = kind == dservice.LlamaLLM && projector != nil && projector.VisionInput
	m.Problem = ""
	return m, s.Save(m)
}

// Inspect reads what a model says about itself and saves it.
func (s *Store) Inspect(id string) (dservice.LlamaModel, error) {
	m, ok := s.Get(id)
	if !ok {
		return m, apperror.New(404, "This model is not on this computer.", nil)
	}
	return s.inspect(m)
}

// Remove deletes a model with its files; a file the owner keeps elsewhere
// stays there. The caller has the server close
// them first: Windows keeps an open file.
func (s *Store) Remove(id string) error {
	if !validID(id) {
		return apperror.New(404, "This model is not on this computer.", nil)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := os.Stat(s.folder(id)); err != nil {
		return apperror.New(404, "This model is not on this computer.", nil)
	}
	var err error
	for range 10 {
		if err = os.RemoveAll(s.folder(id)); err == nil {
			return nil
		}
		time.Sleep(300 * time.Millisecond)
	}
	return apperror.New(409, "Another program is using this model's files. Close it, then remove the model again.", err)
}

// PathFits reports a path the server's list can hold: it takes what follows
// these characters for a remark.
func PathFits(path string) bool { return !strings.ContainsAny(path, "#;\n\r") }

// WritePreset writes the list llama-server serves from. Paths in it are
// relative to its own folder, where the server runs: that keeps a data
// folder with unusual characters in its name out of the list's format.
func (s *Store) WritePreset(list []dservice.LlamaPresetModel) (string, error) {
	var b strings.Builder
	b.WriteString("version = 1\n")
	for _, p := range list {
		m := p.Model
		fmt.Fprintf(&b, "\n[%s]\n", m.ID)
		first := ""
		for _, f := range m.Files {
			at := m.ID + "/" + localName(f)
			if f.Path != "" {
				at = f.Path
			}
			if f.Role == "projector" {
				fmt.Fprintf(&b, "mmproj = %s\n", at)
			} else if first == "" {
				first = at
			}
		}
		fmt.Fprintf(&b, "model = %s\n", first)
		if p.Context > 0 {
			fmt.Fprintf(&b, "ctx-size = %d\n", p.Context)
		}
		switch m.Kind {
		case dservice.LlamaEmbedding:
			b.WriteString("embedding = true\n")
		case dservice.LlamaRerank:
			b.WriteString("reranking = true\n")
		}
		// These read a text in one pass, so a pass must hold the longest
		// text they are given.
		if m.Kind == dservice.LlamaEmbedding || m.Kind == dservice.LlamaRerank || m.Kind == dservice.LlamaDecision {
			fmt.Fprintf(&b, "batch-size = %d\nubatch-size = %d\n", p.Context, p.Context)
		}
	}
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return "", err
	}
	dst := filepath.Join(s.dir, "models.ini")
	return dst, replaceFile(dst, []byte(b.String()))
}
