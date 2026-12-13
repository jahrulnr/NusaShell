package repobackup

import (
	"bytes"
	"crypto/rand"
	"errors"
	"io"
	"strconv"
	"testing"
)

func sealRoundTrip(t *testing.T, size int) {
	t.Helper()
	plain := make([]byte, size)
	if _, err := rand.Read(plain); err != nil {
		t.Fatal(err)
	}
	var sealed bytes.Buffer
	if err := Seal(&sealed, bytes.NewReader(plain), "correct horse"); err != nil {
		t.Fatalf("Seal(%d): %v", size, err)
	}
	if !IsSealed(sealed.Bytes()[:len(envelopeMagic)]) {
		t.Fatalf("IsSealed false on %d-byte sealed output", size)
	}
	r, err := Unseal(bytes.NewReader(sealed.Bytes()), "correct horse")
	if err != nil {
		t.Fatalf("Unseal(%d): %v", size, err)
	}
	got, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("ReadAll(%d): %v", size, err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatalf("round trip %d bytes differ", size)
	}
}

func TestSealRoundTripSizes(t *testing.T) {
	for _, size := range []int{0, 1, 100, sealChunkSize, sealChunkSize + 1, 3 << 20} {
		t.Run(strconv.Itoa(size), func(t *testing.T) {
			sealRoundTrip(t, size)
		})
	}
}

func TestUnsealWrongPassword(t *testing.T) {
	var sealed bytes.Buffer
	if err := Seal(&sealed, bytes.NewReader([]byte("secret data")), "right"); err != nil {
		t.Fatal(err)
	}
	// The failure surfaces at Unseal — before any Read — because the first
	// chunk is authenticated eagerly.
	if _, err := Unseal(bytes.NewReader(sealed.Bytes()), "wrong"); !errors.Is(err, ErrWrongPasswordOrDamaged) {
		t.Fatalf("Unseal wrong password = %v, want ErrWrongPasswordOrDamaged", err)
	}
}

func TestUnsealDamaged(t *testing.T) {
	plain := bytes.Repeat([]byte("x"), 3*sealChunkSize+7)
	var sealed bytes.Buffer
	if err := Seal(&sealed, bytes.NewReader(plain), "pw"); err != nil {
		t.Fatal(err)
	}
	sealedBytes := sealed.Bytes()

	t.Run("bad magic", func(t *testing.T) {
		bad := append([]byte(nil), sealedBytes...)
		bad[0] = 'X'
		if _, err := Unseal(bytes.NewReader(bad), "pw"); !errors.Is(err, ErrWrongPasswordOrDamaged) {
			t.Fatalf("Unseal bad magic = %v", err)
		}
	})
	t.Run("flipped header byte", func(t *testing.T) {
		bad := append([]byte(nil), sealedBytes...)
		bad[10] ^= 0xff // inside the salt — same AAD, different key
		if _, err := Unseal(bytes.NewReader(bad), "pw"); !errors.Is(err, ErrWrongPasswordOrDamaged) {
			t.Fatalf("Unseal flipped salt = %v", err)
		}
	})
	t.Run("flipped first chunk byte", func(t *testing.T) {
		bad := append([]byte(nil), sealedBytes...)
		bad[envelopeHeaderSize+4] ^= 0xff
		if _, err := Unseal(bytes.NewReader(bad), "pw"); !errors.Is(err, ErrWrongPasswordOrDamaged) {
			t.Fatalf("Unseal flipped chunk = %v", err)
		}
	})
	t.Run("flipped later chunk byte", func(t *testing.T) {
		bad := append([]byte(nil), sealedBytes...)
		// Second chunk's ciphertext: header + len + first sealed chunk.
		second := envelopeHeaderSize + 4 + sealChunkSize + gcmTagSize + 4
		bad[second+10] ^= 0xff
		r, err := Unseal(bytes.NewReader(bad), "pw")
		if err != nil {
			t.Fatalf("Unseal: %v", err)
		}
		if _, err := io.ReadAll(r); !errors.Is(err, ErrWrongPasswordOrDamaged) {
			t.Fatalf("ReadAll flipped later chunk = %v", err)
		}
	})
	t.Run("truncated at chunk boundary", func(t *testing.T) {
		cut := envelopeHeaderSize + 4 + sealChunkSize + gcmTagSize
		r, err := Unseal(bytes.NewReader(sealedBytes[:cut]), "pw")
		if err != nil {
			t.Fatalf("Unseal: %v", err)
		}
		if _, err := io.ReadAll(r); !errors.Is(err, ErrWrongPasswordOrDamaged) {
			t.Fatalf("ReadAll truncated = %v", err)
		}
	})
	t.Run("truncated mid-chunk", func(t *testing.T) {
		cut := envelopeHeaderSize + 4 + (sealChunkSize+gcmTagSize)/2
		if _, err := Unseal(bytes.NewReader(sealedBytes[:cut]), "pw"); !errors.Is(err, ErrWrongPasswordOrDamaged) {
			// The cut lands inside the first chunk: Unseal itself fails.
			t.Fatalf("Unseal mid-chunk truncation = %v", err)
		}
	})
	t.Run("truncated header", func(t *testing.T) {
		if _, err := Unseal(bytes.NewReader(sealedBytes[:10]), "pw"); !errors.Is(err, ErrWrongPasswordOrDamaged) {
			t.Fatalf("Unseal short header = %v", err)
		}
	})
	t.Run("sealed length out of range", func(t *testing.T) {
		bad := append([]byte(nil), sealedBytes...)
		// First chunk's length prefix claims more than a chunk can hold.
		bad[envelopeHeaderSize] = 0xff
		bad[envelopeHeaderSize+1] = 0xff
		bad[envelopeHeaderSize+2] = 0xff
		bad[envelopeHeaderSize+3] = 0xff
		if _, err := Unseal(bytes.NewReader(bad), "pw"); !errors.Is(err, ErrWrongPasswordOrDamaged) {
			t.Fatalf("Unseal huge length = %v", err)
		}
	})
}

func TestSealRefusesEmptyPassword(t *testing.T) {
	var buf bytes.Buffer
	if err := Seal(&buf, bytes.NewReader([]byte("x")), ""); err == nil {
		t.Fatal("Seal accepted an empty password")
	}
}

func TestIsSealed(t *testing.T) {
	if IsSealed([]byte("PK\x03\x04rest")) {
		t.Fatal("IsSealed true on a zip")
	}
	if IsSealed([]byte("NSB")) {
		t.Fatal("IsSealed true on a short prefix")
	}
	var sealed bytes.Buffer
	if err := Seal(&sealed, bytes.NewReader([]byte("x")), "pw"); err != nil {
		t.Fatal(err)
	}
	if !IsSealed(sealed.Bytes()) {
		t.Fatal("IsSealed false on sealed output")
	}
}
