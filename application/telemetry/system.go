package apptelemetry

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

// StoragePart is one top-level storage entry's footprint: a directory
// by its own name, or a file group (database, whatsapp, secrets, other).
type StoragePart struct {
	Name  string
	Bytes int64
	Files int
}

// SystemView is one process-and-storage snapshot: runtime stats measured
// fresh, storage parts from a walk cached for a minute.
type SystemView struct {
	Version      string
	GoVersion    string
	OS           string
	Arch         string
	PID          int
	StartedAt    time.Time
	Goroutines   int
	HeapAlloc    uint64
	HeapInuse    uint64
	Sys          uint64
	NumGC        uint32
	LastGC       time.Time
	PauseTotal   time.Duration
	StorageDir   string
	StorageTotal int64
	Storage      []StoragePart
	MeasuredAt   time.Time
}

// storageCacheTTL bounds how stale the storage walk may be; runtime
// stats are always fresh.
const storageCacheTTL = 60 * time.Second

// System measures the process now and answers the (possibly cached)
// storage footprint.
func (a *App) System(ctx context.Context) (SystemView, error) {
	now := a.now()
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	startedAt := a.builtAt
	if a.ring != nil {
		startedAt = a.ring.Started()
	}
	view := SystemView{
		Version:    a.version,
		GoVersion:  runtime.Version(),
		OS:         runtime.GOOS,
		Arch:       runtime.GOARCH,
		PID:        os.Getpid(),
		StartedAt:  startedAt,
		Goroutines: runtime.NumGoroutine(),
		HeapAlloc:  mem.HeapAlloc,
		HeapInuse:  mem.HeapInuse,
		Sys:        mem.Sys,
		NumGC:      mem.NumGC,
		PauseTotal: time.Duration(mem.PauseTotalNs),
		StorageDir: a.storageDir,
		MeasuredAt: now,
	}
	if mem.NumGC > 0 {
		view.LastGC = time.Unix(0, int64(mem.LastGC)).In(a.zone)
	}
	parts, total := a.storageParts(now)
	view.Storage = parts
	view.StorageTotal = total
	return view, nil
}

// storageParts answers the storage footprint, reusing the cached walk
// while it is younger than storageCacheTTL.
func (a *App) storageParts(now time.Time) ([]StoragePart, int64) {
	a.storageMu.Lock()
	defer a.storageMu.Unlock()
	if a.storageCache != nil && now.Sub(a.storageAt) < storageCacheTTL {
		return a.storageCache, a.storageTotal
	}
	parts, total := walkStorage(a.storageDir)
	a.storageCache = parts
	a.storageTotal = total
	a.storageAt = now
	return parts, total
}

// walkStorage groups every file under root by its top-level entry:
// directories (and everything in them) under their own name, the known
// top-level databases/files under their group names, and every other
// top-level file under "other". Symlinks are not followed, and an
// unreadable entry is skipped rather than failing the walk.
func walkStorage(root string) ([]StoragePart, int64) {
	byName := map[string]*StoragePart{}
	var total int64
	add := func(name string, size int64) {
		part := byName[name]
		if part == nil {
			part = &StoragePart{Name: name}
			byName[name] = part
		}
		part.Bytes += size
		part.Files++
		total += size
	}
	if root == "" {
		return []StoragePart{}, 0
	}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			// Unreadable entry: skip it (and its subtree), keep walking.
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if path == root {
			return nil
		}
		rel, rerr := filepath.Rel(root, path)
		if rerr != nil {
			return nil
		}
		top := rel
		if i := strings.IndexRune(rel, filepath.Separator); i >= 0 {
			top = rel[:i]
		}
		if d.IsDir() {
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return nil // a link owns no bytes here; its target counts where it lives
		}
		info, ierr := d.Info()
		if ierr != nil {
			return nil
		}
		if top == rel {
			// A top-level file (or symlink): group by file name.
			top = fileGroup(top)
		}
		add(top, info.Size())
		return nil
	})
	_ = err // a failed root read yields whatever was collected (usually nothing)
	parts := make([]StoragePart, 0, len(byName))
	for _, part := range byName {
		parts = append(parts, *part)
	}
	sort.Slice(parts, func(i, j int) bool { return parts[i].Bytes > parts[j].Bytes })
	return parts, total
}

// fileGroup names a top-level storage file's part.
func fileGroup(name string) string {
	switch {
	case strings.HasPrefix(name, "nusashell.db"):
		return "database"
	case strings.HasPrefix(name, "whatsapp.db"):
		return "whatsapp"
	case strings.HasPrefix(name, "secrets."):
		return "secrets"
	default:
		return "other"
	}
}
