package repoconversation

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

// List reads every conversation's meta and returns infos newest activity
// first. Directories without a meta are skipped; corrupt records surface an
// error so callers do not mistake missing rooms for an empty store. An
// interrupted clear is repaired first, so a room whose swap a crash cut short
// is listed again instead of silently missing.
func (r *ConversationRepository) List(ctx context.Context) ([]drepo.ConversationInfo, error) {
	if err := r.recoverStaging(); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(r.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []drepo.ConversationInfo
	for _, e := range entries {
		if !e.IsDir() || e.Name() == stagingRoot {
			// The store's own staging area is not a room, even while a build
			// sits inside it.
			continue
		}
		info, err := r.Info(ctx, e.Name())
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, fmt.Errorf("conversation %q: %w", e.Name(), err)
		}
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Pinned != out[j].Pinned {
			return out[i].Pinned
		}
		if !out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].UpdatedAt.After(out[j].UpdatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// UpdatedSince answers the ids of rooms whose meta records an update at or
// after since, newest activity first — the nightly memory pass's read of
// which threads could hold new owner lines. It reads meta.json through the
// same Info projection List uses; no history file is opened.
func (r *ConversationRepository) UpdatedSince(ctx context.Context, since time.Time) ([]string, error) {
	if err := r.recoverStaging(); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(r.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	type hit struct {
		id string
		at time.Time
	}
	var out []hit
	for _, e := range entries {
		if !e.IsDir() || e.Name() == stagingRoot {
			continue
		}
		info, err := r.Info(ctx, e.Name())
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, fmt.Errorf("conversation %q: %w", e.Name(), err)
		}
		if !info.UpdatedAt.Before(since) {
			out = append(out, hit{info.ID, info.UpdatedAt})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].at.Equal(out[j].at) {
			return out[i].at.After(out[j].at)
		}
		return out[i].id < out[j].id
	})
	ids := make([]string, len(out))
	for i, h := range out {
		ids[i] = h.id
	}
	return ids, nil
}
