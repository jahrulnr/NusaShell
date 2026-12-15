package service

import (
	"bytes"
	"testing"
)

func ringSize(r *TerminalScrollback) int {
	n := 0
	for _, c := range r.Chunks() {
		n += len(c)
	}
	return n
}

func TestTerminalScrollbackKeepsNewestWithinCap(t *testing.T) {
	r := NewTerminalScrollback()
	chunk := bytes.Repeat([]byte("x"), 64<<10)
	for i := 0; i < 8; i++ { // 512 KiB written, cap is 256 KiB
		r.Write(chunk)
	}
	if got := ringSize(r); got > OwnerTerminalScrollbackSize {
		t.Fatalf("ring holds %d bytes, cap %d", got, OwnerTerminalScrollbackSize)
	}
	// The newest bytes survive: the tail of the last chunk is present.
	all := bytes.Join(r.Chunks(), nil)
	if !bytes.HasSuffix(all, chunk) {
		t.Fatal("ring lost the newest output")
	}
}

func TestTerminalScrollbackTrimsPartialHead(t *testing.T) {
	r := NewTerminalScrollback()
	r.Write(bytes.Repeat([]byte("a"), OwnerTerminalScrollbackSize))
	r.Write([]byte("b"))
	if got := ringSize(r); got != OwnerTerminalScrollbackSize {
		t.Fatalf("ring holds %d bytes, want exactly the cap", got)
	}
	all := bytes.Join(r.Chunks(), nil)
	if all[len(all)-1] != 'b' {
		t.Fatal("ring did not keep the newest byte")
	}
}

func TestTerminalScrollbackEmptyWrite(t *testing.T) {
	r := NewTerminalScrollback()
	r.Write(nil)
	r.Write([]byte{})
	if got := ringSize(r); got != 0 {
		t.Fatalf("ring holds %d bytes after empty writes", got)
	}
}

func TestCheckOwnerTerminalCaps(t *testing.T) {
	if err := CheckOwnerTerminalCaps(OwnerTerminalMaxPerPlace-1, OwnerTerminalMaxTotal-1); err != nil {
		t.Fatalf("under both caps refused: %v", err)
	}
	if err := CheckOwnerTerminalCaps(OwnerTerminalMaxPerPlace, 0); err != ErrOwnerTerminalPlaceCap {
		t.Fatalf("place cap = %v", err)
	}
	if err := CheckOwnerTerminalCaps(0, OwnerTerminalMaxTotal); err != ErrOwnerTerminalInstallCap {
		t.Fatalf("install cap = %v", err)
	}
	// The place cap reports first when both are hit.
	if err := CheckOwnerTerminalCaps(OwnerTerminalMaxPerPlace, OwnerTerminalMaxTotal); err != ErrOwnerTerminalPlaceCap {
		t.Fatalf("both caps = %v", err)
	}
}
