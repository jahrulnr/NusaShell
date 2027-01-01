package appmedia

import (
	"context"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/media"
)

// OfflineRuntimeID names the speech engines on this machine in the ledger,
// where a provider id stands for the others.
const OfflineRuntimeID = "offline"

// callRecord is one model call on its way to the ledger: startCall opens it
// just before the provider request and finish writes its row.
type callRecord struct {
	// ctx carries the meter the adapters report usage to.
	ctx      context.Context
	call     valueobject.ModelCall
	calls    drepo.ModelCalls
	meter    *dservice.CallMeter
	provider *aggregate.Provider
	pricing  valueobject.Pricing
}

func (a *App) startCall(ctx context.Context, prov *aggregate.Provider, model entity.Model, purpose enum.CallPurpose) *callRecord {
	r := newCallRecord(ctx, a.calls, prov.ID(), model.ID(), purpose)
	r.call.Service = prov.ServiceKind()
	r.provider, r.pricing = prov, model.Pricing()
	return r
}

func newCallRecord(ctx context.Context, calls drepo.ModelCalls, runtimeID, model string, purpose enum.CallPurpose) *callRecord {
	metered, meter := dservice.WithCallMeter(ctx)
	return &callRecord{ctx: metered, meter: meter, calls: calls, call: valueobject.ModelCall{
		At:             time.Now(),
		ConversationID: dservice.ConversationID(ctx),
		Runtime:        enum.RuntimeHarness,
		RuntimeID:      runtimeID,
		Model:          model,
		Purpose:        purpose,
		StatusCode:     http.StatusOK,
		// A price nobody reported may come from a public list later.
		EstimateEligible: true,
	}}
}

// finish writes the row, on success and on failure alike. units is what the
// caller counted itself; a count the provider reported replaces it, and a
// failed call counts only what the provider reported. Diagnostics never
// break a call: a nil store is a no-op, a Record error is swallowed, and the
// insert rides WithoutCancel so a canceled turn still records.
func (r *callRecord) finish(units valueobject.CallUnits, callErr error) {
	if r.calls == nil {
		return
	}
	r.call.DurationMS = time.Since(r.call.At).Milliseconds()
	r.call.ModelMS = r.call.DurationMS
	if callErr == nil {
		r.call.Units = units
	} else {
		appErr := apperror.As(callErr)
		r.call.Failed = true
		r.call.StatusCode = appErr.StatusCode()
		r.call.ErrorKind = apperror.TelemetryKind(callErr)
		r.call.Error = valueobject.CutErrorMessage(appErr.Error())
	}
	usage, sent := r.meter.Usage()
	usage.Apply(&r.call)
	r.call.RequestBytes = sent
	if r.call.CostUSD == nil && callErr == nil && r.provider != nil {
		if cost := cardCost(r.provider, r.pricing, r.call); cost > 0 {
			r.call.CostUSD = &cost
			r.call.CostEstimated = r.provider.BillsByPlan()
		}
	}
	_ = r.calls.Record(context.WithoutCancel(r.ctx), r.call)
}

// cardCost prices a call from the rate card its provider publishes for the
// model, 0 when the card does not say. A media model's token rates are left
// to the public list, which knows its image and audio tokens cost apart.
func cardCost(prov *aggregate.Provider, card valueobject.Pricing, c valueobject.ModelCall) float64 {
	if rate := card.RequestRate(); rate != nil {
		return *rate * float64(max(1, c.Units.Images))
	}
	switch c.Purpose {
	case enum.CallPurposeEmbedding, enum.CallPurposeRerank:
		if usage, err := valueobject.NewUsage(c.Input, c.CacheRead, 0, c.Output); err == nil && c.MediaInput == 0 {
			return card.Cost(usage)
		}
	case enum.CallPurposeSpeech:
		// OpenRouter lists a speech model's price per character as its
		// prompt rate, with no completion rate beside it.
		if enum.OpenRouter.MatchesEndpoint(prov.Endpoint()) && card.OutputPerM() == 0 {
			return card.InputPerM() * float64(c.Units.Characters) / 1e6
		}
	}
	return 0
}

// imageResolution is the size a maker prices an image by: the "2K" a call or
// the model's saved options ask for. A pixel size names none of those.
func imageResolution(req dservice.ImageRequest) string {
	for _, v := range []any{req.Size, req.Options.Values["resolution"], req.Options.Values["size"]} {
		if s, ok := v.(string); ok && len(s) <= 4 && strings.HasSuffix(strings.ToLower(s), "k") {
			return strings.ToLower(s)
		}
	}
	return ""
}

// videoResolution is the "720p" a call or the model's saved options ask for.
func videoResolution(req dservice.VideoRequest) string {
	if req.Resolution != "" {
		return strings.ToLower(req.Resolution)
	}
	s, _ := req.Options.Values["resolution"].(string)
	return strings.ToLower(s)
}

// recordedTranscriber writes a ledger row for every transcript the engine on
// this machine makes, whichever surface asked for it.
type recordedTranscriber struct {
	dservice.OfflineTranscriber
	calls drepo.ModelCalls
	model func() string
}

// RecordTranscriber wraps an offline engine so its calls reach the ledger.
// model answers the selected catalog model; "" is the catalog default.
func RecordTranscriber(engine dservice.OfflineTranscriber, calls drepo.ModelCalls, model func() string) dservice.OfflineTranscriber {
	return recordedTranscriber{engine, calls, model}
}

func (r recordedTranscriber) Transcribe(ctx context.Context, req dservice.OfflineTranscriptionRequest) (string, error) {
	model := req.Model
	if model == "" {
		model = r.model()
	}
	if model == "" {
		model = dservice.OfflineSTTDefaultModel
	}
	rec := newCallRecord(ctx, r.calls, OfflineRuntimeID, "whisper-"+strings.TrimPrefix(model, "ggml-"), enum.CallPurposeTranscription)
	rec.call.Service = enum.ServiceOther
	text, err := r.OfflineTranscriber.Transcribe(rec.ctx, req)
	rec.finish(valueobject.CallUnits{Seconds: media.Seconds(req.Audio.Data)}, err)
	return text, err
}

// speakOffline reads text with the installed voice and records the call.
func (a *App) speakOffline(ctx context.Context, req dservice.SpeechRequest) (dservice.Media, error) {
	rec := newCallRecord(ctx, a.calls, OfflineRuntimeID, a.adapters.Offline.VoiceID(), enum.CallPurposeSpeech)
	rec.call.Service = enum.ServiceOther
	out, err := a.adapters.Offline.SpeakOffline(rec.ctx, req)
	rec.finish(valueobject.CallUnits{Characters: utf8.RuneCountInString(req.Text), Seconds: media.Seconds(out.Data)}, err)
	return out, err
}
