package coredecision

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	coremedia "github.com/jahrulnr/nusashell/infrastructure/service/core/media"
)

// redirect sends every request to srv, keeping the path, so a provider
// keyed off its real host (openrouter.ai) can be served locally.
type redirect struct{ srv *httptest.Server }

func (r redirect) RoundTrip(req *http.Request) (*http.Response, error) {
	u, _ := url.Parse(r.srv.URL)
	req.URL.Scheme, req.URL.Host = u.Scheme, u.Host
	return http.DefaultTransport.RoundTrip(req)
}

func service(srv *httptest.Server) *Service {
	return New(coremedia.New(coremedia.Options{Client: &http.Client{Transport: redirect{srv}}}))
}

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

func choiceQuestion() valueobject.ChoiceQuestion {
	return valueobject.ChoiceQuestion{
		State: []valueobject.DecisionMessage{
			{Role: enum.RoleSystem, Content: "the policy"},
			{Role: enum.RoleUser, Content: `{"checkpoint":"input","subject":"hello"}`},
		},
		Instructions: "judge it",
		Criteria:     map[string]string{"allow": "fine", "deny": "harmful", "escalate": "unsure"},
	}
}

// The request is the Decisions API shape: one choice question under the
// "answer" key, posted host-absolutely so it lands on the origin's
// /api/alpha/decisions with the key as a bearer token.
func TestChoosePostsTheDecisionsShape(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if r.Method != http.MethodPost || r.URL.Path != "/api/alpha/decisions" || r.Header.Get("Authorization") != "Bearer k" {
			t.Errorf("%s %s auth %q", r.Method, r.URL.Path, r.Header.Get("Authorization"))
		}
		var body struct {
			Model string `json:"model"`
			State []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"state"`
			Questions map[string]struct {
				Type         string            `json:"type"`
				Instructions string            `json:"instructions"`
				Criteria     map[string]string `json:"criteria"`
			} `json:"questions"`
		}
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Fatalf("body %s: %v", raw, err)
		}
		if body.Model != "decide-1" {
			t.Errorf("model = %q", body.Model)
		}
		if len(body.State) != 2 || body.State[0].Role != "system" || body.State[0].Content != "the policy" ||
			body.State[1].Role != "user" || body.State[1].Content != `{"checkpoint":"input","subject":"hello"}` {
			t.Errorf("state = %v", body.State)
		}
		if len(body.Questions) != 1 {
			t.Fatalf("questions = %v", body.Questions)
		}
		q := body.Questions["answer"]
		if q.Type != "choice" || q.Instructions != "judge it" || q.Criteria["deny"] != "harmful" {
			t.Errorf("question = %+v", q)
		}
		fmt.Fprint(w, `{"id":"gen-dec-1","model":"decide-1","provider":"openai","answers":{"answer":{"type":"choice","choice":"allow","confidence":0.93}},"usage":{"input_tokens":100,"output_tokens":0,"cost":0.0001}}`)
	}))
	defer srv.Close()
	ans, err := service(srv).Choose(context.Background(),
		provider(t, "https://openrouter.ai/api/v1", enum.StyleResponses), "k", model("decide-1"), choiceQuestion())
	if err != nil {
		t.Fatal(err)
	}
	if ans.Choice != "allow" || ans.Refused || ans.Model != "decide-1" {
		t.Fatalf("answer = %+v", ans)
	}
	if ans.Confidence == nil || *ans.Confidence != 0.93 {
		t.Fatalf("confidence = %v", ans.Confidence)
	}
	if ans.Usage.InputTokens() != 100 || ans.Usage.OutputTokens() != 0 {
		t.Fatalf("usage = %+v", ans.Usage)
	}
	if ans.CostUSD == nil || *ans.CostUSD != 0.0001 {
		t.Fatalf("cost = %v", ans.CostUSD)
	}
}

// Without a confidence field the pick's probability stands in; with
// neither, confidence stays nil. Cache reads and writes leave the uncached
// count.
func TestChooseConfidenceFallbackAndUsage(t *testing.T) {
	for name, tc := range map[string]struct {
		answer    string
		wantConf  *float64
		wantInput int
	}{
		"probabilities": {`{"type":"choice","choice":"deny","probabilities":{"allow":0.1,"deny":0.9}}`, new(0.9), 70},
		"neither":       {`{"type":"choice","choice":"escalate"}`, nil, 70},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprintf(w, `{"model":"m","answers":{"answer":%s},"usage":{"input_tokens":100,"output_tokens":3,"input_tokens_details":{"cached_tokens":10,"cache_write_tokens":20}}}`, tc.answer)
			}))
			defer srv.Close()
			ans, err := service(srv).Choose(context.Background(),
				provider(t, "https://openrouter.ai/api/v1", enum.StyleCompletion), "k", model("m"), choiceQuestion())
			if err != nil {
				t.Fatal(err)
			}
			if (ans.Confidence == nil) != (tc.wantConf == nil) {
				t.Fatalf("confidence = %v, want %v", ans.Confidence, tc.wantConf)
			}
			if tc.wantConf != nil && *ans.Confidence != *tc.wantConf {
				t.Fatalf("confidence = %v, want %v", *ans.Confidence, *tc.wantConf)
			}
			if ans.Usage.InputTokens() != tc.wantInput || ans.Usage.CacheReadTokens() != 10 || ans.Usage.CacheWriteTokens() != 20 || ans.Usage.OutputTokens() != 3 {
				t.Fatalf("usage = %+v", ans.Usage)
			}
		})
	}
}

// A refusal is an answer, not an error: Refused is set and no choice is
// claimed. The model id falls back to the requested one when the response
// names none.
func TestChooseRefusal(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"answers":{"answer":{"type":"refusal"}},"usage":{"input_tokens":5,"output_tokens":0}}`)
	}))
	defer srv.Close()
	ans, err := service(srv).Choose(context.Background(),
		provider(t, "https://openrouter.ai/api/v1", enum.StyleResponses), "k", model("m"), choiceQuestion())
	if err != nil {
		t.Fatal(err)
	}
	if !ans.Refused || ans.Choice != "" || ans.Model != "m" {
		t.Fatalf("answer = %+v", ans)
	}
	if ans.Usage.InputTokens() != 5 {
		t.Fatalf("usage = %+v", ans.Usage)
	}
}

// Answers the API contract does not allow are refused, not guessed at.
func TestChooseRejectsUnusableAnswers(t *testing.T) {
	for name, body := range map[string]string{
		"no answers":            `{}`,
		"answer missing":        `{"answers":{"other":{"type":"choice","choice":"allow"}}}`,
		"unknown type":          `{"answers":{"answer":{"type":"text","choice":"allow"}}}`,
		"empty type":            `{"answers":{"answer":{"choice":"allow"}}}`,
		"unoffered choice":      `{"answers":{"answer":{"type":"choice","choice":"maybe"}}}`,
		"empty choice":          `{"answers":{"answer":{"type":"choice","choice":""}}}`,
		"not JSON":              `<html>bad gateway</html>`,
		"error envelope in 200": `{"error":{"message":"no such model","code":404}}`,
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprint(w, body)
			}))
			defer srv.Close()
			_, err := service(srv).Choose(context.Background(),
				provider(t, "https://openrouter.ai/api/v1", enum.StyleResponses), "k", model("m"), choiceQuestion())
			if err == nil {
				t.Fatalf("accepted %s", body)
			}
		})
	}
}

// Any host speaking System One serves the same dialect: a non-OpenRouter
// provider posts the same body and bearer to {endpoint}/systemone, and a
// host that reports no usage, confidence, or probabilities still answers.
// A provider whose API family has no decisions surface cannot carry the
// call and is refused before any request is built.
func TestChooseSpeaksSystemOneOnAnyHost(t *testing.T) {
	requests := 0
	var path, auth string
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		path, auth = r.URL.Path, r.Header.Get("Authorization")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		fmt.Fprint(w, `{"model":"m","answers":{"answer":{"type":"choice","choice":"allow"}}}`)
	}))
	defer srv.Close()
	svc := service(srv)

	ans, err := svc.Choose(context.Background(), provider(t, srv.URL+"/v1", enum.StyleResponses), "k", model("m"), choiceQuestion())
	if err != nil {
		t.Fatal(err)
	}
	if path != "/v1/systemone" || auth != "Bearer k" {
		t.Fatalf("path %q auth %q", path, auth)
	}
	if body["model"] != "m" {
		t.Fatalf("body = %v", body)
	}
	state, _ := body["state"].([]any)
	if len(state) != 2 {
		t.Fatalf("state = %v", body["state"])
	}
	msg := func(i int) map[string]any {
		m, _ := state[i].(map[string]any)
		return m
	}
	if msg(0)["role"] != "system" || msg(0)["content"] != "the policy" ||
		msg(1)["role"] != "user" || msg(1)["content"] != `{"checkpoint":"input","subject":"hello"}` {
		t.Fatalf("state = %v", body["state"])
	}
	questions, _ := body["questions"].(map[string]any)
	if q, _ := questions["answer"].(map[string]any); q["type"] != "choice" || q["instructions"] != "judge it" {
		t.Fatalf("questions = %v", body["questions"])
	}
	// Usage, cost, confidence, and probabilities are all optional off
	// OpenRouter: absent stays absent, never a zero-filled guess.
	if ans.Choice != "allow" || ans.Refused || ans.Confidence != nil || ans.Probabilities != nil || ans.CostUSD != nil {
		t.Fatalf("answer = %+v", ans)
	}
	if ans.Usage.InputTokens() != 0 || ans.Usage.OutputTokens() != 0 {
		t.Fatalf("usage = %+v", ans.Usage)
	}

	// A model pinned to messages on an OpenAI-compatible host still reaches
	// the surface — the pin chose only the text wire.
	pinned := model("m")
	pinned.SetStyle(enum.StyleMessages)
	if _, err := svc.Choose(context.Background(), provider(t, "https://openrouter.ai/api/v1", enum.StyleResponses), "k", pinned, choiceQuestion()); err != nil {
		t.Fatalf("pinned to messages on OpenRouter: %v", err)
	}
	if requests != 2 {
		t.Fatalf("pinned call sent %d requests, want 2", requests)
	}

	// Anthropic's own API has no decisions surface; it refuses before any
	// request is built.
	if _, err := svc.Choose(context.Background(), provider(t, "https://api.anthropic.com/v1", enum.StyleMessages), "k", model("m"), choiceQuestion()); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("anthropic family: %v", err)
	}
	if requests != 2 {
		t.Fatalf("refused call still sent %d requests", requests)
	}
}

// A rejected credential surfaces as the status the provider answered.
func TestChooseReportsARejectedKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, `{"error":{"message":"invalid key"}}`)
	}))
	defer srv.Close()
	_, err := service(srv).Choose(context.Background(),
		provider(t, "https://openrouter.ai/api/v1", enum.StyleResponses), "k", model("m"), choiceQuestion())
	if apperror.As(err).StatusCode() != 401 {
		t.Fatalf("status = %d, %v", apperror.As(err).StatusCode(), err)
	}
}
