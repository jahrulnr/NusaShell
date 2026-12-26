package repoagent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"sort"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// ErrAgentImportConflict reports an existing agent file whose content differs
// from the imported record with the same deterministic ID.
var ErrAgentImportConflict = errors.New("agent import conflicts with existing target object")

// Import writes the agent record as given: environment values are already
// "secret:"/"env:" references owned by the migration writer, so no literal
// value is stored here and no sweep of previously owned secrets runs.
//
// The record's defaults are not the agent surface's to own: an agent's
// session defaults arrive with the settings surface, after the agent. A
// stored defaults list is therefore preserved, and a re-import of the same
// agent stays a no-op even when defaults were written in between.
func (r *Repository) Import(ctx context.Context, a *aggregate.Agent) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validID(a.ID()); err != nil {
		return err
	}
	rec := agentRecord{ID: a.ID(), Name: a.Name(), Command: a.Command(), Args: a.Args(), Policy: a.Policy().String(),
		AutoStart: a.AutoStart(), Defaults: a.Defaults()}
	env := a.Env()
	if len(env) > 0 {
		rec.Env = make(map[string]string, len(env))
		maps.Copy(rec.Env, env)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	existingRaw, err := os.ReadFile(r.file(a.ID()))
	if err == nil {
		var existing agentRecord
		if err := json.Unmarshal(existingRaw, &existing); err != nil {
			return err
		}
		rec.Defaults = existing.Defaults
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	raw, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	if existingRaw != nil {
		if bytes.Equal(existingRaw, raw) {
			return nil
		}
		return fmt.Errorf("%w: agent %s", ErrAgentImportConflict, a.ID())
	}
	wrote, err := r.writeRecord(a.ID(), raw)
	if err != nil {
		return err
	}
	if wrote {
		r.changed(a.ID(), false)
	}
	return nil
}

// ImportDefaults replaces one imported agent's session defaults. It is the
// settings surface's seam: the agent file is read and rewritten atomically,
// and every other field is preserved byte for byte.
func (r *Repository) ImportDefaults(ctx context.Context, id string, defaults valueobject.ConfigSelections) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validID(id); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, err := r.readRecordFile(id)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%w: agent %s has not been imported", ErrAgentImportConflict, id)
	}
	if err != nil {
		return err
	}
	rec.Defaults = defaults
	raw, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	wrote, err := r.writeRecord(id, raw)
	if err != nil {
		return err
	}
	if wrote {
		r.changed(id, false)
	}
	return nil
}

func (r *Repository) readRecordFile(id string) (agentRecord, error) {
	raw, err := os.ReadFile(r.file(id))
	if err != nil {
		return agentRecord{}, err
	}
	var rec agentRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		return agentRecord{}, err
	}
	return rec, nil
}

// writeRecord publishes raw as the agent's record and reports whether the
// file actually changed — identical bytes are a no-op, not a write.
func (r *Repository) writeRecord(id string, raw []byte) (bool, error) {
	if existing, err := os.ReadFile(r.file(id)); err == nil && bytes.Equal(existing, raw) {
		return false, nil
	}
	if err := os.MkdirAll(r.path, 0o700); err != nil {
		return false, err
	}
	f, err := os.CreateTemp(r.path, id+".json.tmp-*")
	if err != nil {
		return false, err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	_ = f.Chmod(0o600)
	if _, err := f.Write(raw); err != nil {
		_ = f.Close()
		return false, err
	}
	if err := f.Close(); err != nil {
		return false, err
	}
	if err := os.Rename(tmp, r.file(id)); err != nil {
		return false, err
	}
	return true, nil
}

// ImportDigest digests the stored record bytes plus every secret value the
// record references: each "secret:" env ref is resolved through the injected
// SecretStore and folded in as a canonical sorted "name=sha256(value)" list,
// so a corrupted or missing vault value changes the digest without ever
// exposing plaintext. The session defaults are excluded — they belong to the
// settings surface, which carries its own digest, so writing them later never
// invalidates the agent object.
func (r *Repository) ImportDigest(ctx context.Context, id string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	rec, err := r.readRecordFile(id)
	if err != nil {
		return "", err
	}
	rec.Defaults = nil
	raw, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return "", err
	}
	h := sha256.New()
	h.Write(raw)
	names := make([]string, 0, len(rec.Env))
	for name, ref := range rec.Env {
		if strings.HasPrefix(ref, "secret:") {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		if r.secrets == nil {
			return "", fmt.Errorf("agent %s env %s: secret store unavailable", id, name)
		}
		key := strings.TrimPrefix(rec.Env[name], "secret:")
		value, err := r.secrets.Get(ctx, key)
		if err != nil {
			return "", fmt.Errorf("agent %s env %s: %w", id, name, err)
		}
		valueSum := sha256.Sum256([]byte(value))
		fmt.Fprintf(h, "%s=%s\n", name, hex.EncodeToString(valueSum[:]))
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
