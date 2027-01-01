// Package servicelitellm reads the public price list the LiteLLM project
// keeps on GitHub: what embedding, rerank, search, image, video, speech, and
// transcription models cost at the makers and hosts that publish a price.
// OpenRouter's list, which prices text models, does not carry those.
package servicelitellm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/service/wire"
)

// ListURL is the list's address. The request carries no key and nothing
// about the owner's models or calls.
const ListURL = "https://raw.githubusercontent.com/BerriAI/litellm/main/model_prices_and_context_window.json"

// maxList bounds the download; the list is about 5 MB.
const maxList = 64 << 20

// Prices fetches the list.
type Prices struct {
	client *http.Client
	url    string
}

// New reads the list at url; "" is ListURL.
func New(client *http.Client, url string) *Prices {
	if client == nil {
		client = &http.Client{Timeout: time.Minute}
	}
	if url == "" {
		url = ListURL
	}
	return &Prices{client: client, url: url}
}

// UnitPrices downloads the list and keeps the models text prices do not cover.
func (p *Prices) UnitPrices(ctx context.Context) (valueobject.UnitPriceList, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.url, nil)
	if err != nil {
		return valueobject.UnitPriceList{}, err
	}
	req.Header.Set("User-Agent", wire.UserAgent())
	resp, err := p.client.Do(req)
	if err != nil {
		return valueobject.UnitPriceList{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return valueobject.UnitPriceList{}, fmt.Errorf("unit price list answered HTTP %d", resp.StatusCode)
	}
	var rows map[string]json.RawMessage
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxList)).Decode(&rows); err != nil {
		return valueobject.UnitPriceList{}, fmt.Errorf("unit price list: %w", err)
	}
	var entries []valueobject.UnitPriceEntry
	for id, raw := range rows {
		// One row that does not decode is that model's price missing, not
		// the whole list's.
		var r row
		if json.Unmarshal(raw, &r) != nil {
			continue
		}
		if e, ok := r.entry(id); ok {
			entries = append(entries, e)
		}
	}
	if len(entries) == 0 {
		return valueobject.UnitPriceList{}, fmt.Errorf("unit price list named no model this app knows how to price")
	}
	return valueobject.NewUnitPriceList(entries), nil
}

// purposes maps the list's mode to why a call is made.
var purposes = map[string]enum.CallPurpose{
	"embedding":           enum.CallPurposeEmbedding,
	"rerank":              enum.CallPurposeRerank,
	"search":              enum.CallPurposeSearch,
	"image_generation":    enum.CallPurposeImage,
	"video_generation":    enum.CallPurposeVideo,
	"audio_speech":        enum.CallPurposeSpeech,
	"audio_transcription": enum.CallPurposeTranscription,
}

// makers are the vendors that publish models of their own under their name;
// everyone else on the list resells, sometimes at another price.
var makers = map[string]bool{
	"openai": true, "gemini": true, "xai": true, "mistral": true, "cohere": true, "elevenlabs": true, "minimax": true,
	"black_forest_labs": true, "stability": true, "recraft": true, "deepgram": true, "assemblyai": true, "voyage": true,
	"jina_ai": true, "zai": true, "dashscope": true,
}

// row is one model on the list, in USD per single token, second, character,
// image, or query.
type row struct {
	Provider string `json:"litellm_provider"`
	Mode     string `json:"mode"`

	InputToken      float64 `json:"input_cost_per_token"`
	CacheReadToken  float64 `json:"cache_read_input_token_cost"`
	OutputToken     float64 `json:"output_cost_per_token"`
	InputImageToken float64 `json:"input_cost_per_image_token"`
	InputAudioToken float64 `json:"input_cost_per_audio_token"`
	ImageToken      float64 `json:"output_cost_per_image_token"`
	AudioToken      float64 `json:"output_cost_per_audio_token"`

	Query       float64 `json:"input_cost_per_query"`
	Character   float64 `json:"input_cost_per_character"`
	InputSecond float64 `json:"input_cost_per_second"`

	Image   float64 `json:"output_cost_per_image"`
	Image1K float64 `json:"output_cost_per_image_1K"`
	Image2K float64 `json:"output_cost_per_image_2K"`
	Image4K float64 `json:"output_cost_per_image_4K"`

	Second      float64 `json:"output_cost_per_second"`
	VideoSecond float64 `json:"output_cost_per_video_per_second"`
	Second480   float64 `json:"output_cost_per_second_480p"`
	Second720   float64 `json:"output_cost_per_second_720p"`
	Second768   float64 `json:"output_cost_per_second_768p"`
	Second1080  float64 `json:"output_cost_per_second_1080p"`
	Second2K    float64 `json:"output_cost_per_second_2k"`
	Second4K    float64 `json:"output_cost_per_second_4k"`
	Video       float64 `json:"output_cost_per_video"`
}

// entry turns a row into a price, ok=false for a model of another kind, a
// row without a price, and a row that prices one size and quality of a model
// listed elsewhere ("high/1024-x-1024/gpt-image-1").
func (r row) entry(id string) (valueobject.UnitPriceEntry, bool) {
	purpose, ok := purposes[r.Mode]
	// Google's music models are listed as chat or speech models with free
	// tokens; the price of a song sits in the per-image field.
	if r.Image > 0 && strings.Contains(id, "lyria") {
		purpose, ok = enum.CallPurposeMusic, true
		r.Video, r.Image = r.Image, 0
	}
	if !ok || strings.Contains(id, "-x-") {
		return valueobject.UnitPriceEntry{}, false
	}
	e := valueobject.UnitPriceEntry{ID: id, Purpose: purpose, Source: valueobject.PriceFromReseller}
	vendor, rest, prefixed := strings.Cut(id, "/")
	if !prefixed {
		vendor = r.Provider
	}
	if makers[vendor] {
		e.Source = valueobject.PriceFromMaker
	}
	// "tavily/search" is named by its vendor, not resold by it.
	if prefixed && vendor == r.Provider && purpose != enum.CallPurposeSearch {
		e.ID = rest
	}

	output, media := r.OutputToken, 0.0
	switch purpose {
	case enum.CallPurposeEmbedding, enum.CallPurposeRerank:
		// They write nothing; some hosts list a price for it anyway.
		output = 0
	case enum.CallPurposeImage:
		output, media = or(r.ImageToken, output), r.InputImageToken
	case enum.CallPurposeSpeech:
		output = or(r.AudioToken, output)
	case enum.CallPurposeTranscription:
		media = r.InputAudioToken
	}
	const perM = 1e6
	if r.InputToken > 0 || output > 0 {
		card, err := valueobject.NewPricing(r.InputToken*perM, output*perM, or(r.CacheReadToken, r.InputToken)*perM, r.InputToken*perM, false)
		if err != nil {
			return valueobject.UnitPriceEntry{}, false
		}
		e.Rate.Tokens, e.Rate.MediaInputPerM = &card, media*perM
	}
	e.Rate.Character, e.Rate.Search, e.Rate.Call = r.Character, r.Query, r.Video
	e.Rate.Image = prices(map[string]float64{"": r.Image, "1k": r.Image1K, "2k": r.Image2K, "4k": r.Image4K})
	second := or(r.Second, r.VideoSecond)
	if purpose == enum.CallPurposeTranscription {
		second = or(r.InputSecond, r.Second)
	}
	e.Rate.Second = prices(map[string]float64{"": second, "480p": r.Second480, "720p": r.Second720, "768p": r.Second768,
		"1080p": r.Second1080, "2k": r.Second2K, "4k": r.Second4K})
	known := e.Rate.Tokens != nil || e.Rate.Character+e.Rate.Search+e.Rate.Call > 0 || len(e.Rate.Image)+len(e.Rate.Second) > 0
	return e, known
}

func or(a, b float64) float64 {
	if a > 0 {
		return a
	}
	return b
}

// prices drops the sizes the row gives no price for.
func prices(all map[string]float64) map[string]float64 {
	for k, v := range all {
		if v <= 0 {
			delete(all, k)
		}
	}
	return all
}
