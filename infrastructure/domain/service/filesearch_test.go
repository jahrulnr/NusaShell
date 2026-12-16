package service

import (
	"strings"
	"testing"
)

func TestFileChunksParagraphs(t *testing.T) {
	content := strings.Join([]string{
		"# Title", // 1
		"",        // 2 blank
		"First paragraph has enough words to be indexed by meaning search.", // 3
		"", // 4
		"", // 5
		"Second paragraph also clears the twenty rune minimum easily.", // 6
		"tail", // 7 — same paragraph (no blank before it)
	}, "\n")
	chunks := FileChunks(content)
	if len(chunks) != 2 {
		t.Fatalf("chunks = %d, want 2: %+v", len(chunks), chunks)
	}
	if chunks[0].StartLine != 3 || chunks[0].EndLine != 3 {
		t.Errorf("chunk0 lines = %d-%d, want 3-3", chunks[0].StartLine, chunks[0].EndLine)
	}
	if chunks[0].Text != "First paragraph has enough words to be indexed by meaning search." {
		t.Errorf("chunk0 text = %q", chunks[0].Text)
	}
	if chunks[1].StartLine != 6 || chunks[1].EndLine != 7 {
		t.Errorf("chunk1 lines = %d-%d, want 6-7", chunks[1].StartLine, chunks[1].EndLine)
	}
	if !strings.HasSuffix(chunks[1].Text, "\ntail") {
		t.Errorf("chunk1 text = %q", chunks[1].Text)
	}
}

func TestFileChunksDropsShortParagraphs(t *testing.T) {
	content := "tiny\n\n" + strings.Repeat("word ", 10) + "\n\n   \n\nalso tiny"
	chunks := FileChunks(content)
	if len(chunks) != 1 {
		t.Fatalf("chunks = %d, want 1: %+v", len(chunks), chunks)
	}
	if chunks[0].StartLine != 3 || chunks[0].EndLine != 3 {
		t.Errorf("lines = %d-%d, want 3-3", chunks[0].StartLine, chunks[0].EndLine)
	}
}

func TestFileChunksWhitespaceOnlyIsBlank(t *testing.T) {
	content := "first paragraph long enough to be indexed for sure.\n   \t \nsecond paragraph long enough to be indexed for sure."
	chunks := FileChunks(content)
	if len(chunks) != 2 {
		t.Fatalf("chunks = %d, want 2: %+v", len(chunks), chunks)
	}
	if chunks[1].StartLine != 3 {
		t.Errorf("chunk1 start = %d, want 3", chunks[1].StartLine)
	}
}

func TestFileChunksEmpty(t *testing.T) {
	for _, in := range []string{"", "\n\n", "short", "a\nb\n\n"} {
		if got := FileChunks(in); len(got) != 0 {
			t.Errorf("FileChunks(%q) = %+v, want none", in, got)
		}
	}
}

func TestFileChunksLongParagraphPieces(t *testing.T) {
	// 3 lines of 9000 runes each joined by newlines → 27002 runes →
	// pieces at rune 0, 8000, 16000, 24000.
	line := strings.Repeat("x", 9000)
	content := line + "\n" + line + "\n" + line
	chunks := FileChunks(content)
	if len(chunks) != 4 {
		t.Fatalf("chunks = %d, want 4", len(chunks))
	}
	for i, c := range chunks {
		if got := len([]rune(c.Text)); got > ThreadVectorRunes {
			t.Errorf("chunk %d runes = %d, over %d", i, got, ThreadVectorRunes)
		}
	}
	// piece 0 covers runes 0-7999 → inside line 1 (runes 0-8999)
	if chunks[0].StartLine != 1 || chunks[0].EndLine != 1 {
		t.Errorf("chunk0 lines = %d-%d, want 1-1", chunks[0].StartLine, chunks[0].EndLine)
	}
	// piece 1 covers 8000-15999 → crosses the \n at 9000 into line 2
	if chunks[1].StartLine != 1 || chunks[1].EndLine != 2 {
		t.Errorf("chunk1 lines = %d-%d, want 1-2", chunks[1].StartLine, chunks[1].EndLine)
	}
	// last piece ends inside line 3
	if chunks[3].StartLine != 3 || chunks[3].EndLine != 3 {
		t.Errorf("chunk3 lines = %d-%d, want 3-3", chunks[3].StartLine, chunks[3].EndLine)
	}
}

func TestFileMeaningFilter(t *testing.T) {
	hits := []FileMeaningHit{
		{Path: "b.txt", StartLine: 1, EndLine: 2, Score: 0.9},
		{Path: "a.txt", StartLine: 5, EndLine: 6, Score: 0.9}, // tie → path order
		{Path: "skip.txt", StartLine: 1, EndLine: 1, Score: 0.95},
		{Path: "low.txt", StartLine: 1, EndLine: 1, Score: 0.29},
		{Path: "c.txt", StartLine: 9, EndLine: 9, Score: 0.5},
	}
	got := FileMeaningFilter(hits, func(p string) bool { return p != "skip.txt" }, 10)
	if len(got) != 3 {
		t.Fatalf("hits = %+v", got)
	}
	if got[0].Path != "a.txt" || got[1].Path != "b.txt" || got[2].Path != "c.txt" {
		t.Errorf("order = %s, %s, %s", got[0].Path, got[1].Path, got[2].Path)
	}
	// nil include admits everything that clears the threshold
	if got := FileMeaningFilter(hits, nil, 10); len(got) != 4 {
		t.Fatalf("nil include hits = %d, want 4", len(got))
	}
	// limit caps after sorting
	if got := FileMeaningFilter(hits, nil, 2); len(got) != 2 || got[0].Path != "skip.txt" {
		t.Fatalf("limit hits = %+v", got)
	}
}
