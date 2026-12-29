package modelsdev

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

const doc = `{
	"openai": {"id": "openai", "models": {
		"GPT-5": {"id": "GPT-5", "modalities": {"input": ["text", "image"], "output": ["text"]}, "release_date": "2025-08-01"},
		"whisper-1": {"id": "whisper-1", "modalities": {"input": ["audio"], "output": ["text"]}, "release_date": "2023-01-01"}
	}},
	"Google": {"id": "Google", "models": {
		"gemini-pro": {"id": "gemini-pro", "modalities": {"input": ["text", "pdf"], "output": ["text"]}},
		"no-modalities": {"id": "no-modalities"}
	}},
	"empty-provider": {"id": "empty-provider", "models": {}}
}`

func fetch(t *testing.T, handler http.HandlerFunc) (models int, record func(key string) (inputs []enum.Modality, released string, ok bool), err error) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	db, err := New(srv.URL, srv.Client()).Fetch(context.Background())
	if err != nil {
		return 0, nil, err
	}
	return len(db.Models), func(key string) ([]enum.Modality, string, bool) {
		rec, ok := db.Models[key]
		return rec.Inputs, rec.Released, ok
	}, nil
}

// Only models that declare input modalities are kept; keys are the
// lower-cased "provider/model" pair, pdf reads as a file, and unknown
// kinds drop out.
func TestFetchKeepsDeclaredModels(t *testing.T) {
	n, record, err := fetch(t, func(w http.ResponseWriter, r *http.Request) {
		if ua := r.Header.Get("User-Agent"); !strings.HasPrefix(ua, "NusaShell/") {
			t.Errorf("User-Agent = %q", ua)
		}
		_, _ = io.WriteString(w, doc)
	})
	if err != nil {
		t.Fatal(err)
	}
	if n != 3 {
		t.Fatalf("models = %d, want 3 (no-modalities and the empty provider drop)", n)
	}
	inputs, released, ok := record("openai/gpt-5")
	if !ok || released != "2025-08-01" {
		t.Fatalf("openai/gpt-5 = %v %q", inputs, released)
	}
	if len(inputs) != 2 || inputs[0] != enum.ModalityText || inputs[1] != enum.ModalityImage {
		t.Fatalf("openai/gpt-5 inputs = %v", inputs)
	}
	inputs, _, ok = record("openai/whisper-1")
	if !ok || len(inputs) != 1 || inputs[0] != enum.ModalityAudio {
		t.Fatalf("openai/whisper-1 inputs = %v", inputs)
	}
	// The provider key lower-cases too; pdf became file.
	inputs, _, ok = record("google/gemini-pro")
	if !ok || len(inputs) != 2 || inputs[1] != enum.ModalityFile {
		t.Fatalf("google/gemini-pro inputs = %v", inputs)
	}
}

func TestFetchErrors(t *testing.T) {
	if _, _, err := fetch(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}); err == nil || !strings.Contains(err.Error(), "502") {
		t.Fatalf("non-200 err = %v", err)
	}
	if _, _, err := fetch(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(bytes.Repeat([]byte("x"), maxBody+1))
	}); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("oversize err = %v", err)
	}
	for _, body := range []string{"", "{}", `{"openai":{"models":{}}}`} {
		if _, _, err := fetch(t, func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, body)
		}); err == nil {
			t.Fatalf("body %q did not error", body)
		}
	}
}
