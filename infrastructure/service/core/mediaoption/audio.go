package coremediaoption

import (
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// audio answers the defaults a speech, speech-to-text, or music model
// takes. They are not provider metadata: they are the fields the speech,
// transcription, and music adapters send for the provider's API family,
// so the list follows what those adapters translate. A saved default
// fills only a field the request left empty. One implicit endpoint,
// never aggregated: no aggregator routes speech by upstream.
func audio(prov *aggregate.Provider, media enum.ModelType) valueobject.MediaCapabilities {
	family := prov.APIFamily()
	if family == enum.APIAnthropic {
		return valueobject.MediaCapabilities{Reason: "This provider's API has no " + media.String() + " surface."}
	}
	if media == enum.ModelTypeMusic {
		return valueobject.MediaCapabilities{Endpoints: []valueobject.MediaEndpoint{{Options: []valueobject.MediaOptionDescriptor{
			{Key: "duration", Label: "Duration (seconds)", Kind: valueobject.MediaOptionInteger, Min: new(1.0), Max: new(180.0),
				Description: "Target length of the track in seconds; the model may return a shorter one."},
		}}}}
	}
	var opts []valueobject.MediaOptionDescriptor
	switch {
	case media == enum.ModelTypeTranscription:
		opts = []valueobject.MediaOptionDescriptor{
			{Key: "language", Label: "Language", Kind: valueobject.MediaOptionString, MaxLength: 16,
				Description: "The spoken language as an ISO-639-1 code, such as id or en. Empty lets the model detect it."},
			{Key: "prompt", Label: "Vocabulary hint", Kind: valueobject.MediaOptionString,
				Description: "Names, terms, or context the audio is likely to hold, so they are spelled right."},
		}
	case family == enum.APIGemini:
		opts = []valueobject.MediaOptionDescriptor{
			{Key: "voice", Label: "Voice", Kind: valueobject.MediaOptionString, MaxLength: 64,
				Description: "A prebuilt voice name, such as Kore or Puck. Empty uses Kore."},
			{Key: "instructions", Label: "Delivery", Kind: valueobject.MediaOptionString,
				Description: "How to read the text, such as calm and slow. It is placed before the text."},
		}
	case media == enum.ModelTypeSpeech && enum.Mistral.MatchesEndpoint(prov.Endpoint()):
		opts = []valueobject.MediaOptionDescriptor{
			{Key: "voice", Label: "Voice", Kind: valueobject.MediaOptionString, MaxLength: 64,
				Description: "A Mistral voice id. Empty uses the provider's default."},
		}
	default:
		opts = []valueobject.MediaOptionDescriptor{
			{Key: "voice", Label: "Voice", Kind: valueobject.MediaOptionString, MaxLength: 64,
				Description: "A voice id the provider takes, such as alloy or nova on OpenAI. Empty uses the provider's default (alloy on OpenAI)."},
			{Key: "instructions", Label: "Delivery", Kind: valueobject.MediaOptionString,
				Description: "Tone and pace guidance, for models that take it."},
			{Key: "speed", Label: "Speed", Kind: valueobject.MediaOptionNumber, Min: new(0.25), Max: new(4.0),
				Description: "1 is normal."},
		}
	}
	return valueobject.MediaCapabilities{Endpoints: []valueobject.MediaEndpoint{{Options: opts}}}
}
