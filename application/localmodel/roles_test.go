package localmodel

import (
	"reflect"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/config"
)

// roleCoverage names, for every ModelsConfig role, the path a refused
// call takes: the gate check that stops it and the test that proves the
// adapter saw zero calls. A new role field without an entry fails here —
// that is the bypass guard: nobody can add a model assignment that skips
// the local-models-only rule without saying where it is refused.
var roleCoverage = map[string]string{
	"Threads":       "resolveProvider → LocalGate.Admit (turn, resume, wake); job turn tests",
	"Chat":          "channel rooms resolve through the same resolveProvider → Admit",
	"Worker":        "worker rooms resolve through resolveProvider → Admit; spawn refuses earlier",
	"Utility":       "Generate/GenerateUsage → resolveProvider → Admit (title, git message, hello)",
	"Embedding":     "services.Embedding = Embedding(inner, gate); threadsearch/filesearch/memory declare content",
	"Rerank":        "services.Rerank = Rerank(inner, gate); memory recall declares scope",
	"Transcription": "services.Transcription = Transcription(inner, gate); offline engines are not wrapped by design",
	"Image":         "services.Image = Image(inner, gate)",
	"Video":         "services.Video = Video(inner, gate)",
	"Speech":        "services.Speech = Speech(inner, gate)",
	"Music":         "services.Music = Music(inner, gate)",
	"Vision":        "media Describer/Descriptions = Description(inner, gate); vision route declares conversationId/projectId",
	"Guard":         "decision = Decision(inner, gate); guard scope declares the room",
}

func TestEveryModelRoleHasARefusalPath(t *testing.T) {
	typ := reflect.TypeOf(config.ModelsConfig{})
	for i := 0; i < typ.NumField(); i++ {
		name := typ.Field(i).Name
		if _, ok := roleCoverage[name]; !ok {
			t.Errorf("models.%s has no local-models-only refusal path; add it to roleCoverage", name)
		}
	}
	for name := range roleCoverage {
		found := false
		for i := 0; i < typ.NumField(); i++ {
			if typ.Field(i).Name == name {
				found = true
			}
		}
		if !found {
			t.Errorf("roleCoverage names %q, which is not a ModelsConfig field", name)
		}
	}
}
