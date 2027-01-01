package main

import (
	"context"
	"encoding/json"
	"errors"

	appllama "github.com/jahrulnr/nusashell/application/llama"
	appprovider "github.com/jahrulnr/nusashell/application/provider"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/llama/hub"
	"github.com/jahrulnr/nusashell/infrastructure/llama/machine"
	"github.com/jahrulnr/nusashell/infrastructure/llama/models"
	"github.com/jahrulnr/nusashell/infrastructure/llama/neighbour"
	"github.com/jahrulnr/nusashell/infrastructure/llama/runtimes"
	"github.com/jahrulnr/nusashell/infrastructure/llama/server"
)

// newLlama composes the local models over the data directory, the provider
// records, and the live settings.
func newLlama(eng *engine, providers *appprovider.ProviderApp, live func() (config.Config, error)) *appllama.App {
	rt := runtimes.New(eng.storageDir)
	rt.Sweep()
	return appllama.New(appllama.Deps{
		Runtimes:   rt,
		Models:     models.New(eng.storageDir),
		Server:     server.New(eng.storageDir),
		Hub:        hub.New(""),
		Machine:    machine.New(eng.storageDir),
		Provider:   llamaProvider{providers},
		Roles:      llamaRoles{eng: eng, live: live},
		Neighbours: neighbour.Find,
		LocalFile:  models.LocalFile,
		NoDevice:   func(err error) bool { return errors.Is(err, runtimes.ErrNoDevice) },
		BuildLog:   runtimes.BuildLog,
		Settings: func() appllama.Settings {
			cfg, err := live()
			if err != nil {
				// An unreadable config must not stop a server that runs.
				return appllama.Settings{Enabled: true, IdleMinutes: config.LlamaIdleMinutes}
			}
			c := cfg.Llama
			c.Normalize()
			return appllama.Settings{Enabled: *c.Enabled, IdleMinutes: *c.IdleMinutes, MaxLoaded: c.MaxLoaded}
		},
	})
}

// llamaProvider keeps the provider record of the local models.
type llamaProvider struct{ app *appprovider.ProviderApp }

func (p llamaProvider) Endpoint(ctx context.Context) string {
	info, err := p.app.Get(ctx, dservice.LlamaProviderID)
	if err != nil {
		return ""
	}
	return info.Endpoint
}

func (p llamaProvider) Key(ctx context.Context) (string, error) {
	return p.app.ManagedKey(ctx, dservice.LlamaProviderID)
}

func (p llamaProvider) Sync(ctx context.Context, endpoint string, list []appllama.ProviderModel) error {
	want := appprovider.ManagedProvider{ID: dservice.LlamaProviderID, Name: dservice.LlamaProviderName, Endpoint: endpoint}
	for _, m := range list {
		want.Models = append(want.Models, appprovider.ManagedModel{
			ID: m.ID, Name: m.Name, Type: m.Type, ContextWindow: m.Context, Images: m.Images, Hints: m.Hints,
		})
	}
	return p.app.SyncManaged(ctx, want)
}

func (p llamaProvider) Remove(ctx context.Context) error {
	return p.app.RemoveManaged(ctx, dservice.LlamaProviderID)
}

// llamaRoles reads and writes the model roles in the config file.
type llamaRoles struct {
	eng  *engine
	live func() (config.Config, error)
}

func (r llamaRoles) All() (map[string]appllama.Assignment, error) {
	cfg, err := r.live()
	if err != nil {
		return nil, err
	}
	of := func(m config.ModelRole) appllama.Assignment {
		return appllama.Assignment{Provider: m.Provider, Model: m.Model, Other: m.Agent != "" || m.Fusion != ""}
	}
	m := cfg.Models
	out := map[string]appllama.Assignment{
		"threads": of(m.Threads), "chat": of(m.Chat), "utility": of(m.Utility), "vision": of(m.Vision), "guard": of(m.Guard),
		"embedding": of(m.Embedding), "rerank": of(m.Rerank), "speech": of(m.Speech), "transcription": of(m.Transcription),
	}
	// Speech runs on an offline engine when no model is assigned to it.
	if st, err := r.eng.offline.Status(context.Background()); err == nil {
		s, t := out["speech"], out["transcription"]
		s.Other, t.Other = s.Other || st.TTS.Ready, t.Other || st.STT.Ready
		out["speech"], out["transcription"] = s, t
	}
	return out, nil
}

func (r llamaRoles) Assign(role, provider, model string) error {
	values := map[string]string{"models." + role + ".provider": quoted(provider), "models." + role + ".model": quoted(model)}
	// Rerank runs only while its own switch is on, and a model that was just
	// given the job is meant to do it.
	if role == "rerank" {
		values["memory.rerank"] = "false"
		if model != "" {
			values["memory.rerank"] = "true"
		}
	}
	// A role holds one thing: what it ran on before makes way.
	switch role {
	case "threads":
		values["models.threads.agent"], values["models.threads.fusion"] = `""`, `""`
	case "chat", "utility":
		values["models."+role+".agent"] = `""`
	}
	_, err := r.eng.settings.SetMany(values)
	return err
}

// quoted writes a value the settings store reads as text, whatever it looks
// like: a model may be named like a number.
func quoted(s string) string {
	raw, _ := json.Marshal(s)
	return string(raw)
}
