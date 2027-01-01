// Package gguf reads what a GGUF model file says about itself: its design,
// its context, and what it takes and answers. It reads the metadata at the
// front of the file and never the weights.
package gguf

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// Value types of the GGUF metadata section.
const (
	typeUint8 = iota
	typeInt8
	typeUint16
	typeInt16
	typeUint32
	typeInt32
	typeFloat32
	typeBool
	typeString
	typeArray
	typeUint64
	typeInt64
	typeFloat64
)

var sizes = map[uint32]int64{
	typeUint8: 1, typeInt8: 1, typeUint16: 2, typeInt16: 2, typeUint32: 4, typeInt32: 4,
	typeFloat32: 4, typeBool: 1, typeUint64: 8, typeInt64: 8, typeFloat64: 8,
}

// Bounds a damaged or hostile file cannot pass.
const (
	maxKeys   = 1 << 16
	maxKeyLen = 1 << 16
	maxString = 64 << 20
	maxArray  = 1 << 28
)

// ErrNotGGUF is a file that is not a GGUF model, such as an error page saved
// under a model's name.
var ErrNotGGUF = errors.New("the file is not a GGUF model")

// ReadFile reads the metadata of the file at path.
func ReadFile(path string) (dservice.LlamaGGUF, error) {
	f, err := os.Open(path)
	if err != nil {
		return dservice.LlamaGGUF{}, err
	}
	defer f.Close()
	return Read(f)
}

// Read reads GGUF metadata from r.
func Read(r io.Reader) (dservice.LlamaGGUF, error) {
	out := dservice.LlamaGGUF{Pooling: -1}
	d := &decoder{r: bufio.NewReaderSize(r, 1<<20)}
	var magic [4]byte
	if _, err := io.ReadFull(d.r, magic[:]); err != nil || string(magic[:]) != "GGUF" {
		return out, ErrNotGGUF
	}
	version := d.u32()
	if d.err == nil && (version < 2 || version > 3) {
		return out, fmt.Errorf("the file is GGUF version %d, which is not supported", version)
	}
	tensors := d.u64()
	keys := d.u64()
	if d.err != nil || keys > maxKeys {
		return out, fmt.Errorf("the model file is damaged")
	}
	// The values needed, whatever the order the file lists them in: most are
	// named after the design, which may come later.
	numbers := map[string]int64{}
	words := map[string]string{}
	for range keys {
		key := d.str(maxKeyLen)
		t := d.u32()
		switch t {
		case typeString:
			if wantedWord(key) {
				words[key] = d.str(maxString)
			} else {
				d.skipString()
			}
		case typeArray:
			d.skipArray()
		default:
			n, ok := d.number(t)
			if ok {
				numbers[key] = n
			}
		}
		if d.err != nil {
			return out, fmt.Errorf("the model file is damaged: %w", d.err)
		}
	}
	out.Scores = d.scores(tensors)
	arch := words["general.architecture"]
	out.Architecture = arch
	out.Name = strings.TrimSpace(words["general.name"])
	out.Context = int(numbers[arch+".context_length"])
	out.Dimensions = int(numbers[arch+".embedding_length"])
	if v, ok := numbers[arch+".embedding_length_out"]; ok && v > 0 {
		out.Dimensions = int(v)
	}
	out.ContextBytes = contextBytes(arch, numbers)
	if v, ok := numbers[arch+".pooling_type"]; ok {
		out.Pooling = int(v)
	}
	_, decisionWord := words[arch+".decision.type"]
	_, decisionNumber := numbers[arch+".decision.type"]
	out.Decision = decisionWord || decisionNumber
	out.ChatTemplate = words["tokenizer.chat_template"] != ""
	if arch == "clip" || strings.HasPrefix(words["general.type"], "mmproj") {
		out.Projector = true
		out.AudioInput = numbers["clip.has_audio_encoder"] != 0
		out.AudioOutput = numbers["clip.has_gen_audio_encoder"] != 0 || numbers["clip.has_gen_audio_decoder"] != 0
		out.VisionInput = numbers["clip.has_vision_encoder"] != 0
	}
	return out, nil
}

// scores looks through the names of the model's parts for the head that
// turns a text into a score. Rerankers have one, also where the file forgot
// to say that it is one. A list that cannot be read answers no: the values
// above are complete without it.
func (d *decoder) scores(tensors uint64) bool {
	if tensors > maxKeys {
		return false
	}
	for range tensors {
		name := d.str(maxKeyLen)
		dims := d.u32()
		if d.err != nil || dims > 8 {
			return false
		}
		d.skip(int64(dims)*8 + 4 + 8) // its shape, type, and place
		if name == "cls.weight" || name == "cls.output.weight" {
			return d.err == nil
		}
	}
	return false
}

// contextBytes is what one token of context takes: a key and a value, two
// bytes a number, in every layer that looks back over the whole text. A
// design that looks back over less is counted as if it did not, so the
// figure can be too high and never too low. 0 when the file lacks the facts.
func contextBytes(arch string, n map[string]int64) int64 {
	layers, width, heads := n[arch+".block_count"], n[arch+".embedding_length"], n[arch+".attention.head_count"]
	if layers <= 0 || width <= 0 || heads <= 0 {
		return 0
	}
	shared := heads
	if v := n[arch+".attention.head_count_kv"]; v > 0 {
		shared = v
	}
	key, value := width/heads, width/heads
	if v := n[arch+".attention.key_length"]; v > 0 {
		key = v
	}
	if v := n[arch+".attention.value_length"]; v > 0 {
		value = v
	}
	if every := n[arch+".full_attention_interval"]; every > 1 {
		layers = (layers + every - 1) / every
	}
	return layers * shared * (key + value) * 2
}

func wantedWord(key string) bool {
	return key == "general.architecture" || key == "general.name" || key == "general.type" ||
		key == "tokenizer.chat_template" || strings.HasSuffix(key, ".decision.type")
}

type decoder struct {
	r   *bufio.Reader
	err error
	buf [8]byte
}

func (d *decoder) bytes(n int) []byte {
	if d.err == nil {
		_, d.err = io.ReadFull(d.r, d.buf[:n])
	}
	if d.err != nil {
		clear(d.buf[:])
	}
	return d.buf[:n]
}

func (d *decoder) u32() uint32 { return binary.LittleEndian.Uint32(d.bytes(4)) }
func (d *decoder) u64() uint64 { return binary.LittleEndian.Uint64(d.bytes(8)) }

func (d *decoder) str(limit uint64) string {
	n := d.u64()
	if d.err != nil {
		return ""
	}
	if n > limit {
		d.err = fmt.Errorf("a text of %d bytes", n)
		return ""
	}
	b := make([]byte, n)
	_, d.err = io.ReadFull(d.r, b)
	return string(b)
}

func (d *decoder) skip(n int64) {
	if d.err == nil {
		_, d.err = io.CopyN(io.Discard, d.r, n)
	}
}

func (d *decoder) skipString() {
	n := d.u64()
	if d.err == nil && n > maxString {
		d.err = fmt.Errorf("a text of %d bytes", n)
	}
	d.skip(int64(n))
}

func (d *decoder) skipArray() {
	t, n := d.u32(), d.u64()
	if d.err != nil {
		return
	}
	if n > maxArray {
		d.err = fmt.Errorf("a list of %d entries", n)
		return
	}
	if size, ok := sizes[t]; ok {
		d.skip(size * int64(n))
		return
	}
	if t != typeString {
		d.err = fmt.Errorf("a list of an unknown type %d", t)
		return
	}
	for range n {
		d.skipString()
		if d.err != nil {
			return
		}
	}
}

// number reads any scalar as an integer; ok is false for a fraction.
func (d *decoder) number(t uint32) (int64, bool) {
	switch t {
	case typeUint8:
		return int64(d.bytes(1)[0]), true
	case typeInt8:
		return int64(int8(d.bytes(1)[0])), true
	case typeBool:
		return int64(d.bytes(1)[0]), true
	case typeUint16:
		return int64(binary.LittleEndian.Uint16(d.bytes(2))), true
	case typeInt16:
		return int64(int16(binary.LittleEndian.Uint16(d.bytes(2)))), true
	case typeUint32:
		return int64(d.u32()), true
	case typeInt32:
		return int64(int32(d.u32())), true
	case typeUint64, typeInt64:
		return int64(d.u64()), true
	case typeFloat32:
		d.skip(4)
	case typeFloat64:
		d.skip(8)
	default:
		if d.err == nil {
			d.err = fmt.Errorf("a value of an unknown type %d", t)
		}
	}
	return 0, false
}
