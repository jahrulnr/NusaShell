package config

import (
	"encoding/json"
	"testing"
)

func TestParseBytes(t *testing.T) {
	cases := map[string]int64{
		"0":      0,
		"42":     42,
		"42B":    42,
		"1KiB":   1 << 10,
		"512MiB": 512 << 20,
		"2GiB":   2 << 30,
		"1TiB":   1 << 40,
		"3k":     3 << 10,
		"1.5GiB": 3 << 29,
	}
	for in, want := range cases {
		got, err := ParseBytes(in)
		if err != nil {
			t.Fatalf("ParseBytes(%q): %v", in, err)
		}
		if got != want {
			t.Fatalf("ParseBytes(%q) = %d, want %d", in, got, want)
		}
	}
	for _, bad := range []string{"", "abc", "10XB", "GiB", "-"} {
		if _, err := ParseBytes(bad); err == nil {
			t.Fatalf("ParseBytes(%q) should fail", bad)
		}
	}
}

func TestBytesJSONRoundTrip(t *testing.T) {
	var b Bytes
	if err := json.Unmarshal([]byte(`"512MiB"`), &b); err != nil {
		t.Fatal(err)
	}
	if b.Int64() != 512<<20 {
		t.Fatalf("got %d", b.Int64())
	}
	// A bare number is raw bytes.
	if err := json.Unmarshal([]byte(`1048576`), &b); err != nil {
		t.Fatal(err)
	}
	if b.Int64() != 1<<20 {
		t.Fatalf("got %d", b.Int64())
	}
	raw, err := json.Marshal(Bytes(2 << 30))
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != `"2GiB"` {
		t.Fatalf("marshal = %s, want \"2GiB\"", raw)
	}
}

func TestTerminalMemoryDefaults(t *testing.T) {
	c := NewConfig()
	if c.Terminal.Memory.Max.Int64() != 0 {
		t.Fatalf("max = %d, want 0 (automatic)", c.Terminal.Memory.Max.Int64())
	}
	if err := c.Terminal.validate(); err != nil {
		t.Fatal(err)
	}
}

func TestTerminalMemoryConfigSet(t *testing.T) {
	cfg, err := Validate([]byte(`{"terminal":{"memory":{"max":"256MiB"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Terminal.Memory.Max.Int64() != 256<<20 {
		t.Fatalf("max = %d", cfg.Terminal.Memory.Max.Int64())
	}
}

func TestTerminalMemoryRejectsBadMax(t *testing.T) {
	if _, err := Validate([]byte(`{"terminal":{"memory":{"max":"-1MiB"}}}`)); err == nil {
		t.Fatal("negative max must fail validation")
	}
}

func TestTerminalMemoryDropsRetiredKeys(t *testing.T) {
	cfg, err := Validate([]byte(`{"terminal":{"memory":{"per_job_max":"1GiB","max_workloads":4,"aggregate_fraction":0.5}}}`))
	if err != nil {
		t.Fatalf("a config carrying the retired workload keys must still load: %v", err)
	}
	if cfg.Terminal.Memory.Max.Int64() != 0 {
		t.Fatalf("max = %d, want 0 (automatic)", cfg.Terminal.Memory.Max.Int64())
	}
}
