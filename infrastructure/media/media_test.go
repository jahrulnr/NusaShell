package media

import "testing"

// One rule names a payload for every caller: the bytes decide, and the
// extension settles what the byte sniffer cannot say alone. These are the
// shapes the tools meet — a voice note whose container sniffs as data, an
// MPEG-4 audio file the sniffer calls video, an Ogg stream that may be either.
func TestSniffMediaType(t *testing.T) {
	ftyp := func(brand string) []byte { return []byte("\x00\x00\x00\x18ftyp" + brand + "\x00\x00\x00\x00") }
	ogg := []byte("OggS\x00\x02\x00\x00\x00\x00\x00\x00\x00\x00")
	cases := []struct {
		name string
		path string
		raw  []byte
		want string
	}{
		{"m4a voice note", "voice.m4a", ftyp("M4A "), "audio/mp4"},
		{"m4a whose brand looks like mp4", "voice.m4a", ftyp("mp42isom"), "audio/mp4"},
		{"mp4 video", "clip.mp4", []byte("\x00\x00\x00\x18ftypmp42\x00\x00\x00\x00mp42isom"), "video/mp4"},
		{"ogg audio", "voice.ogg", ogg, "audio/ogg"},
		{"ogv video", "clip.ogv", ogg, "video/ogg"},
		{"aac stream", "voice.aac", []byte{0xFF, 0xF1, 0x50, 0x80, 0x00, 0x1F, 0xFC}, "audio/aac"},
		{"flac", "voice.flac", []byte("fLaC\x00\x00\x00\x22"), "audio/flac"},
		{"mp3", "voice.mp3", []byte("ID3\x04\x00\x00\x00\x00\x00\x00"), "audio/mpeg"},
		{"opus", "voice.opus", ogg, "audio/ogg"},
		{"quicktime", "clip.mov", ftyp("qt  "), "video/quicktime"},
		{"webm video", "clip.webm", []byte("\x1a\x45\xdf\xa3\x42\x86\x81\x01"), "video/webm"},
		{"weba audio", "voice.weba", []byte("\x1a\x45\xdf\xa3\x42\x86\x81\x01"), "audio/webm"},
		{"png", "shot.png", []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"), "image/png"},
		{"text", "notes.txt", []byte("hello there\n"), "text/plain"},
		{"unknown bytes", "blob", []byte{0x00, 0x01, 0x02, 0xFD, 0xFE, 0x81}, "application/octet-stream"},
	}
	for _, tc := range cases {
		if got := SniffMediaType(tc.raw, tc.path); got != tc.want {
			t.Errorf("%s (%s): SniffMediaType = %q, want %q", tc.name, tc.path, got, tc.want)
		}
	}
}

// The bytes decide whether a payload is words a model reads: text shapes the
// sniffer calls text, valid UTF-8 with no NUL, are text; a recognized magic
// number (pdf, a zip container, an image) or a non-UTF-8/NUL-bearing payload
// is a document only a parser could open. No name is consulted.
func TestIsTextPayload(t *testing.T) {
	cases := []struct {
		name string
		raw  []byte
		want bool
	}{
		{"markdown", []byte("# Title\n\n- a\n"), true},
		{"csv", []byte("a,b,c\n1,2,3\n"), true},
		{"html", []byte("<!doctype html><html><body>x</body></html>\n"), true},
		{"javascript", []byte("const a = 1;\nexport default a;\n"), true},
		{"json", []byte(`{"a":1}`), true},
		{"yaml", []byte("a: 1\nb:\n  - x\n"), true},
		{"rust source", []byte("fn main() { println!(\"hi\"); }\n"), true},
		{"ansi-colored log", []byte("\x1b[31mERROR\x1b[0m something failed\n"), true},
		{"svg markup", []byte(`<svg xmlns="http://www.w3.org/2000/svg"><rect/></svg>`), true},
		{"empty", nil, true},
		{"pdf", []byte("%PDF-1.7\n"), false},
		{"zip container", []byte{'P', 'K', 3, 4, 0x14, 0, 0, 0, 8, 0}, false},
		{"png", []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 0, 0, 0, 0x0d}, false},
		{"gzip", []byte{0x1f, 0x8b, 8, 0, 0, 0, 0, 0}, false},
		{"wasm", []byte{0, 'a', 's', 'm', 1, 0, 0, 0}, false},
		{"utf-16le", []byte{0xff, 0xfe, 'h', 0, 'i', 0}, false},
		{"text with a NUL byte", []byte("words\x00more"), false},
	}
	for _, tc := range cases {
		if got := IsTextPayload(tc.raw); got != tc.want {
			t.Errorf("%s: IsTextPayload = %v, want %v", tc.name, got, tc.want)
		}
	}
}
