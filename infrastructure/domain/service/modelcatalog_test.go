package service

import (
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// Audio output is a speech model only when it is the model's sole output:
// the dedicated speech endpoints serve text-in/audio-out, so a model that
// also returns text is a chat model with audio output instead.
func TestAudioOutputModelType(t *testing.T) {
	for _, tc := range []struct {
		name    string
		outputs []enum.Modality
		want    enum.ModelType
	}{
		{"audio alone is speech", []enum.Modality{enum.ModalityAudio}, enum.ModelTypeSpeech},
		{"audio with text is chat", []enum.Modality{enum.ModalityText, enum.ModalityAudio}, ""},
		{"audio with file is not speech", []enum.Modality{enum.ModalityAudio, enum.ModalityFile}, ""},
		{"text alone is chat", []enum.Modality{enum.ModalityText}, ""},
		{"image alone is not this rule's answer", []enum.Modality{enum.ModalityImage}, ""},
		{"no outputs", nil, ""},
	} {
		if got := AudioOutputModelType(tc.outputs); got != tc.want {
			t.Errorf("%s: AudioOutputModelType(%v) = %q, want %q", tc.name, tc.outputs, got, tc.want)
		}
	}
}

// Music is audio output billed per request with no token price — the
// Lyria shape. Token-priced audio chat stays chat, audio-alone speech,
// and an unproven price card never classifies as music; every non-music
// answer defers to AudioOutputModelType.
func TestMusicModelType(t *testing.T) {
	card := func(t *testing.T, in, out, cr, cw float64, other bool) *valueobject.Pricing {
		t.Helper()
		p, err := valueobject.NewPricing(in, out, cr, cw, other)
		if err != nil {
			t.Fatal(err)
		}
		return &p
	}
	textAudio := []enum.Modality{enum.ModalityText, enum.ModalityAudio}
	audioOnly := []enum.Modality{enum.ModalityAudio}
	for _, tc := range []struct {
		name       string
		outputs    []enum.Modality
		perRequest bool
		pricing    *valueobject.Pricing
		want       enum.ModelType
	}{
		{"text+audio per-request is music", textAudio, true,
			card(t, 0, 0, 0, 0, true), enum.ModelTypeMusic},
		{"audio alone per-request is music", audioOnly, true,
			card(t, 0, 0, 0, 0, true), enum.ModelTypeMusic},
		{"text+audio token-priced stays chat", textAudio, false,
			card(t, 2.8, 8.8, 0, 0, true), ""},
		{"text+audio per-request plus token price stays chat", textAudio, true,
			card(t, 2.8, 8.8, 0, 0, true), ""},
		{"per-request without audio is not music", []enum.Modality{enum.ModalityText}, true,
			card(t, 0, 0, 0, 0, true), ""},
		{"no audio output is not music", []enum.Modality{enum.ModalityImage}, true,
			card(t, 0, 0, 0, 0, true), ""},
		{"undeclared price never proves music", textAudio, true, nil, ""},
		{"no per-request price stays chat", textAudio, false,
			card(t, 0, 0, 0, 0, false), ""},
		{"cache-priced card counts as token priced", textAudio, true,
			card(t, 0, 0, 0.5, 0, true), ""},
	} {
		if got := MusicModelType(tc.outputs, tc.perRequest, tc.pricing); got != tc.want {
			t.Errorf("%s: MusicModelType = %q, want %q", tc.name, got, tc.want)
		}
	}
}
