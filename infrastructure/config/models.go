package config

import (
	"fmt"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// ModelsConfig assigns a model to each job the server does on its own
// behalf, and the one a new thread starts on. An unassigned role is off
// (Chat instead falls back to the first agent, then the first provider;
// Threads to the last model picked in that browser).
type ModelsConfig struct {
	// Threads, Chat, and Utility may also run on a model combo, stored as the
	// provider "combo" and the combo's id.
	//
	// Threads is what a thread the owner starts in the WebUI begins on,
	// on every device, until they pick another: an agent, a provider
	// and model, or a fusion.
	Threads ModelRole `json:"threads"`
	// Chat answers threads a chat channel (WhatsApp, Telegram) starts: an
	// agent, or a provider and model.
	Chat ModelRole `json:"chat"`
	// Utility does small text tasks for the app, such as naming threads:
	// an agent (with an optional model pick) or a provider and model.
	Utility ModelRole `json:"utility"`
	// Embedding turns text into vectors for memory.
	Embedding ModelRole `json:"embedding"`
	// Rerank orders the memories a recall's query matched. It runs only when
	// memory.rerank is on.
	Rerank ModelRole `json:"rerank"`
	// Transcription turns speech into text.
	Transcription ModelRole `json:"transcription"`
	// Image makes images from text, or from text and images.
	Image ModelRole `json:"image"`
	// Video makes video from text, images, or sound.
	Video ModelRole `json:"video"`
	// Speech reads text aloud.
	Speech ModelRole `json:"speech"`
	// Music generates a track from a description — a provider and model
	// whose catalog type is music, priced per request.
	Music ModelRole `json:"music"`
	// Vision describes an image for a model that cannot see it — read_media's
	// description branch. Assigning it is not consent to send files:
	// media.reading_consent is the separate switch.
	Vision ModelRole `json:"vision"`
	// Guard decides what a contact's turn may do (ADR-0015 §4): a provider
	// and model, never an agent, no effort.
	Guard ModelRole `json:"guard"`
}

// ModelRole is one assignment: an agent (Threads, Chat, and Utility), a
// fusion (Threads only), or a provider and one of its models. The three are
// exclusive — a fusion carries its own sides' runtimes and efforts.
type ModelRole struct {
	Agent    string `json:"agent"`
	Provider string `json:"provider"`
	Model    string `json:"model"`
	// Fusion names the fusion a threads role opens new rooms on. It
	// marshals even when empty: the settings schema derives its writable
	// leaves from the defaults document, and an omitted leaf could never
	// be written.
	Fusion string `json:"fusion"`
	// Effort is the reasoning effort a thread of this role starts on —
	// Threads and Chat only, and only when the role names a model: an agent
	// carries its own effort among its session options. Empty keeps the
	// model's configured effort, then the provider default.
	Effort enum.Effort `json:"effort,omitempty"`
}

// Assigned reports whether the role names something to run: a fusion, an
// agent, or a provider with a model.
func (r ModelRole) Assigned() bool {
	return r.Fusion != "" || r.Agent != "" || (r.Provider != "" && r.Model != "")
}

// Kind is the runtime the role names: an agent, a provider model, or none
// (empty) when it is unassigned — and also when it names a fusion, which
// pairs two runtimes rather than naming one, so chat/channel mapping
// (which reads Kind and has no fusion field) sees no runtime here. The
// stored role names fields only; this is where they get their meaning.
func (r ModelRole) Kind() enum.Runtime {
	switch {
	case r.Agent != "":
		return enum.RuntimeAgent
	case r.Provider != "" && r.Model != "":
		return enum.RuntimeHarness
	}
	return ""
}

// Combo is the model combo the role names; "" when it names anything else.
// A combo is stored in the provider and model leaves.
func (r ModelRole) Combo() string { return valueobject.ComboOf(r.Provider, r.Model) }

// ComboRoles names the roles that run on a model combo, as Settings → Models
// labels them.
func (c ModelsConfig) ComboRoles(id string) []string {
	var out []string
	for _, r := range []struct {
		label string
		role  ModelRole
	}{{"New threads", c.Threads}, {"Chat channels", c.Chat}, {"Utility", c.Utility}} {
		if id != "" && r.role.Combo() == id {
			out = append(out, r.label)
		}
	}
	return out
}

func (r *ModelRole) normalize() {
	r.Agent = strings.TrimSpace(r.Agent)
	r.Provider = strings.TrimSpace(r.Provider)
	r.Model = strings.TrimSpace(r.Model)
	r.Fusion = strings.TrimSpace(r.Fusion)
	r.Effort = enum.Effort(strings.TrimSpace(r.Effort.String()))
}

func (c *ModelsConfig) Normalize() {
	c.Threads.normalize()
	c.Chat.normalize()
	c.Utility.normalize()
	c.Embedding.normalize()
	c.Rerank.normalize()
	c.Transcription.normalize()
	c.Image.normalize()
	c.Video.normalize()
	c.Speech.normalize()
	c.Music.normalize()
	c.Vision.normalize()
	c.Guard.normalize()
}

func (c ModelsConfig) validate() error {
	for name, r := range map[string]ModelRole{"threads": c.Threads, "chat": c.Chat} {
		if r.Fusion != "" {
			if name != "threads" {
				return fmt.Errorf("models.%s.fusion is only valid for models.threads", name)
			}
			// A fusion is the room's whole runtime pick — it carries its
			// own sides' efforts — so no runtime leaf or effort sits beside it.
			switch {
			case r.Agent != "":
				return fmt.Errorf("models.threads.fusion cannot be combined with models.threads.agent")
			case r.Provider != "":
				return fmt.Errorf("models.threads.fusion cannot be combined with models.threads.provider")
			case r.Model != "":
				return fmt.Errorf("models.threads.fusion cannot be combined with models.threads.model")
			case r.Effort != "" && !r.Effort.IsUnset():
				return fmt.Errorf("models.threads.fusion cannot be combined with models.threads.effort; a fusion carries its own side efforts")
			}
		}
		if r.Agent != "" && r.Provider != "" {
			return fmt.Errorf("models.%s names both agent %q and provider %q; keep one", name, r.Agent, r.Provider)
		}
		if r.Effort != "" {
			if _, ok := enum.ParseEffort(r.Effort.String()); !ok {
				return fmt.Errorf("models.%s.effort %q is not a known effort", name, r.Effort)
			}
			// "default" is the schema's placeholder and means "send
			// nothing"; only a real level needs a model to apply to.
			if !r.Effort.IsUnset() {
				if r.Agent != "" {
					return fmt.Errorf("models.%s sets both an agent and an effort; an agent carries its own effort", name)
				}
				if r.Provider == "" || r.Model == "" {
					return fmt.Errorf("models.%s.effort needs a provider and model", name)
				}
				if r.Provider == valueobject.ComboProviderID {
					return fmt.Errorf("models.%s.effort cannot be combined with a model combo; each of its models brings its own", name)
				}
			}
		}
	}
	// Utility is the one app job that may run on an agent: its work is a
	// plain answer with no dialect, media, embedding, or vision adapter
	// behind it. An agent's optional model pick rides the same model leaf
	// a provider pair uses, so agent and provider stay exclusive.
	u := c.Utility
	if u.Fusion != "" {
		return fmt.Errorf("models.utility.fusion is only valid for models.threads")
	}
	if u.Agent != "" && u.Provider != "" {
		return fmt.Errorf("models.utility names both agent %q and provider %q; keep one", u.Agent, u.Provider)
	}
	if u.Effort != "" && !u.Effort.IsUnset() {
		return fmt.Errorf("models.utility does not take a reasoning effort")
	}
	// The remaining roles call a model directly through a dialect-specific
	// API — decisions for the guard, media adapters for image/video/audio,
	// embeddings and reranking, and the vision text adapter — and none of
	// them takes a reasoning effort.
	for name, r := range map[string]ModelRole{
		"embedding": c.Embedding, "rerank": c.Rerank, "transcription": c.Transcription,
		"image": c.Image, "video": c.Video, "speech": c.Speech, "music": c.Music,
		"vision": c.Vision, "guard": c.Guard,
	} {
		if r.Fusion != "" {
			return fmt.Errorf("models.%s.fusion is only valid for models.threads", name)
		}
		if r.Agent != "" {
			return fmt.Errorf("models.%s takes a provider and model, not an agent", name)
		}
		if r.Provider == valueobject.ComboProviderID {
			return fmt.Errorf("models.%s takes a provider and model, not a model combo", name)
		}
		if r.Effort != "" && !r.Effort.IsUnset() {
			return fmt.Errorf("models.%s does not take a reasoning effort", name)
		}
	}
	return nil
}
