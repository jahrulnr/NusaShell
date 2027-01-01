package server

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// The test binary plays llama-server when it is started as one, so the
// supervisor is tested with a real process on every system.
func TestMain(m *testing.M) {
	if mode := os.Getenv("FAKE_LLAMA"); mode != "" {
		fake(mode)
		return
	}
	os.Exit(m.Run())
}

func fake(mode string) {
	if len(os.Args) > 1 && os.Args[1] == "--help" {
		if mode != "old" {
			fmt.Println("--models-preset PATH  --offline  --no-ui  --sleep-idle-seconds N")
		}
		return
	}
	fs := flag.NewFlagSet("fake", flag.ExitOnError)
	port := fs.String("port", "", "")
	preset := fs.String("models-preset", "", "")
	fs.String("host", "", "")
	fs.String("models-max", "", "")
	fs.Bool("offline", false, "")
	fs.Bool("no-ui", false, "")
	fs.String("sleep-idle-seconds", "", "")
	_ = fs.Parse(os.Args[1:])
	if _, err := os.Stat(*preset); err != nil || os.Getenv("LLAMA_ARG_CTX_SIZE") != "" {
		fmt.Println("0.00.001 E srv start: wrong folder or a foreign setting")
		os.Exit(1)
	}
	if mode == "broken" {
		fmt.Println("0.00.001 E srv start: could not bind the thing")
		fmt.Println("0.00.002 E srv start: exiting")
		os.Exit(1)
	}
	state := "unloaded"
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {})
	mux.HandleFunc("/models", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{
			"id": "m", "status": map[string]any{"value": strings.TrimSuffix(state, "!"), "failed": strings.HasSuffix(state, "!")},
		}}})
	})
	mux.HandleFunc("/models/load", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Println("0.01 I srv load: spawning server instance with name=m on port 41465")
		if mode == "badmodel" {
			fmt.Println("[41465] 0.00.030 E llama_model_load: error loading model: unknown model architecture: 'velociq8'")
			fmt.Println("[41465] 0.00.031 E cmn common_init_: failed to load model")
			state = "unloaded!"
		} else {
			state = "loaded"
		}
		_, _ = w.Write([]byte(`{"success":true}`))
	})
	mux.HandleFunc("/models/unload", func(w http.ResponseWriter, _ *http.Request) {
		state = "unloaded"
		_, _ = w.Write([]byte(`{"success":true}`))
	})
	mux.HandleFunc("/crash", func(http.ResponseWriter, *http.Request) { os.Exit(7) })
	if err := http.ListenAndServe("127.0.0.1:"+*port, mux); err != nil {
		fmt.Println("0.00 E srv bind:", err)
		os.Exit(1)
	}
}

func setup(t *testing.T, mode string) (*Server, dservice.LlamaServerSpec) {
	t.Helper()
	t.Setenv("FAKE_LLAMA", mode)
	t.Setenv("LLAMA_ARG_CTX_SIZE", "1")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	preset := filepath.Join(dir, "models.ini")
	if err := os.WriteFile(preset, []byte("version = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := New(dir)
	s.pause = func(int) time.Duration { return 10 * time.Millisecond }
	t.Cleanup(s.Stop)
	return s, dservice.LlamaServerSpec{Program: self, Preset: preset, APIKey: "secret", IdleSeconds: 300, MaxLoaded: 4}
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("never saw: %s", what)
}

func TestServerLoadsUnloadsAndStops(t *testing.T) {
	s, spec := setup(t, "ok")
	if err := s.Start(spec); err != nil {
		t.Fatal(err)
	}
	st := s.State()
	if st.State != dservice.LlamaServerRunning || st.Port == 0 {
		t.Fatalf("state = %+v", st)
	}
	ctx := context.Background()
	if err := s.Load(ctx, "m"); err != nil {
		t.Fatal(err)
	}
	if loads, err := s.Loads(ctx); err != nil || loads["m"].State != "loaded" {
		t.Fatalf("loads = %v, %v", loads, err)
	}
	if err := s.Unload(ctx, "m"); err != nil {
		t.Fatal(err)
	}
	s.Stop()
	if s.State().State != dservice.LlamaServerOff {
		t.Fatalf("state after Stop = %+v", s.State())
	}
	if _, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(st.Port), time.Second); err == nil {
		t.Fatal("the process still listens after Stop")
	}
	if _, err := os.Stat(s.pidFile()); err == nil {
		t.Fatal("a stopped server is still on record")
	}
	if err := s.Unload(ctx, "m"); err != nil {
		t.Fatalf("unloading from a stopped server = %v", err)
	}
}

// A port someone else holds is not fought over.
func TestServerTakesAnotherPort(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	s, spec := setup(t, "ok")
	spec.Port = l.Addr().(*net.TCPAddr).Port
	if err := s.Start(spec); err != nil {
		t.Fatal(err)
	}
	if got := s.State().Port; got == spec.Port || got == 0 {
		t.Fatalf("port = %d", got)
	}
}

func TestServerComesBackAfterACrash(t *testing.T) {
	s, spec := setup(t, "ok")
	if err := s.Start(spec); err != nil {
		t.Fatal(err)
	}
	first := s.State().Port
	_, _ = http.Get(fmt.Sprintf("http://127.0.0.1:%d/crash", first))
	waitFor(t, "a new running server", func() bool {
		st := s.State()
		return st.State == dservice.LlamaServerRunning && st.Port != first
	})
}

func TestServerGivesUpAndSaysWhy(t *testing.T) {
	s, spec := setup(t, "broken")
	if err := s.Start(spec); err == nil || err.Error() != "could not bind the thing" {
		t.Fatalf("err = %v", err)
	}
	waitFor(t, "the failed state", func() bool { return s.State().State == dservice.LlamaServerFailed })
	if got := s.State().Reason; got != "could not bind the thing" {
		t.Fatalf("reason = %q", got)
	}
	s.Stop()
}

func TestServerRefusesAnOldProgram(t *testing.T) {
	s, spec := setup(t, "old")
	if err := s.Start(spec); err == nil || !strings.Contains(err.Error(), "too old") {
		t.Fatalf("err = %v", err)
	}
}

func TestLoadExplainsABadModel(t *testing.T) {
	s, spec := setup(t, "badmodel")
	if err := s.Start(spec); err != nil {
		t.Fatal(err)
	}
	if err := s.Load(context.Background(), "m"); err == nil || err.Error() != "unknown model architecture: 'velociq8'" {
		t.Fatalf("err = %v", err)
	}
}
