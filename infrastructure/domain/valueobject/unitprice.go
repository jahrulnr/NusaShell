package valueobject

import (
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// UnitRate is a public price for a model whose calls are not plain text: the
// USD per token where the maker bills tokens, and per image, second,
// character, or query where it does not. A zero field is a price the list
// does not give.
type UnitRate struct {
	// Tokens is nil when the model has no token price.
	Tokens *Pricing
	// MediaInputPerM is the USD per 1M image or audio input tokens; zero
	// means they cost what text input tokens do.
	MediaInputPerM float64
	// Image and Second map a resolution ("1k", "720p") to a price; the
	// empty key is the price without one.
	Image     map[string]float64
	Second    map[string]float64
	Character float64
	Search    float64
	Call      float64
}

// MediaInputRate is the price of image and audio input tokens.
func (r UnitRate) MediaInputRate() float64 {
	if r.MediaInputPerM > 0 || r.Tokens == nil {
		return r.MediaInputPerM
	}
	return r.Tokens.InputPerM()
}

// UnitPrice is one price per unit.
type UnitPrice struct {
	Unit enum.CallUnit
	USD  float64
}

// UnitPrices lists what a call of the purpose costs per unit, the unit its
// maker bills by first. resolution is the size the call asked for, "" when
// it named none.
func (r UnitRate) UnitPrices(purpose enum.CallPurpose, resolution string) []UnitPrice {
	var out []UnitPrice
	add := func(unit enum.CallUnit, usd float64) {
		if usd > 0 {
			out = append(out, UnitPrice{Unit: unit, USD: usd})
		}
	}
	switch purpose {
	case enum.CallPurposeImage:
		add(enum.CallUnitImage, atResolution(r.Image, resolution))
	case enum.CallPurposeVideo, enum.CallPurposeMusic:
		add(enum.CallUnitSecond, atResolution(r.Second, resolution))
		add(enum.CallUnitCall, r.Call)
	case enum.CallPurposeSpeech:
		add(enum.CallUnitCharacter, r.Character)
		add(enum.CallUnitSecond, atResolution(r.Second, ""))
	case enum.CallPurposeTranscription:
		add(enum.CallUnitSecond, atResolution(r.Second, ""))
	case enum.CallPurposeRerank, enum.CallPurposeSearch:
		add(enum.CallUnitSearch, r.Search)
	}
	return out
}

// atResolution picks the price for a resolution. Without a price of its own
// the resolution takes the general one; with neither, a price all the listed
// resolutions share. Zero means unknown.
func atResolution(prices map[string]float64, resolution string) float64 {
	if p, ok := prices[strings.ToLower(resolution)]; ok {
		return p
	}
	if p, ok := prices[""]; ok {
		return p
	}
	shared := 0.0
	for _, p := range prices {
		if shared != 0 && p != shared {
			return 0
		}
		shared = p
	}
	return shared
}

// UnitPriceEntry is one line of a public price list.
type UnitPriceEntry struct {
	// ID is the list's model id, a leading vendor segment included.
	ID      string
	Purpose enum.CallPurpose
	// Source ranks who the price comes from, best first: the model's maker,
	// then a host that resells it.
	Source int
	Rate   UnitRate
}

// The sources a UnitPriceEntry may name.
const (
	PriceFromMaker = iota
	PriceFromReseller
)

type unitPriceKey struct {
	purpose enum.CallPurpose
	name    string
}

type unitPriceSlot struct {
	source   int
	rate     UnitRate
	conflict bool
}

// UnitPriceList prices embedding, rerank, search, and media models by name.
type UnitPriceList struct {
	byName map[unitPriceKey]unitPriceSlot
}

// NewUnitPriceList indexes a price list. The better source wins a name. Where
// only resellers publish a price, as they do for an open model, the cheapest
// stands: it is a price the call could really have had. Two makers, or two
// ways of billing that cannot be compared, leave the name unknown.
func NewUnitPriceList(entries []UnitPriceEntry) UnitPriceList {
	l := UnitPriceList{byName: map[unitPriceKey]unitPriceSlot{}}
	for _, e := range entries {
		for _, name := range unitPriceNames(e.Purpose, e.ID) {
			key := unitPriceKey{e.Purpose, name}
			slot, ok := l.byName[key]
			switch {
			case !ok || e.Source < slot.source:
				slot = unitPriceSlot{source: e.Source, rate: e.Rate}
			case e.Source > slot.source || reflect.DeepEqual(e.Rate, slot.rate):
				continue
			case e.Source == PriceFromMaker || e.Rate.basis() != slot.rate.basis():
				slot.conflict = true
			case e.Rate.sum() < slot.rate.sum():
				slot.rate = e.Rate
			}
			l.byName[key] = slot
		}
	}
	return l
}

// basis names the units a rate has a price for, so only prices for the same
// thing are compared.
func (r UnitRate) basis() [6]bool {
	return [6]bool{r.Tokens != nil, len(r.Image) > 0, len(r.Second) > 0, r.Character > 0, r.Search > 0, r.Call > 0}
}

func (r UnitRate) sum() float64 {
	total := r.Character + r.Search + r.Call
	if r.Tokens != nil {
		total += r.Tokens.InputPerM() + r.Tokens.OutputPerM() + r.MediaInputRate()
	}
	for _, p := range r.Image {
		total += p
	}
	for _, p := range r.Second {
		total += p
	}
	return total
}

// Rate answers the price of a model as any provider spells it: the maker's
// where any of the model's names has one, else the most exact name's.
func (l UnitPriceList) Rate(purpose enum.CallPurpose, modelID string) (UnitRate, bool) {
	var found *unitPriceSlot
	for _, name := range unitPriceNames(purpose, modelID) {
		for _, n := range []string{name, modelDate.ReplaceAllString(name, "")} {
			slot, ok := l.byName[unitPriceKey{purpose, n}]
			if ok && (found == nil || slot.source < found.source) {
				found = &slot
			}
		}
	}
	if found == nil || found.conflict {
		return UnitRate{}, false
	}
	return found.rate, true
}

// unitPriceNames are the names an id may be found under, most exact first:
// the whole id, for "maker/model" the bare model, and the way a local copy
// spells it, marked "~" so it never hides an exact name. A deeper path
// ("fal-ai/flux/dev") has only the first, because its last part alone says
// nothing; a model file is known by its file name.
func unitPriceNames(purpose enum.CallPurpose, id string) []string {
	id = strings.ReplaceAll(strings.ToLower(strings.TrimPrefix(id, "models/")), ".", "-")
	if purpose == enum.CallPurposeSearch {
		// Every search service names its model "search".
		return []string{id}
	}
	names := []string{id}
	bare := id
	if maker, model, ok := strings.Cut(id, "/"); ok {
		switch {
		case strings.HasSuffix(id, "-gguf"):
			bare = id[strings.LastIndex(id, "/")+1:]
		case maker != "" && !strings.Contains(model, "/"):
			names = append(names, model)
			bare = model
		default:
			bare = ""
		}
	}
	if local := localName(strings.TrimSuffix(bare, "-gguf")); local != "" {
		names = append(names, "~"+local)
	}
	return slices.DeleteFunc(names, func(n string) bool { return n == "" })
}

// modelDate is the release date a model id may end in.
var modelDate = regexp.MustCompile(`[-@](20\d\d-?[01]\d-?[0-3]\d)$`)
