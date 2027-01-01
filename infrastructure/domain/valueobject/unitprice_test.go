package valueobject

import (
	"reflect"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

func imageRate(usd float64) UnitRate { return UnitRate{Image: map[string]float64{"": usd}} }

// The maker's price wins over a reseller's under any of the model's names;
// resellers of an open model are compared with each other and the cheapest
// stands; two makers at different prices settle nothing.
func TestUnitPriceListPicksASource(t *testing.T) {
	l := NewUnitPriceList([]UnitPriceEntry{
		{ID: "gpt-image", Purpose: enum.CallPurposeImage, Source: PriceFromMaker, Rate: imageRate(0.04)},
		{ID: "openai/gpt-image", Purpose: enum.CallPurposeImage, Source: PriceFromReseller, Rate: imageRate(0.09)},
		{ID: "host/open", Purpose: enum.CallPurposeImage, Source: PriceFromReseller, Rate: imageRate(0.03)},
		{ID: "open", Purpose: enum.CallPurposeImage, Source: PriceFromReseller, Rate: imageRate(0.02)},
		{ID: "a/two", Purpose: enum.CallPurposeImage, Source: PriceFromMaker, Rate: imageRate(1)},
		{ID: "b/two", Purpose: enum.CallPurposeImage, Source: PriceFromMaker, Rate: imageRate(2)},
		{ID: "a/mixed", Purpose: enum.CallPurposeImage, Source: PriceFromReseller, Rate: imageRate(1)},
		{ID: "b/mixed", Purpose: enum.CallPurposeImage, Source: PriceFromReseller, Rate: UnitRate{Call: 2}},
		{ID: "fal-ai/flux/dev", Purpose: enum.CallPurposeImage, Source: PriceFromReseller, Rate: imageRate(0.025)},
		{ID: "brave/search", Purpose: enum.CallPurposeSearch, Source: PriceFromReseller, Rate: UnitRate{Search: 0.005}},
	})
	for _, c := range []struct {
		purpose enum.CallPurpose
		model   string
		want    float64 // 0 = unknown
	}{
		{enum.CallPurposeImage, "gpt-image", 0.04},
		{enum.CallPurposeImage, "openai/gpt-image", 0.04},
		{enum.CallPurposeImage, "gpt-image-2026-04-21", 0.04},
		{enum.CallPurposeImage, "open", 0.02},
		{enum.CallPurposeImage, "two", 0},
		{enum.CallPurposeImage, "a/two", 1},
		{enum.CallPurposeImage, "mixed", 0},
		{enum.CallPurposeImage, "fal-ai/flux/dev", 0.025},
		{enum.CallPurposeImage, "dev", 0},
		{enum.CallPurposeVideo, "gpt-image", 0},
	} {
		r, ok := l.Rate(c.purpose, c.model)
		if ok != (c.want > 0) || r.Image[""] != c.want {
			t.Errorf("Rate(%s, %q) = %+v, %v; want %v", c.purpose, c.model, r, ok, c.want)
		}
	}
	if _, ok := l.Rate(enum.CallPurposeSearch, "other/search"); ok {
		t.Error("one search service took another's price")
	}
}

func TestUnitPrices(t *testing.T) {
	video := UnitRate{Second: map[string]float64{"": 0.1, "4k": 0.3}, Call: 0.5}
	sized := UnitRate{Image: map[string]float64{"1k": 0.04, "2k": 0.06}}
	even := UnitRate{Image: map[string]float64{"1k": 0.04, "2k": 0.04}}
	second, image := enum.CallUnitSecond, enum.CallUnitImage
	for _, c := range []struct {
		name       string
		rate       UnitRate
		purpose    enum.CallPurpose
		resolution string
		want       []UnitPrice
	}{
		{"a listed size", video, enum.CallPurposeVideo, "4K", []UnitPrice{{second, 0.3}, {enum.CallUnitCall, 0.5}}},
		{"a size at the general price", video, enum.CallPurposeVideo, "720p", []UnitPrice{{second, 0.1}, {enum.CallUnitCall, 0.5}}},
		{"no size where sizes differ", sized, enum.CallPurposeImage, "", nil},
		{"no size where they agree", even, enum.CallPurposeImage, "", []UnitPrice{{image, 0.04}}},
		{"speech by the character, then the second", UnitRate{Character: 0.01, Second: map[string]float64{"": 0.02}}, enum.CallPurposeSpeech, "",
			[]UnitPrice{{enum.CallUnitCharacter, 0.01}, {second, 0.02}}},
		{"an embedding has no unit", UnitRate{Search: 1, Character: 1}, enum.CallPurposeEmbedding, "", nil},
	} {
		if got := c.rate.UnitPrices(c.purpose, c.resolution); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}
