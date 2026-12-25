package provider

import (
	"bytes"
	"encoding/json"
	"errors"

	"github.com/gin-gonic/gin"

	appprovider "github.com/jahrulnr/nusashell/application/provider"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// upsertBody is the PUT request document — the readable fields only. No
// id (path is authoritative), no apiKey material echo, no
// optionalContent; unknown fields are rejected by DecodeJSON.
type upsertBody struct {
	Name     string          `json:"name"`
	Style    string          `json:"style"`
	Endpoint string          `json:"endpoint"`
	Stream   *bool           `json:"stream"`
	ApiKey   json.RawMessage `json:"apiKey"`
	// Credential carries a cloud sign-in — kind is implied
	// cloud_identity, and the application rejects a document that sets
	// both it and apiKey.
	Credential *credentialInputBody `json:"credential"`
	// Aggregator absent or "" declares none — the document replaces.
	Aggregator string `json:"aggregator"`
	// BalanceThresholds carries the owner's warn/bad balance levels in the
	// same {warn, bad} shape the read projection emits. Absent keeps the
	// stored pair; {"warn":"","bad":""} clears it; a bad pair is the
	// application's 400, not a transport guess.
	BalanceThresholds *balanceThresholdsDTO `json:"balanceThresholds"`
	Models            []modelInputBody      `json:"models"`
}

// credentialInputBody is the write-side cloud identity: which source
// answers and, for service_account, the JSON document itself — write-only,
// vaulted under the provider's cloud-identity key.
type credentialInputBody struct {
	Source         string `json:"source"`                   // adc | service_account
	ServiceAccount string `json:"serviceAccount,omitempty"` // required iff service_account
}

func (b *upsertBody) toInput(id string) (appprovider.ProviderInput, error) {
	in := appprovider.ProviderInput{
		ID:         id,
		Name:       b.Name,
		Style:      enum.Style(b.Style),
		Endpoint:   b.Endpoint,
		Stream:     b.Stream,
		Aggregator: enum.Aggregator(b.Aggregator),
	}
	if b.ApiKey != nil {
		// Tri-state: absent keeps the stored credential, "" clears it,
		// a value sets it. null is not a state — reject it explicitly,
		// since decoding it into a string would masquerade as clear.
		raw := bytes.TrimSpace(b.ApiKey)
		var key string
		if bytes.Equal(raw, []byte("null")) || json.Unmarshal(raw, &key) != nil {
			return in, apperror.New(400, "invalid provider",
				errors.New("apiKey must be a string — omit to keep, \"\" to clear"))
		}
		in.ApiKey = &key
	}
	if b.Credential != nil {
		in.Credential = &appprovider.CloudIdentityInput{
			Source:         valueobject.CloudIdentitySource(b.Credential.Source),
			ServiceAccount: b.Credential.ServiceAccount,
		}
	}
	if b.BalanceThresholds != nil {
		in.BalanceThresholds = &valueobject.BalanceThresholds{
			Warn: b.BalanceThresholds.Warn,
			Bad:  b.BalanceThresholds.Bad,
		}
	}
	for _, mb := range b.Models {
		mi := appprovider.ModelInput{
			ID:                  mb.ID,
			Temperature:         mb.Temperature,
			TopP:                mb.TopP,
			TopK:                mb.TopK,
			MaxOutputTokens:     mb.MaxOutputTokens,
			PresencePenalty:     mb.PresencePenalty,
			FrequencyPenalty:    mb.FrequencyPenalty,
			Seed:                mb.Seed,
			StopSequences:       mb.StopSequences,
			Effort:              enum.Effort(mb.Effort),
			ReasoningSummary:    enum.ReasoningSummary(mb.ReasoningSummary),
			Verbosity:           enum.Verbosity(mb.Verbosity),
			ModelType:           enum.ModelType(mb.ModelType),
			Style:               enum.Style(mb.Style),
			ContextWindow:       mb.ContextWindow,
			UsableContextWindow: mb.UsableContextWindow,
			Name:                mb.Name,
			Canonical:           mb.Canonical,
			AliasOf:             mb.AliasOf,
			OutputLimit:         mb.OutputLimit,
			MaxImages:           mb.MaxImages,
			PromptCacheTtl:      mb.PromptCacheTtl,
		}
		for _, e := range mb.SupportedEfforts {
			mi.SupportedEfforts = append(mi.SupportedEfforts, enum.Effort(e))
		}
		for _, mod := range mb.InputModalities {
			mi.InputModalities = append(mi.InputModalities, enum.Modality(mod))
		}
		for _, mod := range mb.OutputModalities {
			mi.OutputModalities = append(mi.OutputModalities, enum.Modality(mod))
		}
		if mb.MediaOptions != nil {
			mo, err := valueobject.NewMediaOptions(mb.MediaOptions.Endpoint, mb.MediaOptions.Options, mb.MediaOptions.ProviderOptions)
			if err != nil {
				return in, apperror.New(400, "invalid model",
					errors.New("model "+mb.ID+": mediaOptions: "+err.Error()))
			}
			mi.MediaOptions = mo
		}
		if r := mb.Pricing; r != nil {
			// A pricing object is a declaration: it must carry all four
			// token rates. An omitted or null object stays undeclared;
			// {} is a declaration attempt, not an empty card.
			if r.InputPerMillionUsd == nil || r.OutputPerMillionUsd == nil ||
				r.CacheReadPerMillionUsd == nil || r.CacheWritePerMillionUsd == nil {
				return in, apperror.New(400, "invalid model",
					errors.New("model "+mb.ID+": pricing must include all four token rates"))
			}
			p, err := valueobject.NewPricing(
				*r.InputPerMillionUsd, *r.OutputPerMillionUsd,
				*r.CacheReadPerMillionUsd, *r.CacheWritePerMillionUsd,
				r.OtherCharges)
			if err != nil {
				return in, apperror.New(400, "invalid model",
					errors.New("model "+mb.ID+": "+err.Error()))
			}
			mi.Pricing = &p
		}
		in.Models = append(in.Models, mi)
	}
	return in, nil
}

type modelInputBody struct {
	ID               string            `json:"id"`
	Temperature      *float64          `json:"temperature"`
	TopP             *float64          `json:"topP"`
	TopK             *int              `json:"topK"`
	MaxOutputTokens  *int              `json:"maxOutputTokens"`
	PresencePenalty  *float64          `json:"presencePenalty"`
	FrequencyPenalty *float64          `json:"frequencyPenalty"`
	Seed             *int64            `json:"seed"`
	StopSequences    []string          `json:"stopSequences"`
	Effort           string            `json:"effort"`
	ReasoningSummary string            `json:"reasoningSummary"`
	Verbosity        string            `json:"verbosity"`
	ModelType        string            `json:"modelType"`
	Style            string            `json:"style"`
	ContextWindow    int               `json:"contextWindow"`
	Pricing          *pricingInputBody `json:"pricing"`
	InputModalities  []string          `json:"inputModalities"`
	OutputModalities []string          `json:"outputModalities"`
	Name             string            `json:"name"`
	Canonical        string            `json:"canonical"`
	AliasOf          string            `json:"aliasOf"`
	OutputLimit      int               `json:"outputLimit"`
	MaxImages        int               `json:"maxImages"`
	SupportedEfforts []string          `json:"supportedEfforts"`
	// PromptCacheTtl is capabilities.prompt_cache.ttl for this model: one token,
	// "" or absent to clear. A pointer tells "absent" from "clear" the way apiKey
	// does, though both end in the same place — a PUT replaces the document.
	PromptCacheTtl *string `json:"promptCacheTtl"`
	// MediaOptions are the media model's generation defaults; absent
	// clears them, as the document replaces the stored one.
	MediaOptions *mediaOptionsDTO `json:"mediaOptions"`
	// AddedBy is accepted so a read→write round-trip of the read
	// projection does not trip the strict decoder. The server derives
	// provenance itself — this value is never mapped into the input.
	AddedBy string `json:"addedBy"`
	// UsableContextWindow is the owner's usable window below the maximum.
	// A pointer tells "absent/null" (unset — the full-replace document
	// clears it) from a present value; zero and negative reach application
	// validation as the 400 it already returns, never coerced to unset.
	UsableContextWindow *int `json:"usableContextWindow"`
}

// pricingInputBody is the write shape of a declared rate card: pointers
// tell "absent" from "zero", so {} cannot masquerade as an all-zero
// declaration. OtherCharges is a bool — false and absent agree.
type pricingInputBody struct {
	InputPerMillionUsd      *float64 `json:"inputPerMillionUsd"`
	OutputPerMillionUsd     *float64 `json:"outputPerMillionUsd"`
	CacheReadPerMillionUsd  *float64 `json:"cacheReadPerMillionUsd"`
	CacheWritePerMillionUsd *float64 `json:"cacheWritePerMillionUsd"`
	OtherCharges            bool     `json:"otherCharges"`
}

// put replaces the whole readable document at :id — Upsert owns apiKey
// tri-state, model validation, and the server-owned hidden
// optionalContent preservation; the transport only shapes the input.
// The response carries the import outcome alongside the projection:
// provider ids the merge added, or the catalog failure that left the
// saved record as written — either way the write succeeded, so the
// status is 200 in both cases.
func (s *server) put(c *gin.Context) {
	id, ok := transport.PathID(c)
	if !ok {
		return
	}
	var body upsertBody
	if !transport.DecodeJSON(c, &body) {
		return
	}
	in, err := body.toInput(id)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	ctx := c.Request.Context()
	outcome, err := s.writes.Upsert(ctx, in)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	info, err := s.reads.Get(ctx, id)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(200, toProviderWrite(info, outcome))
}

// importModels reruns the provider-catalog merge against the stored
// record — the same import a save performs — for the Refresh button:
// no document to resend, the stored endpoint and key do the fetch. A
// catalog failure still answers 200 with catalogError because the
// record is intact; a missing id is 404.
func (s *server) importModels(c *gin.Context) {
	id, ok := transport.PathID(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	outcome, err := s.writes.ImportModels(ctx, id)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	info, err := s.reads.Get(ctx, id)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(200, toProviderWrite(info, outcome))
}

// signOut clears the provider's credential — the same clearing path a
// PUT with apiKey "" takes — and answers the post-change projection,
// the same body GET /api/providers/:id renders. The request body is
// ignored and the call is idempotent.
func (s *server) signOut(c *gin.Context) {
	id, ok := transport.PathID(c)
	if !ok {
		return
	}
	// Clearing is destructive like a delete: a dropped connection must
	// not cancel the vault removal halfway.
	if err := s.writes.ClearCredential(s.jobs, id); err != nil {
		transport.RespondError(c, err)
		return
	}
	info, err := s.reads.Get(c.Request.Context(), id)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(200, toProvider(info))
}

func (s *server) delete(c *gin.Context) {
	id, ok := transport.PathID(c)
	if !ok {
		return
	}
	// Accepted work outlives the request. The server-lifecycle context
	// still ends the delete on shutdown.
	if err := s.writes.Delete(s.jobs, id); err != nil {
		transport.RespondError(c, err)
		return
	}
	c.Status(204)
}
