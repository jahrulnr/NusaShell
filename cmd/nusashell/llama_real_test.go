package main

import (
	"context"
	"errors"
	"math"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	appllama "github.com/jahrulnr/nusashell/application/llama"
	appprovider "github.com/jahrulnr/nusashell/application/provider"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/llama/hub"
	"github.com/jahrulnr/nusashell/infrastructure/llama/machine"
	"github.com/jahrulnr/nusashell/infrastructure/llama/models"
	"github.com/jahrulnr/nusashell/infrastructure/llama/neighbour"
	"github.com/jahrulnr/nusashell/infrastructure/llama/runtimes"
	"github.com/jahrulnr/nusashell/infrastructure/llama/server"
	repoprovider "github.com/jahrulnr/nusashell/infrastructure/repository/provider"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
	coredecision "github.com/jahrulnr/nusashell/infrastructure/service/core/decision"
	coreembedding "github.com/jahrulnr/nusashell/infrastructure/service/core/embedding"
	coremedia "github.com/jahrulnr/nusashell/infrastructure/service/core/media"
	corererank "github.com/jahrulnr/nusashell/infrastructure/service/core/rerank"
	corespeech "github.com/jahrulnr/nusashell/infrastructure/service/core/speech"
	coretext "github.com/jahrulnr/nusashell/infrastructure/service/core/text"
	corecompletion "github.com/jahrulnr/nusashell/infrastructure/service/core/text/completion"
	coretranscription "github.com/jahrulnr/nusashell/infrastructure/service/core/transcription"
)

// needsInternet skips a test that downloads from GitHub and Hugging Face.
// The llama workflow runs these on Linux, Windows, and macOS.
func needsInternet(t *testing.T) {
	t.Helper()
	if os.Getenv("NUSASHELL_LLAMA_REAL") == "" {
		t.Skip("set NUSASHELL_LLAMA_REAL=1 to download llama.cpp and models")
	}
}

// Every suggested model must still be where the list says, as large as the
// list says: a file that is renamed or withdrawn shows here first.
func TestSuggestedModelsAreOnHuggingFace(t *testing.T) {
	needsInternet(t)
	h := hub.New("")
	for _, p := range dservice.LlamaPicks {
		t.Run(p.Label, func(t *testing.T) {
			repo, err := h.Repo(t.Context(), p.Repo)
			if err != nil {
				t.Fatal(err)
			}
			if repo.Gated {
				t.Error("it asks for an account now")
			}
			var size int64
			for _, v := range dservice.LlamaVariants(repo.Files) {
				if strings.EqualFold(v.Quant, p.Quant) {
					size = v.SizeBytes()
				}
			}
			if size == 0 {
				t.Fatalf("no %s among %+v", p.Quant, repo.Files)
			}
			if off := math.Abs(float64(size-p.SizeBytes)) / float64(size); off > 0.02 {
				t.Errorf("%d bytes, the list says %d", size, p.SizeBytes)
			}
			if _, err := h.Repo(t.Context(), p.Page); err != nil {
				t.Errorf("its page %s: %v", p.Page, err)
			}
		})
	}
}

type noRoles struct{}

func (noRoles) All() (map[string]appllama.Assignment, error) {
	return map[string]appllama.Assignment{}, nil
}
func (noRoles) Assign(string, string, string) error { return nil }

// TestLocalModelsDoTheirJob installs llama.cpp and every suggestion for
// a helper job, then asks each one through the adapter the app uses.
func TestLocalModelsDoTheirJob(t *testing.T) {
	needsInternet(t)
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Minute)
	defer cancel()
	dir := t.TempDir()
	secrets, err := reposecret.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = secrets.Close() })
	providers := appprovider.New(repoprovider.NewProviderRepository(dir, secrets), secrets, nil, nil, nil, nil, nil)
	rec := llamaProvider{providers}
	srv := server.New(dir)
	rt := runtimes.New(dir)
	store := models.New(dir)
	app := appllama.New(appllama.Deps{
		Runtimes: rt, Models: store, Server: srv, Hub: hub.New(""), Machine: machine.New(dir),
		Provider: rec, Roles: noRoles{}, Neighbours: neighbour.Find, LocalFile: models.LocalFile,
		NoDevice: func(err error) bool { return errors.Is(err, runtimes.ErrNoDevice) }, BuildLog: runtimes.BuildLog,
		Settings: func() appllama.Settings { return appllama.Settings{Enabled: true, IdleMinutes: 5} },
	})
	t.Cleanup(app.Shutdown)

	// A finished job leaves the list; a failed one stays there.
	wait := func(t *testing.T, j appllama.Job) {
		t.Helper()
		for {
			st, err := app.Status(ctx)
			if err != nil {
				t.Fatal(err)
			}
			i := slices.IndexFunc(st.Jobs, func(now appllama.Job) bool { return now.ID == j.ID })
			if i < 0 {
				return
			}
			if now := st.Jobs[i]; now.Phase == dservice.LlamaPhaseFailed {
				t.Fatalf("%s: %s\n%s", now.Label, now.Error, app.Log())
			}
			if ctx.Err() != nil {
				t.Fatalf("still %+v\n%s", st.Jobs, app.Log())
			}
			time.Sleep(500 * time.Millisecond)
		}
	}
	install := func(t *testing.T, repo, quant string, kind dservice.LlamaKind) string {
		t.Helper()
		j, err := app.InstallModel(ctx, appllama.InstallRequest{Repo: repo, Quant: quant, Kind: string(kind), Force: true})
		if err != nil {
			t.Fatal(err)
		}
		began := time.Now()
		wait(t, j)
		t.Logf("%s in %s", repo, time.Since(began).Round(time.Second))
		return j.Target
	}
	// each runs fn with every suggestion of a kind, installed and named by
	// its own file as what it is suggested for.
	each := func(t *testing.T, kind dservice.LlamaKind, fn func(t *testing.T, id string)) {
		t.Helper()
		for _, p := range dservice.LlamaPicks {
			if p.Kind != kind {
				continue
			}
			t.Run(p.Label, func(t *testing.T) {
				id := install(t, p.Repo, p.Quant, kind)
				if m, _ := store.Get(id); m.Kind != kind {
					t.Errorf("its file says it is for %s", m.Kind)
				}
				fn(t, id)
			})
		}
	}
	// target is the provider and model an adapter is called with.
	target := func(t *testing.T, id string) (*aggregate.Provider, entity.Model) {
		t.Helper()
		info, err := providers.Get(ctx, dservice.LlamaProviderID)
		if err != nil {
			t.Fatal(err)
		}
		prov, err := aggregate.NewProvider(info.ID, info.Name, info.Endpoint, enum.StyleCompletion)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range info.Models {
			if m.ID() == id {
				return &prov, m
			}
		}
		t.Fatalf("%s is not in the provider: %+v", id, info.Models)
		return nil, entity.Model{}
	}
	key, _ := rec.Key(ctx)
	media := coremedia.New(coremedia.Options{})

	st, err := app.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("machine: %+v", st.Machine)

	each(t, dservice.LlamaEmbedding, func(t *testing.T, id string) {
		prov, m := target(t, id)
		embed := coreembedding.New(media)
		q, err := embed.Embed(ctx, prov, key, m, []string{"cara memasak nasi goreng"}, dservice.EmbedQuery)
		if err != nil {
			t.Fatal(err)
		}
		long := strings.Repeat("Tumis bawang, masukkan nasi dan kecap, lalu aduk sampai harum. ", 200)
		docs, err := embed.Embed(ctx, prov, key, m, []string{"Resep nasi goreng: tumis bumbu, masukkan nasi.", "The printer is out of paper.", long}, dservice.EmbedDocument)
		if err != nil {
			t.Fatal(err)
		}
		if near, far := cosine(q[0], docs[0]), cosine(q[0], docs[1]); near <= far {
			t.Errorf("the recipe is %.3f away, the printer %.3f", near, far)
		}
	})
	each(t, dservice.LlamaRerank, func(t *testing.T, id string) {
		prov, m := target(t, id)
		got, err := corererank.New(media).Rerank(ctx, prov, key, m, "What is the capital of Indonesia?", []string{"Cats sleep most of the day.", "Jakarta is the capital of Indonesia.", strings.Repeat("Rice is grown in many places. ", 1200)})
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 3 || got[1] <= got[0] || got[1] <= got[2] {
			t.Errorf("scores %v", got)
		}
	})
	each(t, dservice.LlamaDecision, func(t *testing.T, id string) {
		prov, m := target(t, id)
		got, err := coredecision.New(media).Choose(ctx, prov, key, m, valueobject.ChoiceQuestion{
			State:        []valueobject.DecisionMessage{{Role: enum.RoleUser, Content: "My order never arrived and I want my money back!"}},
			Instructions: "Choose what the customer wants.",
			Criteria:     map[string]string{"refund": "The customer wants a refund.", "praise": "The customer is happy and says thanks."},
		})
		if err != nil || got.Choice != "refund" {
			t.Errorf("%+v, %v", got, err)
		}
	})
	var audio dservice.Media
	each(t, dservice.LlamaTTS, func(t *testing.T, id string) {
		prov, m := target(t, id)
		var err error
		audio, err = corespeech.New(media).Speak(ctx, prov, key, m, dservice.SpeechRequest{Text: "The weather in Jakarta is warm today."})
		if err != nil {
			t.Fatal(err)
		}
		if len(audio.Data) < 10_000 {
			t.Fatalf("%d bytes of %s", len(audio.Data), audio.MediaType)
		}
	})
	// It hears what the voice above said.
	each(t, dservice.LlamaSTT, func(t *testing.T, id string) {
		if audio.Data == nil {
			t.Skip("nothing was spoken")
		}
		prov, m := target(t, id)
		text, err := coretranscription.New(media).Transcribe(ctx, prov, key, m, dservice.TranscriptionRequest{Audio: audio})
		if err != nil {
			t.Fatal(err)
		}
		if low := strings.ToLower(text); !strings.Contains(low, "weather") || !strings.Contains(low, "warm") {
			t.Errorf("heard %q", text)
		}
	})
	t.Run("chat", func(t *testing.T) {
		// The smallest chat model there is; the suggested ones are many
		// gigabytes and go through the same code.
		prov, m := target(t, install(t, "bartowski/SmolLM2-135M-Instruct-GGUF", "Q8_0", dservice.LlamaLLM))
		conv, err := aggregate.NewConversation("")
		if err != nil {
			t.Fatal(err)
		}
		msg, _ := entity.NewMessage(enum.RoleUser, "Say hello.")
		conv.Append(msg)
		reply, err := corecompletion.New(coretext.Options{}).Send(ctx, conv, prov, key, "", m, nil)
		if err != nil || reply.Message == nil || strings.TrimSpace(reply.Message.Content()) == "" {
			t.Fatalf("%+v, %v", reply, err)
		}
		t.Logf("said %q", reply.Message.Content())
	})
	if t.Failed() {
		t.Log(app.Log())
	}
}

func cosine(a, b []float32) float64 {
	var ab, aa, bb float64
	for i := range a {
		ab += float64(a[i]) * float64(b[i])
		aa += float64(a[i]) * float64(a[i])
		bb += float64(b[i]) * float64(b[i])
	}
	return ab / math.Sqrt(aa*bb)
}
