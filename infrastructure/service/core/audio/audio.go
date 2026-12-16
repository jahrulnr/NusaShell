// Package coreaudio holds what the audio-carrying adapters share: the
// tolerant base64 decode for providers that stream audio as delta chunks.
package coreaudio

import (
	"encoding/base64"
	"strings"

	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// DecodeChunks turns a provider's base64 audio fragments into bytes. The
// OpenRouter cookbook decodes each delta.audio.data chunk on its own and
// joins the bytes; the voice guide treats the chunks as fragments of one
// base64 string. Chunk boundaries are kept until here: strictly
// decodable chunks join per chunk, anything else is concatenated and
// decoded once. Per-chunk decode cannot misfire on string fragments —
// base64 groups are self-contained, so aligned fragments decode to the
// same bytes either way, and unaligned ones fail into the concatenated
// path.
func DecodeChunks(chunks []string) ([]byte, error) {
	if len(chunks) == 0 {
		return nil, nil
	}
	var joined strings.Builder
	perChunk := true
	var out []byte
	for _, c := range chunks {
		joined.WriteString(c)
		if perChunk {
			raw, err := base64.StdEncoding.DecodeString(c)
			if err != nil {
				perChunk = false
				out = nil
			} else {
				out = append(out, raw...)
			}
		}
	}
	if perChunk {
		return out, nil
	}
	// Providers disagree on padding too — try the padded alphabet, then
	// the raw one, on the concatenated payload.
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding} {
		if raw, err := enc.DecodeString(joined.String()); err == nil {
			return raw, nil
		}
	}
	return nil, apperror.New(502, "provider answered undecodable audio", nil)
}
