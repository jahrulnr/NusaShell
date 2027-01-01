package gguf

import (
	"bytes"
	"encoding/binary"
	"errors"
	"testing"
)

// file writes a GGUF header with the given metadata.
type file struct {
	bytes.Buffer
	keys    uint64
	tensors []string
}

func (f *file) put(v any) { _ = binary.Write(&f.Buffer, binary.LittleEndian, v) }
func (f *file) text(s string) {
	f.put(uint64(len(s)))
	f.WriteString(s)
}
func (f *file) word(k, v string)          { f.keys++; f.text(k); f.put(uint32(typeString)); f.text(v) }
func (f *file) number(k string, v uint32) { f.keys++; f.text(k); f.put(uint32(typeUint32)); f.put(v) }
func (f *file) truth(k string, v uint8)   { f.keys++; f.text(k); f.put(uint32(typeBool)); f.put(v) }
func (f *file) words(k string, v []string) {
	f.keys++
	f.text(k)
	f.put(uint32(typeArray))
	f.put(uint32(typeString))
	f.put(uint64(len(v)))
	for _, s := range v {
		f.text(s)
	}
}

func (f *file) done() *bytes.Reader {
	var out bytes.Buffer
	out.WriteString("GGUF")
	_ = binary.Write(&out, binary.LittleEndian, uint32(3))
	_ = binary.Write(&out, binary.LittleEndian, uint64(len(f.tensors)))
	_ = binary.Write(&out, binary.LittleEndian, f.keys)
	out.Write(f.Bytes())
	for _, name := range f.tensors {
		_ = binary.Write(&out, binary.LittleEndian, uint64(len(name)))
		out.WriteString(name)
		_ = binary.Write(&out, binary.LittleEndian, []uint32{2, 384, 0, 1, 0, 8, 0, 0}) // two sizes, a type, a place
	}
	return bytes.NewReader(out.Bytes())
}

func TestReadsWhatAModelSaysWhateverTheOrder(t *testing.T) {
	var f file
	f.words("tokenizer.ggml.tokens", []string{"a", "b", "a long token"})
	f.number("qwen35.block_count", 32)
	f.number("qwen35.embedding_length", 2560)
	f.number("qwen35.attention.head_count", 16)
	f.number("qwen35.attention.head_count_kv", 4)
	f.number("qwen35.attention.key_length", 256)
	f.number("qwen35.attention.value_length", 256)
	f.number("qwen35.full_attention_interval", 4)
	f.number("qwen35.context_length", 262144)
	f.word("tokenizer.chat_template", "{{ messages }}")
	f.word("general.architecture", "qwen35")
	f.word("general.name", " Frog ")
	got, err := Read(f.done())
	if err != nil {
		t.Fatal(err)
	}
	if got.Architecture != "qwen35" || got.Name != "Frog" || got.Context != 262144 || !got.ChatTemplate || got.Pooling != -1 {
		t.Fatalf("read %+v", got)
	}
	// 8 of the 32 layers look back: 8 × 4 heads × (256 + 256) × 2 bytes.
	if got.ContextBytes != 32<<10 {
		t.Fatalf("a token of context takes %d bytes", got.ContextBytes)
	}
}

func TestReadsEmbeddingDecisionAndProjectorFiles(t *testing.T) {
	var emb file
	emb.word("general.architecture", "bert")
	emb.number("bert.pooling_type", 1)
	emb.number("bert.embedding_length", 384)
	if got, err := Read(emb.done()); err != nil || got.Pooling != 1 || got.Dimensions != 384 || got.ContextBytes != 0 {
		t.Fatalf("embedding: %+v, %v", got, err)
	}
	var dec file
	dec.word("general.architecture", "modern-bert")
	dec.word("modern-bert.decision.type", "choice")
	if got, err := Read(dec.done()); err != nil || !got.Decision {
		t.Fatalf("decision: %+v, %v", got, err)
	}
	var rank file
	rank.word("general.architecture", "modern-bert")
	rank.tensors = []string{"token_embd.weight", "cls.weight", "cls.output.weight"}
	if got, err := Read(rank.done()); err != nil || !got.Scores {
		t.Fatalf("reranker: %+v, %v", got, err)
	}
	rank.tensors = []string{"token_embd.weight", "blk.0.attn_q.weight"}
	if got, err := Read(rank.done()); err != nil || got.Scores {
		t.Fatalf("no reranker: %+v, %v", got, err)
	}
	var proj file
	proj.word("general.architecture", "clip")
	proj.truth("clip.has_audio_encoder", 1)
	proj.truth("clip.has_vision_encoder", 0)
	if got, err := Read(proj.done()); err != nil || !got.Projector || !got.AudioInput || got.VisionInput || got.AudioOutput {
		t.Fatalf("projector: %+v, %v", got, err)
	}
}

func TestRefusesWhatIsNoModel(t *testing.T) {
	if _, err := Read(bytes.NewReader([]byte("<html>not found</html>"))); !errors.Is(err, ErrNotGGUF) {
		t.Fatalf("a web page read as %v", err)
	}
	if _, err := Read(bytes.NewReader(nil)); !errors.Is(err, ErrNotGGUF) {
		t.Fatalf("an empty file read as %v", err)
	}
	var f file
	f.word("general.architecture", "llama")
	whole := f.done()
	cut := make([]byte, whole.Size()-3)
	_, _ = whole.Read(cut)
	if _, err := Read(bytes.NewReader(cut)); err == nil {
		t.Fatal("a file that ends early was read")
	}
	// A length no model has must not be believed.
	var huge file
	huge.keys = 1
	huge.put(uint64(1) << 60)
	if _, err := Read(huge.done()); err == nil {
		t.Fatal("an impossible key length was believed")
	}
}
