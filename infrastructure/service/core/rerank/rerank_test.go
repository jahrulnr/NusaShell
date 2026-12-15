package corerank

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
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

// The request is the OpenRouter rerank shape, posted to the endpoint's rerank
// path with the key as a bearer token. Scores come back in document order
// whatever order the host answers in, and an echoed document is ignored.
func TestRerankPostsTheOpenRouterShape(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/rerank" || r.Header.Get("Authorization") != "Bearer k" {
			t.Errorf("%s %s auth %q", r.Method, r.URL.Path, r.Header.Get("Authorization"))
		}
		if want := `{"model":"cohere/rerank-4","query":"q","documents":["alpha","beta"],"top_n":2}`; string(raw) != want {
			t.Errorf("body = %s, want %s", raw, want)
		}
		fmt.Fprint(w, `{"results":[{"index":1,"relevance_score":0.2,"document":{"text":"beta"}},{"index":0,"relevance_score":3.7}],"usage":{"cost":0}}`)
	}))
	defer srv.Close()
	scores, err := New(coremedia.New(coremedia.Options{})).Rerank(context.Background(),
		provider(t, srv.URL+"/api/v1", enum.StyleResponses), "k", model("cohere/rerank-4"), "q", []string{"alpha", "beta"})
	if err != nil {
		t.Fatal(err)
	}
	// Scores are the provider's values, kept as given: 3.7 is not a probability.
	if !reflect.DeepEqual(scores, []float64{3.7, 0.2}) {
		t.Fatalf("scores = %v, want them in document order", scores)
	}
}

// An OpenAI-compatible completion surface posts to its own /rerank path too.
func TestRerankFollowsCompatibleHosts(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/rerank" {
			t.Errorf("path = %s", r.URL.Path)
		}
		fmt.Fprint(w, `{"results":[{"index":0,"relevance_score":-1.5}]}`)
	}))
	defer srv.Close()
	scores, err := New(coremedia.New(coremedia.Options{})).Rerank(context.Background(),
		provider(t, srv.URL+"/v1", enum.StyleCompletion), "k", model("m"), "q", []string{"alpha"})
	if err != nil || !reflect.DeepEqual(scores, []float64{-1.5}) {
		t.Fatalf("%v %v", scores, err)
	}
}

// An answer that does not score every document exactly once is refused, not
// guessed at, and so is one the decoder cannot read.
func TestRerankRejectsAnswersThatDoNotScoreEveryDocument(t *testing.T) {
	for name, body := range map[string]string{
		"nothing answered":        `{}`,
		"too few":                 `{"results":[{"index":0,"relevance_score":0.5}]}`,
		"too many":                `{"results":[{"index":0,"relevance_score":0.5},{"index":1,"relevance_score":0.4},{"index":1,"relevance_score":0.3}]}`,
		"no index":                `{"results":[{"relevance_score":0.5},{"index":1,"relevance_score":0.4}]}`,
		"null index":              `{"results":[{"index":null,"relevance_score":0.5},{"index":1,"relevance_score":0.4}]}`,
		"fractional index":        `{"results":[{"index":0.5,"relevance_score":0.5},{"index":1,"relevance_score":0.4}]}`,
		"index out of range":      `{"results":[{"index":0,"relevance_score":0.5},{"index":2,"relevance_score":0.4}]}`,
		"negative index":          `{"results":[{"index":-1,"relevance_score":0.5},{"index":1,"relevance_score":0.4}]}`,
		"repeated index":          `{"results":[{"index":1,"relevance_score":0.5},{"index":1,"relevance_score":0.4}]}`,
		"no score":                `{"results":[{"index":0},{"index":1,"relevance_score":0.4}]}`,
		"null score":              `{"results":[{"index":0,"relevance_score":null},{"index":1,"relevance_score":0.4}]}`,
		"text score":              `{"results":[{"index":0,"relevance_score":"0.5"},{"index":1,"relevance_score":0.4}]}`,
		"score past float range":  `{"results":[{"index":0,"relevance_score":1e400},{"index":1,"relevance_score":0.4}]}`,
		"NaN score":               `{"results":[{"index":0,"relevance_score":NaN},{"index":1,"relevance_score":0.4}]}`,
		"scores without results":  `{"scores":[0.5,0.4]}`,
		"not JSON":                `<html>bad gateway</html>`,
		"error envelope in a 200": `{"error":{"message":"no such model","code":404}}`,
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprint(w, body)
			}))
			defer srv.Close()
			scores, err := New(coremedia.New(coremedia.Options{})).Rerank(context.Background(),
				provider(t, srv.URL+"/v1", enum.StyleResponses), "k", model("m"), "q", []string{"alpha", "beta"})
			if err == nil {
				t.Fatalf("accepted %s as scores %v", body, scores)
			}
		})
	}
}

// A surface with no rerank endpoint is refused before anything is sent:
// Anthropic's own API and a generateContent base. A messages text wire on
// an OpenAI-compatible host still has the surface — the style chose only
// the text path — and so does a model pinned to messages there.
func TestRerankRefusesSurfacesWithoutARerankEndpoint(t *testing.T) {
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		fmt.Fprint(w, `{"results":[{"index":0,"relevance_score":0.5}]}`)
	}))
	defer srv.Close()
	svc := New(coremedia.New(coremedia.Options{}))
	for _, p := range []*aggregate.Provider{
		provider(t, "https://api.anthropic.com/v1", enum.StyleMessages),
		provider(t, srv.URL+"/v1", enum.StyleGenerateContent),
	} {
		if _, err := svc.Rerank(context.Background(), p, "k", model("m"), "q", []string{"a"}); apperror.As(err).StatusCode() != 400 {
			t.Fatalf("%s %s: %v", p.Endpoint(), p.Style(), err)
		}
	}
	if requests != 0 {
		t.Fatalf("refused surfaces still sent %d requests", requests)
	}
	if _, err := svc.Rerank(context.Background(), provider(t, srv.URL+"/v1", enum.StyleMessages), "k", model("m"), "q", []string{"a"}); err != nil || requests != 1 {
		t.Fatalf("messages on an OpenAI-compatible host: %v, requests %d", err, requests)
	}
	pinned := model("m")
	pinned.SetStyle(enum.StyleMessages)
	if _, err := svc.Rerank(context.Background(), provider(t, srv.URL+"/v1", enum.StyleResponses), "k", pinned, "q", []string{"a"}); err != nil || requests != 2 {
		t.Fatalf("pinned to messages: %v, requests %d", err, requests)
	}
}

// A rejected credential surfaces as the status the provider answered.
func TestRerankReportsARejectedKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, `{"error":{"message":"invalid key"}}`)
	}))
	defer srv.Close()
	_, err := New(coremedia.New(coremedia.Options{})).Rerank(context.Background(),
		provider(t, srv.URL+"/v1", enum.StyleResponses), "k", model("m"), "q", []string{"a", "b"})
	if apperror.As(err).StatusCode() != 401 {
		t.Fatalf("status = %d, %v", apperror.As(err).StatusCode(), err)
	}
}
