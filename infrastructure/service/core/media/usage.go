package coremedia

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/service/wire"
)

// wireUsage is every spelling of usage the media surfaces answer with.
type wireUsage struct {
	// OpenAI chat, embeddings, and OpenRouter.
	PromptTokens     *int `json:"prompt_tokens"`
	CompletionTokens *int `json:"completion_tokens"`
	// OpenAI images and transcription, Responses.
	InputTokens  *int `json:"input_tokens"`
	OutputTokens *int `json:"output_tokens"`
	TotalTokens  *int `json:"total_tokens"`

	InputDetails  *tokenDetails `json:"input_tokens_details"`
	InputDetail   *tokenDetails `json:"input_token_details"`
	PromptDetails *tokenDetails `json:"prompt_tokens_details"`

	// Gemini Interactions.
	TotalInputTokens  *int `json:"total_input_tokens"`
	TotalOutputTokens *int `json:"total_output_tokens"`

	Seconds     float64 `json:"seconds"`
	SearchUnits int     `json:"search_units"`
	// Cost is OpenRouter's charge in USD; xAI reports the same in ticks.
	Cost      *float64 `json:"cost"`
	CostTicks *float64 `json:"cost_in_usd_ticks"`
}

type tokenDetails struct {
	ImageTokens  int  `json:"image_tokens"`
	AudioTokens  int  `json:"audio_tokens"`
	CachedTokens *int `json:"cached_tokens"`
	CacheWrite   *int `json:"cache_write_tokens"`
}

// usdTicks is how many xAI cost ticks make one US dollar.
const usdTicks = 1e10

// geminiUsage is usageMetadata on the generateContent surface.
type geminiUsage struct {
	PromptTokenCount     *int `json:"promptTokenCount"`
	CandidatesTokenCount *int `json:"candidatesTokenCount"`
	ThoughtsTokenCount   *int `json:"thoughtsTokenCount"`
	TotalTokenCount      *int `json:"totalTokenCount"`
	PromptTokensDetails  []struct {
		Modality   string `json:"modality"`
		TokenCount int    `json:"tokenCount"`
	} `json:"promptTokensDetails"`
}

// answerUsage is where a JSON answer may carry its usage.
type answerUsage struct {
	Usage         *wireUsage   `json:"usage"`
	UsageMetadata *geminiUsage `json:"usageMetadata"`
	// Cohere's rerank shape, which compatible hosts copy.
	Meta struct {
		BilledUnits struct {
			SearchUnits float64 `json:"search_units"`
			InputTokens *int    `json:"input_tokens"`
		} `json:"billed_units"`
	} `json:"meta"`
}

func (a answerUsage) usage() dservice.CallUsage {
	var out dservice.CallUsage
	if u := a.Usage; u != nil {
		out = dservice.CallUsage{
			Input: first(u.PromptTokens, u.InputTokens, u.TotalInputTokens), Output: first(u.CompletionTokens, u.OutputTokens, u.TotalOutputTokens), Total: u.TotalTokens,
			Seconds: u.Seconds, Searches: u.SearchUnits, CostUSD: u.Cost,
		}
		for _, d := range []*tokenDetails{u.InputDetails, u.InputDetail, u.PromptDetails} {
			if d != nil {
				out.MediaInput = d.ImageTokens + d.AudioTokens
				out.CacheRead, out.CacheWrite = d.CachedTokens, d.CacheWrite
				break
			}
		}
		if out.CostUSD == nil && u.CostTicks != nil {
			usd := *u.CostTicks / usdTicks
			out.CostUSD = &usd
		}
	}
	if u := a.UsageMetadata; u != nil {
		out.Input, out.Total = u.PromptTokenCount, u.TotalTokenCount
		out.Output = u.CandidatesTokenCount
		if u.ThoughtsTokenCount != nil {
			thought := *u.ThoughtsTokenCount
			if out.Output != nil {
				thought += *out.Output
			}
			out.Output = &thought
		}
		for _, d := range u.PromptTokensDetails {
			if d.Modality != "TEXT" {
				out.MediaInput += d.TokenCount
			}
		}
	}
	if out.Searches == 0 {
		out.Searches = int(a.Meta.BilledUnits.SearchUnits)
	}
	if out.Input == nil {
		out.Input = a.Meta.BilledUnits.InputTokens
	}
	return out
}

func first(counts ...*int) *int {
	for _, n := range counts {
		if n != nil {
			return n
		}
	}
	return nil
}

// readUsage reads the usage a JSON answer or an event stream reports; an
// answer without one, or that is neither, reads as nothing. A stream reports
// running totals, so its last one stands.
func readUsage(contentType string, body []byte) dservice.CallUsage {
	if strings.Contains(contentType, "text/event-stream") {
		var out dservice.CallUsage
		scanner := wire.ScanSSE(bytes.NewReader(body))
		for scanner.Scan() {
			data := wire.SSEData(scanner.Bytes())
			if !bytes.Contains(data, []byte(`"usage`)) {
				continue
			}
			var a answerUsage
			if json.Unmarshal(data, &a) == nil {
				if u := a.usage(); u != (dservice.CallUsage{}) {
					out = u
				}
			}
		}
		return out
	}
	if !bytes.HasPrefix(bytes.TrimLeft(body[:min(len(body), 64)], " \t\r\n"), []byte("{")) {
		return dservice.CallUsage{}
	}
	var a answerUsage
	if json.Unmarshal(body, &a) != nil {
		return dservice.CallUsage{}
	}
	return a.usage()
}

// meter reports one answered request to the meter the call runs under. A
// request that only asks about a job repeats the job's total.
func meter(m *dservice.CallMeter, method string, sent int, contentType string, body []byte) {
	if m == nil {
		return
	}
	m.Sent(sent)
	u := readUsage(contentType, body)
	if method == http.MethodGet {
		m.SetJob(u)
		return
	}
	m.Add(u)
}
