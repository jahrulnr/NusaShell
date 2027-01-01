package models

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// embedding is the smallest file the store takes for an embedding model.
func embedding() []byte {
	var b bytes.Buffer
	put := func(v any) { _ = binary.Write(&b, binary.LittleEndian, v) }
	text := func(s string) { put(uint64(len(s))); b.WriteString(s) }
	b.WriteString("GGUF")
	put(uint32(3))
	put(uint64(0))
	put(uint64(3))
	text("general.architecture")
	put(uint32(8))
	text("bert")
	text("bert.context_length")
	put(uint32(4))
	put(uint32(512))
	text("bert.pooling_type")
	put(uint32(4))
	put(uint32(1))
	return b.Bytes()
}

func code(err error) string {
	if err == nil {
		return ""
	}
	return apperror.As(err).Code()
}

func quiet(dservice.LlamaProgress) {}

// hosted is a store with one model whose file a test server hands out.
func hosted(t *testing.T, body []byte, sum string) (*Store, func(dservice.LlamaModelFile) string, *int) {
	t.Helper()
	asked := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(body))
	}))
	t.Cleanup(srv.Close)
	s := New(t.TempDir())
	m := dservice.LlamaModel{ID: "embed", Kind: dservice.LlamaLLM, Label: "Embed", Files: []dservice.LlamaModelFile{{Name: "sub/embed.gguf", Role: "model", Size: int64(len(body)), SHA256: sum}}}
	if err := s.Save(m); err != nil {
		t.Fatal(err)
	}
	return s, func(dservice.LlamaModelFile) string { return srv.URL }, &asked
}

func sum(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

func TestFetchContinuesAndReadsWhatTheModelIs(t *testing.T) {
	body := embedding()
	s, url, asked := hosted(t, body, sum(body))
	part := filepath.Join(s.folder("embed"), "embed.gguf.part")
	if err := os.WriteFile(part, body[:10], 0o644); err != nil {
		t.Fatal(err)
	}
	if m, _ := s.Get("embed"); m.Complete || m.HaveBytes != 10 {
		t.Fatalf("half a model reads as %+v", m)
	}
	m, err := s.Fetch(t.Context(), "embed", url, quiet)
	if err != nil {
		t.Fatal(err)
	}
	if !m.Complete || m.Kind != dservice.LlamaEmbedding || m.TrainContext != 512 {
		t.Fatalf("%+v", m)
	}
	before := *asked
	if _, err := s.Fetch(t.Context(), "embed", url, quiet); err != nil || *asked != before {
		t.Fatalf("a finished model was asked for again: %v", err)
	}
}

func TestFetchSaysWhatIsWrong(t *testing.T) {
	body := embedding()
	s, url, _ := hosted(t, body, sum([]byte("another file")))
	_, err := s.Fetch(t.Context(), "embed", url, quiet)
	if code(err) != "checksum_mismatch" {
		t.Fatalf("a changed file: %v", err)
	}
	if m, _ := s.Get("embed"); m.HaveBytes != 0 {
		t.Fatal("the wrong bytes are kept")
	}

	page := []byte("<html>sign in</html>")
	s, url, _ = hosted(t, page, sum(page))
	_, err = s.Fetch(t.Context(), "embed", url, quiet)
	m, _ := s.Get("embed")
	if code(err) != "not_a_model" || m.Problem == "" {
		t.Fatalf("a page for a model: %v, problem %q", err, m.Problem)
	}

	s, url, _ = hosted(t, body, "")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = s.Fetch(ctx, "embed", url, quiet); err != context.Canceled {
		t.Fatalf("a stop: %v", err)
	}
}

func TestTheOwnersOwnFileStaysWhereItIs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mine.gguf")
	if err := os.WriteFile(path, embedding(), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := LocalFile(path)
	if err != nil {
		t.Fatal(err)
	}
	f.Role = "model"
	s := New(t.TempDir())
	if err := s.Save(dservice.LlamaModel{ID: "mine", Label: "Mine", Files: []dservice.LlamaModelFile{f}}); err != nil {
		t.Fatal(err)
	}
	if m, err := s.Fetch(t.Context(), "mine", nil, quiet); err != nil || m.Kind != dservice.LlamaEmbedding {
		t.Fatalf("%+v, %v", m, err)
	}
	if err := s.Remove("mine"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal("removing the model deleted the owner's file")
	}
}

func TestLocalFileRefusals(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"notes.txt", "a#b.gguf", "big-00002-of-00003.gguf"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for path, want := range map[string]string{
		"model.gguf":                    "whole path",
		dir:                             "folder",
		filepath.Join(dir, "gone.gguf"): "no file",
		filepath.Join(dir, "notes.txt"): "GGUF",
		filepath.Join(dir, "a#b.gguf"):  "# or ;",
		filepath.Join(dir, "big-00002-of-00003.gguf"): "first part",
	} {
		if _, err := LocalFile(path); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", path, err, want)
		}
	}
}

func TestIDsNeverLeaveTheFolder(t *testing.T) {
	s := New(t.TempDir())
	for _, id := range []string{"", "..", "../x", "a/b", `a\b`} {
		if s.Save(dservice.LlamaModel{ID: id}) == nil {
			t.Errorf("%q was saved", id)
		}
		if s.Remove(id) == nil {
			t.Errorf("%q was removed", id)
		}
	}
}

func TestPresetNamesFilesAndContext(t *testing.T) {
	s := New(t.TempDir())
	path, err := s.WritePreset([]dservice.LlamaPresetModel{{Context: 32768, Model: dservice.LlamaModel{
		ID: "chat", Kind: dservice.LlamaLLM,
		Files: []dservice.LlamaModelFile{{Name: "chat-00001-of-00002.gguf", Role: "model"}, {Name: "chat-00002-of-00002.gguf", Role: "model"}, {Name: "mmproj.gguf", Role: "projector"}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	for _, want := range []string{"[chat]", "chat/chat-00001-of-00002.gguf", "chat/mmproj.gguf", "32768"} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("no %q in\n%s", want, raw)
		}
	}
	if strings.Contains(string(raw), "00002-of") {
		t.Errorf("a later part is listed by itself:\n%s", raw)
	}
}
