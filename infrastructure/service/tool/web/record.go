package toolweb

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// keyedServices are the search services that bill the owner's key for every
// request, by API host. Keyless sources and free APIs are not calls anyone
// prices, so they stay out of the ledger.
var keyedServices = map[string]string{
	"api.search.brave.com": "brave",
	"google.serper.dev":    "serper",
	"api.tavily.com":       "tavily",
}

// RecordCalls has the web tools write a model_calls row for every search a
// keyed service or a provider's own search answers.
func RecordCalls(tools []service.Tool, calls drepo.ModelCalls) {
	for _, tool := range tools {
		if t, ok := tool.(*Tool); ok {
			t.calls = calls
		}
	}
}

// keyedTransport records the requests that reach a keyed search service.
// One tool call can ask several, each with its own price.
type keyedTransport struct {
	tool *Tool
	base http.RoundTripper
}

func (k keyedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	name := keyedServices[req.URL.Hostname()]
	if name == "" {
		return k.base.RoundTrip(req)
	}
	call := newSearchCall(req.Context(), name, name+"/search", enum.ServiceOther)
	resp, err := k.base.RoundTrip(req)
	failure := err
	if err == nil && resp.StatusCode >= http.StatusMultipleChoices {
		failure = apperror.New(resp.StatusCode, name+" search answered "+resp.Status, nil)
	}
	call.RequestBytes = int(max(0, req.ContentLength))
	k.tool.record(req.Context(), call, failure)
	return resp, err
}

// client wraps the tool's transport so keyed searches are recorded; timeout
// applies where no client was injected.
func (t *Tool) client(timeout time.Duration) *http.Client {
	if t.httpClient != nil {
		out := *t.httpClient
		out.Transport = t.recorded(out.Transport)
		return &out
	}
	if timeout <= 0 {
		timeout = LibraryDefaults.Timeout
	}
	return &http.Client{Transport: t.recorded(nil), Timeout: timeout}
}

func (t *Tool) recorded(base http.RoundTripper) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport
	}
	return keyedTransport{tool: t, base: base}
}

// native runs one search on the provider's own endpoint and records it with
// the tokens the provider reported.
func (t *Tool) native(ctx context.Context, p service.WebProvider, model string, search func(context.Context) (json.RawMessage, error)) (json.RawMessage, error) {
	metered, meter := service.WithCallMeter(ctx)
	call := newSearchCall(ctx, p.ID, model, p.Service)
	out, err := search(metered)
	usage, sent := meter.Usage()
	usage.Apply(&call)
	call.RequestBytes = sent
	failure := err
	if err != nil {
		failure = errors.New(strings.ReplaceAll(sanitizeFallbackNote(err, p), "\n", " "))
		if ctx.Err() != nil {
			failure = ctx.Err()
		}
	}
	t.record(ctx, call, failure)
	return out, err
}

func newSearchCall(ctx context.Context, runtimeID, model string, kind enum.ProviderService) valueobject.ModelCall {
	return valueobject.ModelCall{
		At:             time.Now(),
		ConversationID: service.ConversationID(ctx),
		Runtime:        enum.RuntimeHarness,
		RuntimeID:      runtimeID,
		Model:          model,
		Service:        kind,
		Purpose:        enum.CallPurposeSearch,
		StatusCode:     http.StatusOK,
		// No search answer names its price, so a public list may.
		EstimateEligible: true,
	}
}

// record writes the row, on success and on failure alike; a failed search
// counts none. Diagnostics never break a search.
func (t *Tool) record(ctx context.Context, call valueobject.ModelCall, failure error) {
	if t.calls == nil {
		return
	}
	call.DurationMS = time.Since(call.At).Milliseconds()
	call.ModelMS = call.DurationMS
	if failure == nil {
		call.Units.Searches = 1
	} else {
		appErr := apperror.As(failure)
		call.Failed = true
		call.StatusCode = appErr.StatusCode()
		call.ErrorKind = apperror.TelemetryKind(failure)
		call.Error = valueobject.CutErrorMessage(appErr.Error())
	}
	_ = t.calls.Record(context.WithoutCancel(ctx), call)
}
