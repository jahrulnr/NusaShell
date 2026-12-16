package coreaudio

import (
	"encoding/base64"
	"strings"
	"testing"
)

var wav = []byte("RIFF\x24\x00\x00\x00WAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00\x44\xac\x00\x00\x88\x58\x01\x00\x02\x00\x10\x00data\x00\x00\x00\x00")

func TestDecodeChunks(t *testing.T) {
	full := base64.StdEncoding.EncodeToString(wav)
	// Independently decodable chunks: split the bytes, encode each.
	mid := len(wav) / 2
	independent := []string{
		base64.StdEncoding.EncodeToString(wav[:mid]),
		base64.StdEncoding.EncodeToString(wav[mid:]),
	}
	// String fragments of one base64 payload (FakeAgents' shape), split
	// off a 4-character boundary.
	split := len(full)/2 + 1
	fragments := []string{full[:split], full[split:]}
	// Unpadded payload — the same bytes with the padding alphabet removed.
	unpadded := strings.TrimRight(full, "=")

	for _, tc := range []struct {
		name   string
		chunks []string
		want   []byte
	}{
		{"one blob", []string{full}, wav},
		{"independent chunks", independent, wav},
		{"string fragments", fragments, wav},
		{"unpadded blob", []string{unpadded}, wav},
		{"empty", nil, nil},
	} {
		got, err := DecodeChunks(tc.chunks)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if string(got) != string(tc.want) {
			t.Fatalf("%s: %d bytes, want %d", tc.name, len(got), len(tc.want))
		}
	}
	if _, err := DecodeChunks([]string{"!!!not-base64!!!"}); err == nil {
		t.Fatal("garbage decoded without error")
	}
}
