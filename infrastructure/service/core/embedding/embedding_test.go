package coreembedding

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	coremedia "github.com/jahrulnr/nusashell/infrastructure/service/core/media"
)

func provider(t *testing.T, endpoint string, style enum.Style) *aggregate.Provider {
	t.Helper()
	p, err := aggregate.NewProvider("p", "", endpoint, style)
	if err != nil {
		t.Fatal(err)
	}
	p.SetCredential(valueobject.NewAPIKeyCredential("k"))
	return &p
}

func model(id string) entity.Model {
	m, _ := entity.NewModel(id)
	return m
}

// Batches split at maxBatch and answers land by index, whatever order the
// host sends them in. OpenAI itself gets no input_type.
func TestRESTBatchesAndOrdersByIndex(t *testing.T) {
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		var body struct {
			Input     []string `json:"input"`
			InputType *string  `json:"input_type"`
			Format    string   `json:"encoding_format"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if r.URL.Path != "/v1/embeddings" || body.InputType != nil || body.Format != "float" || len(body.Input) > maxBatch {
			t.Errorf("%s %+v", r.URL.Path, body)
		}
		var data []string
		for i, v := range slices.Backward(body.Input) { // reversed on purpose
			var n int
			fmt.Sscanf(v, "t%d", &n)
			data = append(data, fmt.Sprintf(`{"index":%d,"embedding":[%d,1]}`, i, n))
		}
		fmt.Fprintf(w, `{"data":[%s]}`, strings.Join(data, ","))
	}))
	defer srv.Close()
	texts := make([]string, maxBatch+3)
	for i := range texts {
		texts[i] = fmt.Sprintf("t%d", i)
	}
	got, err := New(coremedia.New(coremedia.Options{})).Embed(context.Background(), provider(t, srv.URL+"/v1", enum.StyleResponses), "k",
		model("text-embedding-3-small"), texts, dservice.EmbedDocument)
	if err != nil {
		t.Fatal(err)
	}
	if requests != 2 || len(got) != len(texts) {
		t.Fatalf("requests=%d vectors=%d", requests, len(got))
	}
	for i, v := range got {
		if v[0] != float32(i) {
			t.Fatalf("vector %d = %v", i, v)
		}
	}
}

func TestRESTRejectsShortAnswer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":[{"index":0,"embedding":[1]}]}`)
	}))
	defer srv.Close()
	_, err := New(coremedia.New(coremedia.Options{})).Embed(context.Background(), provider(t, srv.URL+"/v1", enum.StyleResponses), "k",
		model("e"), []string{"a", "b"}, dservice.EmbedQuery)
	if err == nil {
		t.Fatal("a short answer was accepted")
	}
}

func TestGeminiAsksForTheTask(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Requests []struct {
				Model    string `json:"model"`
				TaskType string `json:"taskType"`
			} `json:"requests"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if !strings.HasSuffix(r.URL.Path, "/models/gemini-embedding-001:batchEmbedContents") || len(body.Requests) != 1 ||
			body.Requests[0].TaskType != "RETRIEVAL_QUERY" || body.Requests[0].Model != "models/gemini-embedding-001" {
			t.Errorf("%s %+v", r.URL.Path, body)
		}
		fmt.Fprint(w, `{"embeddings":[{"values":[0.5,0.25]}]}`)
	}))
	defer srv.Close()
	got, err := New(coremedia.New(coremedia.Options{})).Embed(context.Background(), provider(t, srv.URL+"/v1beta", enum.StyleGenerateContent), "k",
		model("gemini-embedding-001"), []string{"q"}, dservice.EmbedQuery)
	if err != nil || len(got) != 1 || got[0][1] != 0.25 {
		t.Fatalf("%v %v", got, err)
	}
}

// A model that reads less than it is given gets the texts cut, with its
// marker kept in front, instead of losing the whole batch.
func TestLocalModelGetsMarkersAndShorterTexts(t *testing.T) {
	var last []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Input []string `json:"input"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		last = body.Input
		for _, text := range body.Input {
			if len(text) > 500 {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"code":400,"message":"input (900 tokens) is too large to process. increase the physical batch size (current batch size: 512)","type":"invalid_request_error"}}`))
				return
			}
		}
		_, _ = w.Write([]byte(`{"data":[{"index":0,"embedding":[1]},{"index":1,"embedding":[2]}]}`))
	}))
	defer srv.Close()
	m := model("akal")
	m.SetOptionalContent("embedding.query_prefix", "query: ")
	m.SetOptionalContent("embedding.passage_prefix", "passage: ")
	s := New(coremedia.New(coremedia.Options{}))
	got, err := s.Embed(context.Background(), provider(t, srv.URL+"/v1", enum.StyleCompletion), "k", m, []string{"pendek", strings.Repeat("é", 800)}, dservice.EmbedDocument)
	if err != nil || len(got) != 2 {
		t.Fatalf("vectors = %v, %v", got, err)
	}
	if last[0] != "passage: pendek" || !strings.HasPrefix(last[1], "passage: é") || len(last[1]) > 500 || !strings.HasSuffix(last[1], "é") {
		t.Fatalf("sent %q and %d bytes", last[0], len(last[1]))
	}
}
