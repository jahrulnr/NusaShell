package repoupload

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"testing"
)

func TestImportRoundTripAndConflict(t *testing.T) {
	ctx := context.Background()
	store, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	data := []byte("upload-bytes")
	sum := sha256.Sum256(data)
	if err := store.Import(ctx, "u_testimport01", "report final.pdf", "application/pdf", hex.EncodeToString(sum[:]), data); err != nil {
		t.Fatalf("Import: %v", err)
	}
	if err := store.Import(ctx, "u_testimport01", "report final.pdf", "application/pdf", hex.EncodeToString(sum[:]), data); err != nil {
		t.Fatalf("identical re-import: %v", err)
	}
	att, err := store.Get(ctx, "u_testimport01")
	if err != nil {
		t.Fatal(err)
	}
	if att.Name() != "report final.pdf" || att.MediaType() != "application/pdf" {
		t.Fatalf("attachment = %+v", att)
	}
	read, mime, err := store.Read(ctx, "u_testimport01")
	if err != nil || string(read) != "upload-bytes" || mime != "application/pdf" {
		t.Fatalf("read = %q %s %v", read, mime, err)
	}
	d1, err := store.ImportDigest(ctx, "u_testimport01")
	if err != nil {
		t.Fatal(err)
	}
	d2, _ := store.ImportDigest(ctx, "u_testimport01")
	if d1 != d2 {
		t.Fatal("digest unstable")
	}
	if err := store.Import(ctx, "u_testimport01", "report final.pdf", "application/pdf", hex.EncodeToString(sum[:]), []byte("changed")); err == nil {
		t.Fatal("different content must conflict")
	}
	// Wrong declared digest refuses before any write.
	other := sha256.Sum256([]byte("other"))
	if err := store.Import(ctx, "u_testimport02", "x.bin", "application/octet-stream", hex.EncodeToString(other[:]), data); err == nil {
		t.Fatal("digest mismatch must refuse")
	}
}
