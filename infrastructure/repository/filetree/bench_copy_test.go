package repofiletree

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
)

// BenchmarkCopyTreeSmallFiles measures a 5,000-file tree copy with and
// without per-file fsync (durable) — J's before/after for the fsync
// removal. Point TMPDIR at a real disk for meaningful numbers; on
// tmpfs the fsync is nearly free and the two modes look alike.
func BenchmarkCopyTreeSmallFiles(b *testing.B) {
	dir := b.TempDir()
	src := filepath.Join(dir, "src")
	for i := range 5000 {
		writeFile(b, filepath.Join(src, fmt.Sprintf("f%04d.txt", i)), "x")
	}
	for _, durable := range []bool{true, false} {
		b.Run(fmt.Sprintf("durable=%v", durable), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; b.Loop(); i++ {
				dst := filepath.Join(dir, fmt.Sprintf("dst-%v-%d", durable, i))
				if err := NewLocal().CopyTree(context.Background(), src, dst, false, durable); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
