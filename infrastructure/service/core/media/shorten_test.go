package coremedia

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// Each letter is one token here. The limit holds for every text by itself:
// many short texts together may pass it.
func TestShortenKeepsWhatTheModelReads(t *testing.T) {
	const limit = 512
	sent := 0
	send := func(texts []string) ([]int, error) {
		sent++
		var got []int
		for _, s := range texts {
			if len(s) > limit {
				return nil, fmt.Errorf("input (%d tokens) is too large to process. increase the physical batch size (current batch size: %d)", len(s), limit)
			}
			got = append(got, len(s))
		}
		return got, nil
	}
	many := make([]string, 17)
	for i := range many {
		many[i] = strings.Repeat("a", 300)
	}
	got, err := Shorten(context.Background(), many, send)
	if err != nil || sent != 1 || got[0] != 300 {
		t.Fatalf("short texts were touched: %v, %v after %d calls", got, err, sent)
	}
	sent = 0
	got, err = Shorten(context.Background(), []string{strings.Repeat("a", 540), "short"}, send)
	if err != nil || got[0] < 400 || got[1] != 5 || sent != 2 {
		t.Fatalf("a text just over the limit kept %v (%v) after %d calls", got, err, sent)
	}
	got, err = Shorten(context.Background(), []string{strings.Repeat("é", 9000)}, send)
	if err != nil || got[0] < 400 {
		t.Fatalf("a long text kept %v, %v", got, err)
	}
	down := errors.New("down")
	if _, err = Shorten(context.Background(), many, func([]string) (int, error) { return 0, down }); !errors.Is(err, down) {
		t.Fatalf("another error became %v", err)
	}
	stuck := errors.New("request (900 tokens) exceeds the available context size (512 tokens)")
	if _, err = Shorten(context.Background(), many, func([]string) (int, error) { return 0, stuck }); !errors.Is(err, stuck) {
		t.Fatalf("a question that is too long by itself became %v", err)
	}
}
