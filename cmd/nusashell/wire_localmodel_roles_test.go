package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	appguard "github.com/jahrulnr/nusashell/application/guard"
	appmedia "github.com/jahrulnr/nusashell/application/media"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoguard "github.com/jahrulnr/nusashell/infrastructure/repository/guard"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
)

// roleCoverage drives every ModelsConfig role at a non-local upstream
// through the composed engine: with the room's project switched on the
// role's real use case must produce zero upstream requests and a refusal;
// with the switch off the same call must reach the upstream at least
// once. Role assignments go through the config file — the same live
// read serve.go's closures and the media roles resolver perform. The
// reflection guard fails when a new role field appears without a func.

type roleUpstream struct {
	srv    *httptest.Server
	url    string
	hits   atomic.Int64
	bodies [][]byte
}

// newRoleUpstream listens on a non-loopback address of this machine so
// the locality rule reads the endpoint as away while the request still
// lands here — the same shape the end-to-end proof uses for its AWAY
// upstream.
func newRoleUpstream(t *testing.T) *roleUpstream {
	t.Helper()
	var ip net.IP
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range addrs {
		ipnet, ok := a.(*net.IPNet)
		if !ok || ipnet.IP.IsLoopback() {
			continue
		}
		if v4 := ipnet.IP.To4(); v4 != nil && v4.IsPrivate() {
			ip = v4
			break
		}
	}
	if ip == nil {
		t.Skip("no non-loopback IPv4 address on this machine")
	}
	u := &roleUpstream{}
	ln, err := net.Listen("tcp", net.JoinHostPort(ip.String(), "0"))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u.hits.Add(1)
		var body [512]byte
		n, _ := r.Body.Read(body[:])
		u.bodies = append(u.bodies, body[:n])
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{
				"message":       map[string]any{"role": "assistant", "content": "pong"},
				"finish_reason": "stop",
			}},
			"usage": map[string]any{"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2},
		})
	}))
	srv.Listener = ln
	srv.Start()
	t.Cleanup(srv.Close)
	u.srv, u.url = srv, srv.URL
	return u
}

func (u *roleUpstream) reset() {
	u.hits.Store(0)
	u.bodies = nil
}

type roleEnv struct {
	eng        *engine
	configPath string
	upstream   *roleUpstream
	projectID  string
	convID     string
	mu         sync.Mutex
}

func (e *roleEnv) ctx() context.Context {
	return service.WithConversationID(context.Background(), e.convID)
}

// role reads one ModelsConfig field from the live config file, the way
// serve.go's role closures do.
func (e *roleEnv) role(key string) config.ModelRole {
	raw, err := os.ReadFile(e.configPath)
	if err != nil {
		return config.ModelRole{}
	}
	cfg, err := config.Validate(raw)
	if err != nil {
		return config.ModelRole{}
	}
	v := reflect.ValueOf(cfg.Models)
	f := v.FieldByName(key)
	if !f.IsValid() {
		return config.ModelRole{}
	}
	return f.Interface().(config.ModelRole)
}

// setRole points one role at provider/model by rewriting the config
// file's models section, leaving every other key untouched.
func (e *roleEnv) setRole(key, provider, model string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	raw, err := os.ReadFile(e.configPath)
	if err != nil {
		panic(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		panic(err)
	}
	models, _ := doc["models"].(map[string]any)
	if models == nil {
		models = map[string]any{}
		doc["models"] = models
	}
	models[key] = map[string]any{"provider": provider, "model": model}
	out, err := json.Marshal(doc)
	if err != nil {
		panic(err)
	}
	if err := os.WriteFile(e.configPath, out, 0o600); err != nil {
		panic(err)
	}
}

func (e *roleEnv) setLocalOnly(on bool) {
	p, err := e.eng.projectRepo.Get(context.Background(), e.projectID)
	if err != nil {
		panic(err)
	}
	p.SetLocalModelsOnly(on)
	if err := e.eng.projectRepo.Update(context.Background(), p, p.UpdatedAt()); err != nil {
		panic(err)
	}
}

func newRoleEnv(t *testing.T) *roleEnv {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	up := newRoleUpstream(t)

	secrets, err := reposecret.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { secrets.Close() })
	cfg := config.NewConfig()
	cfg.Storage.Dir = t.TempDir()
	cfg.Memory.Rerank = true
	configPath := filepath.Join(t.TempDir(), "config.json")
	// The file is what live config reads on every role resolution; it
	// carries the rerank switch the struct copy cannot.
	base := `{"memory":{"rerank":true},"media":{"reading_consent":true}}`
	if err := os.WriteFile(configPath, []byte(base), 0o600); err != nil {
		t.Fatal(err)
	}
	eng := composeTest(t, cfg, secrets, configPath, t.TempDir(), testCredentials{})
	t.Cleanup(func() {
		eng.conversations.Shutdown(context.Background())
		eng.logger.Close()
	})

	// The away provider carries one model of every type a role can name,
	// all resolving to the counting upstream.
	prov, err := aggregate.NewProvider("away", "away", up.url, enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	prov.SetCredential(valueobject.NewAPIKeyCredential("sk-away"))
	prov.DisableStream()
	typed := []struct {
		id  string
		typ enum.ModelType
	}{
		{"text", enum.ModelTypeText},
		{"emb", enum.ModelTypeEmbedding},
		{"rr", enum.ModelTypeRerank},
		{"stt", enum.ModelTypeTranscription},
		{"img", enum.ModelTypeImage},
		{"vid", enum.ModelTypeVideo},
		{"tts", enum.ModelTypeSpeech},
		{"mus", enum.ModelTypeMusic},
		{"dec", enum.ModelTypeDecision},
	}
	models := make([]entity.Model, 0, len(typed))
	for _, m := range typed {
		em, err := entity.NewModel(m.id)
		if err != nil {
			t.Fatal(err)
		}
		em.SetModelType(m.typ)
		if m.typ == enum.ModelTypeMusic {
			em.SetOutputModalities([]enum.Modality{enum.ModalityAudio})
		}
		models = append(models, em)
	}
	prov.SetModels(models)
	if err := eng.providerRepo.Save(context.Background(), &prov); err != nil {
		t.Fatal(err)
	}

	proj, err := aggregate.NewProject("p_on", "on", []string{t.TempDir()}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	proj.SetLocalModelsOnly(true)
	if err := eng.projectRepo.Create(context.Background(), proj); err != nil {
		t.Fatal(err)
	}
	conv, err := aggregate.NewConversation("c_role")
	if err != nil {
		t.Fatal(err)
	}
	if err := conv.SetProject("p_on"); err != nil {
		t.Fatal(err)
	}
	if err := eng.convs.Save(context.Background(), conv); err != nil {
		t.Fatal(err)
	}

	// serve.go wires these after compose; the test wires the same values
	// reading the live config file so each role func's assignment applies.
	env := &roleEnv{eng: eng, configPath: configPath, upstream: up, projectID: "p_on", convID: "c_role"}
	eng.conversations.UseUtility(func() appconversation.UtilityRole {
		r := env.role("Utility")
		return appconversation.UtilityRole{Provider: r.Provider, Model: r.Model, Agent: r.Agent}
	})
	guardModel := func() (string, string) {
		r := env.role("Guard")
		return r.Provider, r.Model
	}
	eng.guard = appguard.New(repoguard.New(eng.db), eng.providerRepo, eng.decision, eng.calls, testCredentials{}, eng.localGate, guardModel, slog.Default())

	return env
}

// roleCases maps each ModelsConfig field to the func that points that
// role at the away provider and runs the role's real use case for the
// switched-on room. Every entry must leave the upstream untouched while
// the project is on and reach it once the project is off.
var roleCases = map[string]func(*roleEnv) error{
	"Utility": func(e *roleEnv) error {
		e.setRole("utility", "away", "text")
		_, err := e.eng.conversations.RunText(e.ctx(), appconversation.TextCall{Task: enum.TextTaskCommitMessage, ConversationID: e.convID, User: "user"})
		return err
	},
	"Embedding": func(e *roleEnv) error {
		e.setRole("embedding", "away", "emb")
		_, _, err := e.eng.media.Embed(e.ctx(), []string{"hello"}, service.EmbedDocument)
		return err
	},
	"Rerank": func(e *roleEnv) error {
		e.setRole("rerank", "away", "rr")
		_, err := e.eng.media.Rerank(e.ctx(), "query", []string{"doc"})
		return err
	},
	"Transcription": func(e *roleEnv) error {
		e.setRole("transcription", "away", "stt")
		_, err := e.eng.media.Transcribe(e.ctx(), service.TranscriptionRequest{
			Audio: service.Media{MediaType: "audio/wav", Data: []byte("RIFF")},
		})
		return err
	},
	"Image": func(e *roleEnv) error {
		e.setRole("image", "away", "img")
		_, err := e.eng.media.GenerateImage(e.ctx(), service.ImageRequest{Prompt: "a cat"})
		return err
	},
	"Video": func(e *roleEnv) error {
		e.setRole("video", "away", "vid")
		_, err := e.eng.media.GenerateVideo(e.ctx(), service.VideoRequest{Prompt: "a cat"}, nil)
		return err
	},
	"Speech": func(e *roleEnv) error {
		e.setRole("speech", "away", "tts")
		_, err := e.eng.media.Speak(e.ctx(), service.SpeechRequest{Text: "hello"})
		return err
	},
	"Music": func(e *roleEnv) error {
		e.setRole("music", "away", "mus")
		_, err := e.eng.media.GenerateMusic(e.ctx(), service.MusicRequest{Prompt: "lofi"})
		return err
	},
	"Vision": func(e *roleEnv) error {
		e.setRole("vision", "away", "text")
		_, err := e.eng.media.Describe(e.ctx(), "", "", appmedia.DescribeRequest{
			Input:  service.Media{MediaType: "image/png", Data: []byte("png")},
			Prompt: "what is this",
		})
		return err
	},
	"Guard": func(e *roleEnv) error {
		e.setRole("guard", "away", "dec")
		d := e.eng.guard.Check(e.ctx(), valueobject.GuardQuery{
			Checkpoint: enum.GuardInput,
			Subject:    "say hi",
		})
		// Check never returns an error — a refused or failed model is a
		// deny. An allow means the away model answered, which the switched
		// project must never permit.
		if d.Verdict == enum.GuardAllow {
			return nil
		}
		return fmt.Errorf("guard verdict %s", d.Verdict)
	},
	// The three room kinds all land on the same text services; their role
	// picks the provider/model a new room binds at creation (serve.go),
	// and every bound call passes the same admission. The func resolves
	// the role the way room creation does, then runs a real model call
	// for the room through the one-shot runner with the role's model named.
	"Threads": func(e *roleEnv) error {
		e.setRole("threads", "away", "text")
		r := e.role("Threads")
		_, err := e.eng.conversations.RunText(e.ctx(), appconversation.TextCall{Task: enum.TextTaskHello, ConversationID: e.convID, User: "user",
			Target: &appconversation.TextTarget{Provider: r.Provider, Model: r.Model}})
		return err
	},
	"Chat": func(e *roleEnv) error {
		e.setRole("chat", "away", "text")
		r := e.role("Chat")
		_, err := e.eng.conversations.RunText(e.ctx(), appconversation.TextCall{Task: enum.TextTaskHello, ConversationID: e.convID, User: "user",
			Target: &appconversation.TextTarget{Provider: r.Provider, Model: r.Model}})
		return err
	},
}

func TestEveryModelRoleRefusesAwayProviderInLocalOnlyProject(t *testing.T) {
	env := newRoleEnv(t)

	// A field without a func fails: every ModelsConfig role must appear,
	// and every func must name a real field.
	fields := reflect.TypeFor[config.ModelsConfig]()
	var names []string
	for field := range fields.Fields() {
		names = append(names, field.Name)
	}
	sort.Strings(names)
	for _, name := range names {
		if _, ok := roleCases[name]; !ok {
			t.Errorf("ModelsConfig.%s has no coverage func", name)
		}
	}
	for name := range roleCases {
		found := false
		for field := range fields.Fields() {
			if field.Name == name {
				found = true
			}
		}
		if !found {
			t.Errorf("roleCases has %q, not a ModelsConfig field", name)
		}
	}

	for _, name := range names {
		run, ok := roleCases[name]
		if !ok {
			continue
		}
		t.Run(name, func(t *testing.T) {
			env.setLocalOnly(true)
			env.upstream.reset()
			err := run(env)
			if err == nil {
				t.Errorf("switched on: use case succeeded, want refusal")
			}
			if hits := env.upstream.hits.Load(); hits != 0 {
				t.Errorf("switched on: away upstream saw %d requests, want 0", hits)
			}

			env.setLocalOnly(false)
			env.upstream.reset()
			if err := run(env); err != nil {
				t.Logf("switched off: use case error (request count still decisive): %v", err)
			}
			if hits := env.upstream.hits.Load(); hits < 1 {
				t.Errorf("switched off: away upstream saw %d requests, want >=1", hits)
			}
			env.setLocalOnly(true)
		})
	}
}
