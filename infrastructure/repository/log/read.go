package repolog

import (
	"bufio"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

var _ drepo.LogReader = (*Logger)(nil)

// readRecord is the on-disk envelope with the payload kept raw.
type readRecord struct {
	Ts   string          `json:"ts"`
	Kind string          `json:"kind"`
	Data json.RawMessage `json:"data"`
}

// Read implements drepo.LogReader: newest first across the live
// active.jsonl, then sealed archives from the highest segment down.
// The mutex is held only while the active file and the segment list are
// read, so a read cannot race a rotation; sealed archives are immutable
// and are read unlocked. A line that fails to decode is skipped rather
// than failing the page, and reading stops as soon as the page is full.
func (l *Logger) Read(ctx context.Context, q drepo.LogQuery) ([]drepo.LogRecord, error) {
	limit := q.Limit
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	out := []drepo.LogRecord{}
	active, segs, err := l.snapshotActive()
	if err != nil {
		return nil, err
	}
	if err := l.readLinesFile(active, q, limit, &out); err != nil {
		return nil, err
	}
	for i := len(segs) - 1; i >= 0 && len(out) < limit; i-- {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		path := filepath.Join(l.dir, strconv.Itoa(segs[i])+".jsonl.gz")
		if err := l.readGzFile(path, q, limit, &out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// snapshotActive reads the live file's lines under the mutex and copies
// the segment list, so the rest of the read runs unlocked.
func (l *Logger) snapshotActive() ([][]byte, []int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	segs := append([]int{}, l.segs...)
	lines, err := readAllLines(filepath.Join(l.dir, activeFile), false)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, segs, nil
		}
		return nil, nil, err
	}
	return lines, segs, nil
}

// readLinesFile appends matching records from lines (file order) newest
// first until the page is full.
func (l *Logger) readLinesFile(lines [][]byte, q drepo.LogQuery, limit int, out *[]drepo.LogRecord) error {
	for i := len(lines) - 1; i >= 0 && len(*out) < limit; i-- {
		if rec, ok := decodeLine(lines[i], q); ok {
			*out = append(*out, rec)
		}
	}
	return nil
}

func (l *Logger) readGzFile(path string, q drepo.LogQuery, limit int, out *[]drepo.LogRecord) error {
	lines, err := readAllLines(path, true)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	return l.readLinesFile(lines, q, limit, out)
}

// Kinds implements drepo.LogReader over every retained record.
func (l *Logger) Kinds(ctx context.Context) ([]drepo.LogKindCount, error) {
	counts := map[string]int{}
	active, segs, err := l.snapshotActive()
	if err != nil {
		return nil, err
	}
	countKinds(active, counts)
	for _, seg := range slices.Backward(segs) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		lines, err := readAllLines(filepath.Join(l.dir, strconv.Itoa(seg)+".jsonl.gz"), true)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, err
		}
		countKinds(lines, counts)
	}
	out := make([]drepo.LogKindCount, 0, len(counts))
	for kind, n := range counts {
		out = append(out, drepo.LogKindCount{Kind: kind, Count: n})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Kind < out[j].Kind
	})
	return out, nil
}

func countKinds(lines [][]byte, counts map[string]int) {
	for _, line := range lines {
		var rec readRecord
		if json.Unmarshal(line, &rec) != nil || rec.Kind == "" {
			continue
		}
		counts[rec.Kind]++
	}
}

// decodeLine parses one line and applies q's filters. ok=false means the
// line is corrupt or filtered out — both skip, never fail the page.
func decodeLine(line []byte, q drepo.LogQuery) (drepo.LogRecord, bool) {
	var rec readRecord
	if json.Unmarshal(line, &rec) != nil || rec.Kind == "" {
		return drepo.LogRecord{}, false
	}
	if q.Kind != "" {
		if strings.HasSuffix(q.Kind, ".") {
			if !strings.HasPrefix(rec.Kind, q.Kind) {
				return drepo.LogRecord{}, false
			}
		} else if rec.Kind != q.Kind {
			return drepo.LogRecord{}, false
		}
	}
	if q.Text != "" && !strings.Contains(strings.ToLower(string(line)), strings.ToLower(q.Text)) {
		return drepo.LogRecord{}, false
	}
	at, err := time.Parse(time.RFC3339Nano, rec.Ts)
	if err != nil {
		return drepo.LogRecord{}, false
	}
	if !q.Before.IsZero() && !at.Before(q.Before) {
		return drepo.LogRecord{}, false
	}
	return drepo.LogRecord{At: at, Kind: rec.Kind, Data: rec.Data}, true
}

// readAllLines loads a whole log file's lines. gz selects the gzip
// archives. ReadString keeps huge single-line records from hitting
// scanner caps, matching prepareActive.
func readAllLines(path string, gz bool) ([][]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var r io.Reader = f
	if gz {
		zr, err := gzip.NewReader(f)
		if err != nil {
			return nil, err
		}
		defer zr.Close()
		r = zr
	}
	br := bufio.NewReader(r)
	var lines [][]byte
	for {
		part, err := br.ReadString('\n')
		if len(part) > 0 {
			line := strings.TrimSuffix(part, "\n")
			if strings.TrimSpace(line) != "" {
				lines = append(lines, []byte(strings.TrimSpace(line)))
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return lines, nil
			}
			return nil, err
		}
	}
}
