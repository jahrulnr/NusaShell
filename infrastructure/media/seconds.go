package media

import (
	"bytes"
	"encoding/binary"
)

// Seconds reads how long an audio or video file plays from its headers:
// WAV, MP3, Ogg Opus and Vorbis, FLAC, and MP4. It answers 0 for a format
// that does not say, such as a WebM recording, and for a damaged file.
func Seconds(raw []byte) float64 {
	switch {
	case len(raw) >= 12 && string(raw[:4]) == "RIFF" && string(raw[8:12]) == "WAVE":
		return wavSeconds(raw)
	case bytes.HasPrefix(raw, []byte("OggS")):
		return oggSeconds(raw)
	case bytes.HasPrefix(raw, []byte("fLaC")):
		return flacSeconds(raw)
	case len(raw) >= 12 && string(raw[4:8]) == "ftyp":
		return mp4Seconds(raw)
	}
	return mp3Seconds(raw)
}

// wavSeconds divides the data chunk by the byte rate. A streamed WAV may
// carry a chunk size that was never filled in, so the file's end bounds it.
func wavSeconds(raw []byte) float64 {
	var byteRate uint32
	for at := 12; at+8 <= len(raw); {
		size := int(binary.LittleEndian.Uint32(raw[at+4:]))
		body := raw[at+8:]
		switch string(raw[at : at+4]) {
		case "fmt ":
			if len(body) >= 12 {
				byteRate = binary.LittleEndian.Uint32(body[8:])
			}
		case "data":
			if byteRate == 0 {
				return 0
			}
			return float64(min(size, len(body))) / float64(byteRate)
		}
		if size > len(body) {
			return 0
		}
		at += 8 + size + size%2
	}
	return 0
}

// oggSeconds reads the last page's position, counted in samples: 48000 a
// second for Opus, the stream's own rate for Vorbis.
func oggSeconds(raw []byte) float64 {
	rate := 0.0
	skip := uint64(0)
	head := raw[:min(len(raw), 512)]
	if at := bytes.Index(head, []byte("OpusHead")); at >= 0 && len(raw) >= at+12 {
		rate = 48000
		skip = uint64(binary.LittleEndian.Uint16(raw[at+10:]))
	} else if at := bytes.Index(head, []byte("\x01vorbis")); at >= 0 && len(raw) >= at+16 {
		rate = float64(binary.LittleEndian.Uint32(raw[at+12:]))
	}
	last := bytes.LastIndex(raw, []byte("OggS"))
	if rate == 0 || last < 0 || len(raw) < last+14 {
		return 0
	}
	samples := binary.LittleEndian.Uint64(raw[last+6:])
	if samples == 1<<64-1 || samples < skip {
		return 0
	}
	return float64(samples-skip) / rate
}

// flacSeconds reads STREAMINFO: a 20-bit rate and a 36-bit sample count.
func flacSeconds(raw []byte) float64 {
	if len(raw) < 26 {
		return 0
	}
	packed := binary.BigEndian.Uint64(raw[18:])
	rate, samples := packed>>44, packed&(1<<36-1)
	if rate == 0 {
		return 0
	}
	return float64(samples) / float64(rate)
}

// mp4Seconds finds moov/mvhd and divides its duration by its timescale.
func mp4Seconds(raw []byte) float64 {
	moov := mp4Box(raw, "moov")
	mvhd := mp4Box(moov, "mvhd")
	if len(mvhd) < 20 {
		return 0
	}
	scale, duration := binary.BigEndian.Uint32(mvhd[12:]), uint64(binary.BigEndian.Uint32(mvhd[16:]))
	if mvhd[0] == 1 {
		if len(mvhd) < 32 {
			return 0
		}
		scale, duration = binary.BigEndian.Uint32(mvhd[20:]), binary.BigEndian.Uint64(mvhd[24:])
	}
	if scale == 0 || duration == 1<<32-1 || duration == 1<<64-1 {
		return 0
	}
	return float64(duration) / float64(scale)
}

// mp4Box answers the body of the first box of a kind, nil when there is none.
func mp4Box(raw []byte, kind string) []byte {
	for len(raw) >= 8 {
		size, head := uint64(binary.BigEndian.Uint32(raw)), uint64(8)
		if size == 1 && len(raw) >= 16 {
			size, head = binary.BigEndian.Uint64(raw[8:]), 16
		}
		if size == 0 {
			size = uint64(len(raw))
		}
		if size < head || size > uint64(len(raw)) {
			return nil
		}
		if string(raw[4:8]) == kind {
			return raw[head:size]
		}
		raw = raw[size:]
	}
	return nil
}

var (
	mp3Rates = [3]int{44100, 48000, 32000}
	// The kbit/s of Layer III by index, for MPEG 1 and for MPEG 2 and 2.5.
	mp3Bits1 = [15]int{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320}
	mp3Bits2 = [15]int{0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160}
)

// mp3Seconds walks the Layer III frames and adds up what each one plays. The
// walk has to begin on a frame and keep finding them, or the bytes are not
// an MP3.
func mp3Seconds(raw []byte) float64 {
	at := 0
	if len(raw) >= 10 && string(raw[:3]) == "ID3" {
		at = 10 + int(raw[6]&0x7f)<<21 + int(raw[7]&0x7f)<<14 + int(raw[8]&0x7f)<<7 + int(raw[9]&0x7f)
	}
	seconds, frames := 0.0, 0
	for at >= 0 && at+4 <= len(raw) {
		h := raw[at : at+4]
		version, layer := h[1]>>3&3, h[1]>>1&3
		bits, rate := int(h[2]>>4), int(h[2]>>2&3)
		if h[0] != 0xff || h[1]&0xe0 != 0xe0 || version == 1 || layer != 1 || bits == 0 || bits == 15 || rate == 3 {
			break
		}
		samples, hz, kbit := 1152, mp3Rates[rate], mp3Bits1[bits]
		if version != 3 {
			samples, hz, kbit = 576, hz/2, mp3Bits2[bits]
			if version == 0 {
				hz /= 2
			}
		}
		seconds += float64(samples) / float64(hz)
		frames++
		at += samples/8*kbit*1000/hz + int(h[2]>>1&1)
	}
	if frames < 2 {
		return 0
	}
	return seconds
}
