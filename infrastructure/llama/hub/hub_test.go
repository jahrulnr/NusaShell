package hub

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

func TestSearchFiltersPagesAndSkipsOtherWork(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("filter") != "gguf" || q.Get("sort") != "downloads" || r.Header.Get("Authorization") != "" {
			t.Errorf("query = %v", q)
		}
		if q.Get("cursor") == "abc" {
			_, _ = w.Write([]byte(`[]`))
			return
		}
		w.Header().Set("Link", `<https://huggingface.co/api/models?filter=gguf&cursor=abc>; rel="next"`)
		_, _ = w.Write([]byte(`[
			{"id":"a/chat-GGUF","gated":false,"tags":["gguf","license:mit"],"pipeline_tag":"text-generation","downloads":9,"gguf":{"total":4000,"architecture":"qwen","context_length":4096}},
			{"id":"a/embed-GGUF","gated":false,"tags":["gguf"],"pipeline_tag":"feature-extraction"},
			{"id":"a/locked-GGUF","gated":"manual","tags":["gguf"]}]`))
	}))
	defer srv.Close()
	h := New(srv.URL)
	repos, next, err := h.Search(context.Background(), dservice.LlamaSearch{Kind: dservice.LlamaLLM})
	if err != nil || next != "abc" || len(repos) != 2 {
		t.Fatalf("repos = %+v, next = %q, err = %v", repos, next, err)
	}
	if repos[0].Licence != "mit" || repos[0].Context != 4096 || repos[0].Gated || !repos[1].Gated {
		t.Fatalf("repos = %+v", repos)
	}
	if repos, next, err = h.Search(context.Background(), dservice.LlamaSearch{Kind: dservice.LlamaLLM, Cursor: next}); err != nil || next != "" || len(repos) != 0 {
		t.Fatalf("last page = %v %q %v", repos, next, err)
	}
}

func TestRepoReadsSizesAndChecksums(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/models/o/m" || r.URL.Query().Get("blobs") != "true" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"id":"o/m","sha":"abc","siblings":[{"rfilename":"README.md","size":5},{"rfilename":"m-Q8_0.gguf","size":7,"lfs":{"sha256":"ff","size":7}}]}`))
	}))
	defer srv.Close()
	h := New(srv.URL)
	got, err := h.Repo(context.Background(), "o/m")
	if err != nil || got.Revision != "abc" || len(got.Files) != 2 || got.Files[1].SHA256 != "ff" || got.Files[1].Size != 7 {
		t.Fatalf("repo = %+v, %v", got, err)
	}
	if _, err := h.Repo(context.Background(), "o/gone"); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("a deleted repository = %v", err)
	}
}

func TestFileURLEscapes(t *testing.T) {
	if got, want := New("https://hf.example/").FileURL("o/m", "main", "a b/c#d.gguf"), "https://hf.example/o/m/resolve/main/a%20b/c%23d.gguf"; got != want {
		t.Fatalf("url = %s, want %s", got, want)
	}
}
