package media

import (
	"encoding/binary"
	"math"
	"os"
	"testing"
)

func TestSeconds(t *testing.T) {
	file := func(name string) []byte {
		raw, err := os.ReadFile("../../test/media/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	// Two seconds of 16 kHz mono 16-bit, with the size a streaming encoder
	// leaves at its maximum.
	wav := []byte("RIFF\xff\xff\xff\xffWAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00\x80\x3e\x00\x00\x00\x7d\x00\x00\x02\x00\x10\x00data\xff\xff\xff\xff")
	wav = append(wav, make([]byte, 64000)...)
	// Ten MPEG-1 Layer III frames at 128 kbit/s and 44.1 kHz behind an ID3 tag.
	mp3 := append([]byte("ID3\x04\x00\x00\x00\x00\x00\x05"), make([]byte, 5)...)
	for range 10 {
		mp3 = append(mp3, append([]byte{0xff, 0xfb, 0x90, 0x00}, make([]byte, 413)...)...)
	}
	ogg := append([]byte("OggS\x00\x02\x00\x00\x00\x00\x00\x00\x00\x00OpusHead\x01\x01"), 0x38, 0x01) // 312 samples of pre-skip
	page := append([]byte("OggS\x00\x04"), binary.LittleEndian.AppendUint64(nil, 312+3*48000)...)
	ogg = append(ogg, page...)
	for name, c := range map[string]struct {
		raw  []byte
		want float64
	}{
		"m4a": {file("audio.m4a"), 1}, "mp4": {file("video.mp4"), 1}, "wav": {wav, 2},
		"mp3": {mp3, 10 * 1152.0 / 44100}, "opus": {ogg, 3},
		"png": {file("image.png"), 0}, "text": {[]byte("hello there"), 0}, "empty": {nil, 0},
		"cut mp4": {file("video.mp4")[:40], 0}, "cut wav": {wav[:20], 0}, "cut ogg": {ogg[:16], 0},
	} {
		if got := Seconds(c.raw); math.Abs(got-c.want) > 1e-9 {
			t.Errorf("%s: %v seconds, want %v", name, got, c.want)
		}
	}
}
