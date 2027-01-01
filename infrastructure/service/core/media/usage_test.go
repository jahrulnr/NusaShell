package coremedia

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// Each provider spells usage its own way; the ledger row reads the same.
func TestReadUsageShapes(t *testing.T) {
	type row struct {
		input, media, cacheRead, cacheWrite, output int
		seconds                                     float64
		searches                                    int
		cost                                        float64 // -1 = not reported
	}
	for name, c := range map[string]struct {
		kind, body string
		want       row
	}{
		"OpenAI embeddings":     {"application/json", `{"data":[],"usage":{"prompt_tokens":8,"total_tokens":8}}`, row{8, 0, 0, 0, 0, 0, 0, -1}},
		"OpenAI images":         {"application/json", `{"usage":{"input_tokens":50,"output_tokens":1056,"total_tokens":1106,"input_tokens_details":{"text_tokens":10,"image_tokens":40}}}`, row{50, 40, 0, 0, 1056, 0, 0, -1}},
		"OpenAI transcription":  {"application/json", `{"text":"hi","usage":{"type":"tokens","input_tokens":14,"output_tokens":5,"input_token_details":{"text_tokens":0,"audio_tokens":14}}}`, row{14, 14, 0, 0, 5, 0, 0, -1}},
		"Whisper duration":      {"application/json", `{"text":"hi","usage":{"type":"duration","seconds":9}}`, row{0, 0, 0, 0, 0, 9, 0, -1}},
		"OpenRouter":            {"application/json", ` {"usage":{"prompt_tokens":10,"completion_tokens":20,"cost":0.04}}`, row{10, 0, 0, 0, 20, 0, 0, 0.04}},
		"OpenRouter free":       {"application/json", `{"usage":{"total_tokens":7,"cost":0}}`, row{7, 0, 0, 0, 0, 0, 0, 0}},
		"OpenRouter rerank":     {"application/json", `{"usage":{"search_units":2,"cost":0.004}}`, row{0, 0, 0, 0, 0, 0, 2, 0.004}},
		"Cohere rerank":         {"application/json", `{"meta":{"billed_units":{"search_units":1}}}`, row{0, 0, 0, 0, 0, 0, 1, -1}},
		"xAI ticks":             {"application/json", `{"usage":{"cost_in_usd_ticks":200000000}}`, row{0, 0, 0, 0, 0, 0, 0, 0.02}},
		"Gemini":                {"application/json", `{"usageMetadata":{"promptTokenCount":30,"candidatesTokenCount":1290,"thoughtsTokenCount":10,"promptTokensDetails":[{"modality":"TEXT","tokenCount":5},{"modality":"AUDIO","tokenCount":25}]}}`, row{30, 25, 0, 0, 1300, 0, 0, -1}},
		"Gemini interactions":   {"application/json", `{"usage":{"total_input_tokens":12,"total_output_tokens":900}}`, row{12, 0, 0, 0, 900, 0, 0, -1}},
		"cached input":          {"application/json", `{"usage":{"prompt_tokens":100,"prompt_tokens_details":{"cached_tokens":60}}}`, row{40, 0, 60, 0, 0, 0, 0, -1}},
		"cache write":           {"application/json", `{"usage":{"prompt_tokens":100,"prompt_tokens_details":{"cached_tokens":60,"cache_write_tokens":30}}}`, row{10, 0, 60, 30, 0, 0, 0, -1}},
		"stream":                {"text/event-stream", "data: {\"choices\":[]}\n\ndata: {\"usage\":{\"prompt_tokens\":3,\"completion_tokens\":4,\"cost\":0.1}}\n\ndata: [DONE]\n\n", row{3, 0, 0, 0, 4, 0, 0, 0.1}},
		"audio bytes":           {"audio/mpeg", "\xff\xf3\x84", row{cost: -1}},
		"no usage":              {"application/json", `{"data":[]}`, row{cost: -1}},
		"usage of another type": {"application/json", `{"usage":"none"}`, row{cost: -1}},
	} {
		t.Run(name, func(t *testing.T) {
			var call valueobject.ModelCall
			readUsage(c.kind, []byte(c.body)).Apply(&call)
			got := row{call.Input, call.MediaInput, call.CacheRead, call.CacheWrite, call.Output, call.Units.Seconds, call.Units.Searches, -1}
			if call.CostUSD != nil {
				got.cost = *call.CostUSD
			}
			if math.Abs(got.cost-c.want.cost) < 1e-12 {
				got.cost = c.want.cost
			}
			if got != c.want {
				t.Fatalf("got %+v, want %+v", got, c.want)
			}
		})
	}
}

// Requests that do work add up; a job's status repeats its total, so only the
// last answer counts.
func TestDoMetersTheWholeCall(t *testing.T) {
	polls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost {
			fmt.Fprint(w, `{"usage":{"prompt_tokens":5}}`)
			return
		}
		polls++
		fmt.Fprintf(w, `{"usage":{"cost":%d}}`, polls)
	}))
	defer srv.Close()
	prov, err := aggregate.NewProvider("p", "", srv.URL, enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	ctx, meter := dservice.WithCallMeter(context.Background())
	c := New(Options{})
	for _, r := range []Request{
		{Method: http.MethodPost, Path: "videos", Body: []byte("1234")}, {Method: http.MethodPost, Path: "videos", Body: []byte("12")},
		{Method: http.MethodGet, Path: "videos/1"}, {Method: http.MethodGet, Path: "videos/1"},
	} {
		if _, err := c.Do(ctx, &prov, "k", r); err != nil {
			t.Fatal(err)
		}
	}
	usage, sent := meter.Usage()
	if *usage.Input != 10 || *usage.CostUSD != 2 || sent != 6 {
		t.Fatalf("usage = %+v after %d bytes, want 10 tokens, cost 2, 6 bytes", usage, sent)
	}
}
