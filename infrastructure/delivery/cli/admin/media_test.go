package admin

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type mediaCLIServer struct {
	calls                         []string
	kind, prompt, model           string
	fileField, filename, fileType string
	texts                         []string
	query                         string
	documents                     []string
	generationKind                string
	genFiles                      map[string][]string
	status                        int
	body                          []byte
}

func (s *mediaCLIServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.calls = append(s.calls, r.Method+" "+r.URL.Path)
	if r.URL.Path == "/api/auth/status" {
		w.Write([]byte(`{"required":false}`))
		return
	}
	switch r.URL.Path {
	case "/api/media/describe":
		if err := r.ParseMultipartForm(2 << 20); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		defer r.MultipartForm.RemoveAll()
		s.kind, s.prompt, s.model = r.FormValue("kind"), r.FormValue("prompt"), r.FormValue("model")
		file, h, err := r.FormFile("file")
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		defer file.Close()
		_, _ = io.Copy(io.Discard, file)
		s.fileField, s.filename, s.fileType = "file", h.Filename, h.Header.Get("Content-Type")
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"text":"recognized text","model":"p/m"}`))
	case "/api/media/embeddings":
		var req struct {
			Texts []string `json:"texts"`
			Model string   `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		s.texts, s.model = req.Texts, req.Model
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"model":"p/m","vectors":[[1],[2]]}`))
	case "/api/media/rerank":
		var req struct {
			Query     string   `json:"query"`
			Documents []string `json:"documents"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		s.query, s.documents = req.Query, req.Documents
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"model":"p/m","results":[{"index":1,"score":0.9,"document":"second"},{"index":0,"score":0.2,"document":"first"}]}`))
	case "/api/media/generations":
		if err := r.ParseMultipartForm(2 << 20); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		defer r.MultipartForm.RemoveAll()
		s.generationKind = r.FormValue("kind")
		s.genFiles = map[string][]string{}
		for field, hs := range r.MultipartForm.File {
			for _, h := range hs {
				s.genFiles[field] = append(s.genFiles[field], h.Filename)
			}
		}
		if s.status != 0 {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(s.status)
			w.Write([]byte(`{"detail":"generation refused"}`))
			return
		}
		w.Header().Set("Content-Type", "image/png; charset=binary")
		w.Header().Set("X-NusaShell-Model", "p/m")
		w.Write(s.body)
	default:
		http.NotFound(w, r)
	}
}
func mediaServerRun(t *testing.T, s *mediaCLIServer, call func(addr string) (int, string, string)) (int, string, string) {
	t.Helper()
	t.Setenv("CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	server := httptest.NewServer(s)
	defer server.Close()
	return call(strings.TrimPrefix(server.URL, "http://"))
}
func callDescribe(addr string, args []string) (int, string, string) {
	args = append(args, "--addr", addr)
	var out, errb bytes.Buffer
	code := Describe(args, &out, &errb)
	return code, out.String(), errb.String()
}
func callEmbedding(addr string, args []string, stdin io.Reader) (int, string, string) {
	args = append(args, "--addr", addr)
	var out, errb bytes.Buffer
	code := Embedding(args, stdin, &out, &errb)
	return code, out.String(), errb.String()
}
func callRerank(addr string, args []string) (int, string, string) {
	args = append(args, "--addr", addr)
	var out, errb bytes.Buffer
	code := Rerank(args, &out, &errb)
	return code, out.String(), errb.String()
}
func callCreate(addr string, args []string) (int, string, string) {
	args = append(args, "--addr", addr)
	var out, errb bytes.Buffer
	code := Create(args, &out, &errb)
	return code, out.String(), errb.String()
}
func writeMediaTestFile(t *testing.T, dir, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDescribeMediaUsageErrorsDoNotDial(t *testing.T) {
	dir := t.TempDir()
	image := writeMediaTestFile(t, dir, "a.png", []byte("png"))
	audio := writeMediaTestFile(t, dir, "b.m4a", []byte("audio"))
	text := writeMediaTestFile(t, dir, "notes.txt", []byte("plain text"))
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"no kind", nil, "describe: give exactly one of --image, --audio, --video"},
		{"multiple kind", []string{"--image", image, "--audio", audio}, "describe: give exactly one of --image, --audio, --video"},
		{"missing prompt", []string{"--image", image}, "describe: --prompt is required for --image and --video"},
		{"audio prompt", []string{"--audio", audio, "--prompt", "hi"}, "describe: --audio prints the transcript; --prompt does not apply"},
		{"audio blank prompt flag", []string{"--audio", audio, "--prompt", ""}, "describe: --audio prints the transcript; --prompt does not apply"},
		{"bad model", []string{"--image", image, "--prompt", "q", "--model", "foo"}, "describe: --model must be provider-id/model-id"},
		{"wrong detected type", []string{"--image", text, "--prompt", "q"}, "describe: " + text + " is text/plain, not an image"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := &mediaCLIServer{}
			code, _, errOut := mediaServerRun(t, srv, func(addr string) (int, string, string) { return callDescribe(addr, tc.args) })
			if code != 2 || !strings.Contains(errOut, tc.want) || len(srv.calls) != 0 {
				t.Fatalf("code=%d stderr=%q calls=%v", code, errOut, srv.calls)
			}
		})
	}
}
func TestDescribeMediaHappyStreamsMultipartAndPrintsText(t *testing.T) {
	dir := t.TempDir()
	image := writeMediaTestFile(t, dir, "test.png", []byte("pixels"))
	srv := &mediaCLIServer{}
	code, out, errOut := mediaServerRun(t, srv, func(addr string) (int, string, string) {
		return callDescribe(addr, []string{"--image", image, "--prompt", "identify", "--model", "openrouter/google/gemini"})
	})
	if code != 0 || out != "recognized text\n" || !strings.Contains(errOut, "model: p/m") || srv.kind != "image" || srv.prompt != "identify" || srv.model != "openrouter/google/gemini" || srv.fileField != "file" || srv.filename != "test.png" || srv.fileType != "image/png" {
		t.Fatalf("code=%d out=%q stderr=%q server=%+v", code, out, errOut, srv)
	}
}

func TestEmbeddingValidationAndStdin(t *testing.T) {
	for _, tc := range []struct {
		name  string
		args  []string
		input string
		want  string
	}{
		{"blank stdin line", nil, "a\n\nb\n", "embedding: text 2 is blank"},
		{"too many args", func() []string {
			o := make([]string, 257)
			for i := range o {
				o[i] = "x"
			}
			return o
		}(), "", "embedding: at most 256 texts per call"},
		{"empty input", nil, "", "embedding: no text given — pass TEXT arguments or one text per stdin line"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := &mediaCLIServer{}
			code, _, errOut := mediaServerRun(t, srv, func(addr string) (int, string, string) {
				return callEmbedding(addr, tc.args, strings.NewReader(tc.input))
			})
			if code != 2 || !strings.Contains(errOut, tc.want) || len(srv.calls) != 0 {
				t.Fatalf("code=%d stderr=%q calls=%v", code, errOut, srv.calls)
			}
		})
	}
	srv := &mediaCLIServer{}
	code, out, _ := mediaServerRun(t, srv, func(addr string) (int, string, string) {
		return callEmbedding(addr, nil, strings.NewReader("alpha\r\nbeta\n"))
	})
	if code != 0 || strings.Join(srv.texts, ",") != "alpha,beta" || out != "{\"model\":\"p/m\",\"vectors\":[[1],[2]]}\n" {
		t.Fatalf("code=%d texts=%v out=%q", code, srv.texts, out)
	}
}
func TestRerankValidationAndJSONOutput(t *testing.T) {
	srv := &mediaCLIServer{}
	code, _, errOut := mediaServerRun(t, srv, func(addr string) (int, string, string) { return callRerank(addr, []string{"--query", "q"}) })
	if code != 2 || !strings.Contains(errOut, "rerank: give at least one --document") || len(srv.calls) != 0 {
		t.Fatalf("code=%d err=%q calls=%v", code, errOut, srv.calls)
	}
	srv = &mediaCLIServer{}
	code, out, _ := mediaServerRun(t, srv, func(addr string) (int, string, string) {
		return callRerank(addr, []string{"--query", "q", "--document", "first", "--document", "second"})
	})
	want := `{"model":"p/m","results":[{"index":1,"score":0.9,"document":"second"},{"index":0,"score":0.2,"document":"first"}]}` + "\n"
	if code != 0 || out != want || srv.query != "q" || strings.Join(srv.documents, ",") != "first,second" {
		t.Fatalf("code=%d out=%q query=%q docs=%v", code, out, srv.query, srv.documents)
	}
}

func TestCreateUsageErrorsDoNotDial(t *testing.T) {
	dir := t.TempDir()
	a := writeMediaTestFile(t, dir, "a.png", []byte("png"))
	b := writeMediaTestFile(t, dir, "b.png", []byte("png"))
	missing := filepath.Join(dir, "missing")
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"tts reference", []string{"--tts", "--prompt", "x", "--reference", a}, "create: --reference does not apply to --tts"},
		{"music multiple refs", []string{"--music", "--prompt", "x", "--reference", a, "--reference", b}, "create: --music takes at most one --reference"},
		{"repeated first frame", []string{"--video", "--prompt", "x", "--first-frame", a, "--first-frame", b}, "create: --first-frame can be given once"},
		{"missing out dir", []string{"--image", "--prompt", "x", "--output-dir", missing}, "create: --output-dir " + missing + " is not an existing directory"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := &mediaCLIServer{}
			code, _, errOut := mediaServerRun(t, srv, func(addr string) (int, string, string) { return callCreate(addr, tc.args) })
			if code != 2 || !strings.Contains(errOut, tc.want) || len(srv.calls) != 0 {
				t.Fatalf("code=%d stderr=%q calls=%v", code, errOut, srv.calls)
			}
		})
	}
}
func TestCreateSavesOutputAndRetriesCollision(t *testing.T) {
	dir := t.TempDir()
	oldNow, oldRandom := mediaNow, mediaRandom
	t.Cleanup(func() { mediaNow, mediaRandom = oldNow, oldRandom })
	mediaNow = func() time.Time { return time.Date(2026, 12, 20, 10, 11, 12, 0, time.FixedZone("JKT", 7*60*60)) }
	first := []byte{0, 0, 0, 1}
	second := []byte{0, 0, 0, 2}
	mediaRandom = bytes.NewReader(append(first, second...))
	existing := filepath.Join(dir, "nusashell-image-20261220-101112-00000001.png")
	if err := os.WriteFile(existing, []byte("keep"), 0644); err != nil {
		t.Fatal(err)
	}
	srv := &mediaCLIServer{body: []byte("generated png")}
	code, out, errOut := mediaServerRun(t, srv, func(addr string) (int, string, string) {
		return callCreate(addr, []string{"--image", "--prompt", "draw", "--output-dir", dir})
	})
	path := filepath.Join(dir, "nusashell-image-20261220-101112-00000002.png")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	keep, _ := os.ReadFile(existing)
	if code != 0 || out != path+"\n" || !strings.Contains(errOut, "model: p/m") || string(data) != "generated png" || string(keep) != "keep" {
		t.Fatalf("code=%d out=%q stderr=%q data=%q existing=%q", code, out, errOut, data, keep)
	}
}
func TestCreateServerErrorWritesNoFile(t *testing.T) {
	dir := t.TempDir()
	srv := &mediaCLIServer{status: 409}
	code, out, errOut := mediaServerRun(t, srv, func(addr string) (int, string, string) {
		return callCreate(addr, []string{"--tts", "--prompt", "say", "--output-dir", dir})
	})
	entries, _ := os.ReadDir(dir)
	if code != 1 || out != "" || !strings.Contains(errOut, "generation refused") || len(entries) != 0 {
		t.Fatalf("code=%d out=%q stderr=%q entries=%v", code, out, errOut, entries)
	}
}
func TestMediaCommandHelp(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  func(*bytes.Buffer, *bytes.Buffer) int
	}{
		{"describe", func(out, errb *bytes.Buffer) int { return Describe([]string{"--help"}, out, errb) }},
		{"embedding", func(out, errb *bytes.Buffer) int {
			return Embedding([]string{"--help"}, strings.NewReader(""), out, errb)
		}},
		{"rerank", func(out, errb *bytes.Buffer) int { return Rerank([]string{"--help"}, out, errb) }},
		{"create", func(out, errb *bytes.Buffer) int { return Create([]string{"--help"}, out, errb) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out, errb bytes.Buffer
			if code := tc.run(&out, &errb); code != 0 || !strings.HasPrefix(out.String(), "Usage: nusashell "+tc.name) || errb.Len() != 0 {
				t.Fatalf("code=%d stdout=%q stderr=%q", code, out.String(), errb.String())
			}
		})
	}
}
