package forwarding

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

func probeProvider(t *testing.T, endpoint string) *aggregate.Provider {
	t.Helper()
	p, err := aggregate.NewProvider("p", "p", endpoint, enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	return &p
}

func TestForwards(t *testing.T) {
	model, err := entity.NewModel("qwen3:32b")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name    string
		handler http.HandlerFunc
		want    bool
		wantErr bool
	}{
		{"ollama local model", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"remote_host":"","remote_model":""}`))
		}, false, false},
		{"remote_host after rename", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"remote_host":"ollama.com","remote_model":"qwen3:32b"}`))
		}, true, false},
		{"remote_model only", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"remote_model":"gpt-5"}`))
		}, true, false},
		{"404", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
		}, false, false},
		{"200 without the fields", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"name":"qwen3:32b","size":1}`))
		}, false, false},
		{"200 non-JSON", func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`not json`))
		}, false, false},
		{"redirect not followed", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "http://127.0.0.1:1/elsewhere", http.StatusFound)
		}, false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv := httptest.NewServer(c.handler)
			defer srv.Close()
			p := New(2 * time.Second)
			got, err := p.Forwards(context.Background(), probeProvider(t, srv.URL), model)
			if c.wantErr {
				if err == nil {
					t.Fatal("want error")
				}
				return
			}
			if err != nil {
				t.Fatalf("err = %v", err)
			}
			if got != c.want {
				t.Fatalf("Forwards = %v, want %v", got, c.want)
			}
		})
	}
}

func TestForwardsConnectionRefused(t *testing.T) {
	// Port 1 refuses immediately on loopback.
	p := New(500 * time.Millisecond)
	model, _ := entity.NewModel("m")
	_, err := p.Forwards(context.Background(), probeProvider(t, "http://127.0.0.1:1"), model)
	if err == nil {
		t.Fatal("a dead server must answer with an error, not a verdict")
	}
}

func TestForwardsSlowServer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
		w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	p := New(50 * time.Millisecond)
	model, _ := entity.NewModel("m")
	_, err := p.Forwards(context.Background(), probeProvider(t, srv.URL), model)
	if err == nil {
		t.Fatal("a server past the timeout must answer with an error")
	}
}
