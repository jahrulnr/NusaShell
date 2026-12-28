package job

import (
	"slices"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// mediaProbeSets is the ordered probe plan for a send the provider refused
// over its media: each media modality the request carried — newest
// attachment first — alone, then all of them together when there is more
// than one. Only modalities the model currently accepts are candidates:
// one it already refuses or never declared was never sent as media, so the
// provider's refusal cannot be about it.
func mediaProbeSets(window []entity.Message, model entity.Model) [][]enum.Modality {
	var order []enum.Modality
	seen := map[enum.Modality]bool{}
	add := func(mod enum.Modality) {
		switch mod {
		case enum.ModalityImage, enum.ModalityAudio, enum.ModalityVideo, enum.ModalityFile:
		default:
			return
		}
		if seen[mod] || !model.AcceptsInput(mod) {
			return
		}
		seen[mod] = true
		order = append(order, mod)
	}
	for i := len(window) - 1; i >= 0; i-- {
		m := window[i]
		for _, a := range m.Attachments() {
			add(a.Modality())
		}
		for _, tc := range m.ToolCalls() {
			for _, a := range tc.OutputAttachments() {
				add(a.Modality())
			}
		}
	}
	var sets [][]enum.Modality
	for _, mod := range order {
		sets = append(sets, []enum.Modality{mod})
	}
	if len(order) > 1 {
		sets = append(sets, slices.Clone(order))
	}
	return sets
}
