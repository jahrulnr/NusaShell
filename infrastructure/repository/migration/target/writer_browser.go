package target

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	domain "github.com/jahrulnr/nusashell/infrastructure/domain/migration"
	repobrowserhistory "github.com/jahrulnr/nusashell/infrastructure/repository/browserhistory"
	repobrowserlogin "github.com/jahrulnr/nusashell/infrastructure/repository/browserlogin"
)

// ---- browser history ----

func (r *Repository) importBrowserHistorySurface(ctx context.Context, records []domain.BrowserHistoryRecord) (domain.SurfaceOutcome, error) {
	outcome := domain.SurfaceOutcome{Counts: domain.Counts{Source: int64(len(records))}, Issues: []domain.Issue{}, Objects: []domain.ImportedObject{}}
	for _, record := range records {
		target := domain.TargetRef{Kind: "browser-history", ID: record.Profile + "|" + record.URL}
		write := func() error {
			return repobrowserhistory.New(r.db).Import(ctx, record.Profile, record.URL, record.Title, record.Visits, msTime(record.VisitedAtMs))
		}
		object, err := r.importObject(ctx, domain.SurfaceBrowserHistory, record.Source, target, write, func(ctx context.Context, id string) (string, error) {
			return r.browserHistoryDigestByID(ctx, id)
		})
		if err != nil {
			if errors.Is(err, errItemFailure) {
				outcome.Counts.Failed++
				outcome.Objects = append(outcome.Objects, object)
				continue
			}
			return outcome, err
		}
		outcome.Objects = append(outcome.Objects, object)
	}
	if err := r.finishSurfaceCounts(domain.SurfaceBrowserHistory, &outcome, "browser-history", int64(len(records))); err != nil {
		return outcome, err
	}
	return outcome, nil
}

func (r *Repository) browserHistoryDigestByID(ctx context.Context, id string) (string, error) {
	profile, url, _ := strings.Cut(id, "|")
	return repobrowserhistory.New(r.db).ImportDigest(ctx, profile, url)
}

// ---- browser logins ----

func (r *Repository) importBrowserLoginsSurface(ctx context.Context, records []domain.BrowserLoginRecord) (domain.SurfaceOutcome, error) {
	outcome := domain.SurfaceOutcome{Counts: domain.Counts{Source: int64(len(records))}, Issues: []domain.Issue{}, Objects: []domain.ImportedObject{}}
	seen := map[string]string{}
	for _, record := range records {
		// One login per profile/origin/username: a collision between two
		// different source rows is blocked, never merged.
		natural := record.Profile + "\x00" + record.Origin + "\x00" + record.Username
		canonical := strings.Join(record.Source.IDParts, "|")
		if prior, clash := seen[natural]; clash && prior != canonical {
			outcome.Counts.Blocked++
			outcome.Issues = append(outcome.Issues, issueOf("NON_EQUIVALENT_APPROVAL", record.Source, "origin",
				"two source rows share profile, origin, and username"))
			continue
		}
		seen[natural] = canonical
		targetID := domain.DeterministicID(domain.TargetPrefix("browser-login"), []byte("browser-logins|"+canonical))
		target := domain.TargetRef{Kind: "browser-login", ID: targetID}
		var secretsWritten int64
		write := func() error {
			plaintext := record.Password.Reveal()
			defer clearBytes(plaintext)
			password := string(plaintext)
			login, err := aggregate.NewBrowserLogin(targetID, record.Profile, record.Origin, record.Username, msTime(record.CreatedAtMs))
			if err != nil {
				return fmt.Errorf("%w: %v", errItemFailure, err)
			}
			login.Restore(msTime(record.CreatedAtMs), msTime(record.UpdatedAtMs))
			if err := repobrowserlogin.New(r.db, r.secrets).Import(ctx, login, password); err != nil {
				return err
			}
			secretsWritten++
			return nil
		}
		object, err := r.importObject(ctx, domain.SurfaceBrowserLogins, record.Source, target, write, func(ctx context.Context, id string) (string, error) {
			return repobrowserlogin.New(r.db, r.secrets).ImportDigest(ctx, id)
		})
		outcome.Secrets += secretsWritten
		if err != nil {
			if errors.Is(err, errItemFailure) {
				outcome.Counts.Failed++
				outcome.Objects = append(outcome.Objects, object)
				continue
			}
			return outcome, err
		}
		outcome.Objects = append(outcome.Objects, object)
	}
	if err := r.finishSurfaceCounts(domain.SurfaceBrowserLogins, &outcome, "browser-login", int64(len(records))); err != nil {
		return outcome, err
	}
	return outcome, nil
}

// ---- browser recordings ----

func (r *Repository) importBrowserRecordingsSurface(ctx context.Context, records []domain.BrowserRecordingRecord) (domain.SurfaceOutcome, error) {
	outcome := domain.SurfaceOutcome{Counts: domain.Counts{Source: int64(len(records))}, Issues: []domain.Issue{}, Objects: []domain.ImportedObject{}}
	for _, record := range records {
		issues := []domain.Issue{}
		conversationTarget := ""
		if record.Conversation != nil {
			conversationTarget = r.mappedTargetID("conversation", *record.Conversation)
			if conversationTarget == "" {
				issues = append(issues, issueOf("DEPENDENCY_MISSING", record.Source, "conversationId",
					"the owning room was not imported; recording imports without a room link"))
			}
		}
		id := record.Source.IDParts[0]
		target := domain.TargetRef{Kind: "browser-recording", ID: id}
		write := func() error {
			return r.importRecordingCopy(record, conversationTarget)
		}
		object, err := r.importObject(ctx, domain.SurfaceBrowserRecordings, record.Source, target, write, func(ctx context.Context, id string) (string, error) {
			return recordingManifestDigest(filepath.Join(r.run.input.Target.StorageRoot, "recordings", id))
		})
		outcome.Issues = append(outcome.Issues, issues...)
		if err != nil {
			if errors.Is(err, errItemFailure) {
				outcome.Counts.Failed++
				outcome.Objects = append(outcome.Objects, object)
				continue
			}
			return outcome, err
		}
		outcome.Objects = append(outcome.Objects, object)
	}
	if err := r.finishSurfaceCounts(domain.SurfaceBrowserRecordings, &outcome, "browser-recording", int64(len(records))); err != nil {
		return outcome, err
	}
	return outcome, nil
}

// importRecordingCopy streams the recording into <storage>/recordings/<id>/
// byte-identical except meta.json, where only the room link and a live
// status are rewritten. An existing directory with an identical manifest is
// a no-op; a different one is a conflict.
func (r *Repository) importRecordingCopy(record domain.BrowserRecordingRecord, conversationTarget string) error {
	id := record.Source.IDParts[0]
	dest := filepath.Join(r.run.input.Target.StorageRoot, "recordings", id)
	// Rewrite meta.json in memory: decode as a generic object so unknown
	// source fields survive the copy untouched.
	metaRaw, err := os.ReadFile(filepath.Join(record.SourceDir, "meta.json"))
	if err != nil {
		return fmt.Errorf("%w: meta.json unreadable", errItemFailure)
	}
	var meta map[string]any
	if err := json.Unmarshal(metaRaw, &meta); err != nil {
		return fmt.Errorf("%w: meta.json corrupt", errItemFailure)
	}
	meta["conversationId"] = conversationTarget
	switch meta["status"] {
	case "recording", "paused", "finalizing":
		meta["status"] = "interrupted"
		meta["interruptedReason"] = "interrupted by migration"
	}
	rewritten, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return fmt.Errorf("%w: meta.json cannot be rewritten", errItemFailure)
	}

	if _, err := os.Stat(dest); err == nil {
		existing, err := recordingManifestDigest(dest)
		if err != nil {
			return err
		}
		want, err := recordingDigestFor(record, rewritten)
		if err != nil {
			return err
		}
		if existing == want {
			return nil
		}
		return targetObjectConflict(id)
	}

	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return err
	}
	staging := dest + ".staging"
	os.RemoveAll(staging)
	if err := os.MkdirAll(staging, 0o700); err != nil {
		return err
	}
	for _, asset := range record.Manifest {
		sourcePath := filepath.Join(record.SourceDir, filepath.FromSlash(asset.RelativePath))
		destPath := filepath.Join(staging, filepath.FromSlash(asset.RelativePath))
		if err := os.MkdirAll(filepath.Dir(destPath), 0o700); err != nil {
			os.RemoveAll(staging)
			return err
		}
		var data []byte
		if asset.RelativePath == "meta.json" {
			data = rewritten
		} else {
			data, err = os.ReadFile(sourcePath)
			if err != nil {
				os.RemoveAll(staging)
				return err
			}
			sum := sha256.Sum256(data)
			if hex.EncodeToString(sum[:]) != asset.SHA256 || int64(len(data)) != asset.Size {
				os.RemoveAll(staging)
				return fmt.Errorf("%w: recording file changed after fingerprinting", errItemFailure)
			}
		}
		if err := os.WriteFile(destPath, data, 0o600); err != nil {
			os.RemoveAll(staging)
			return err
		}
	}
	if err := os.Rename(staging, dest); err != nil {
		os.RemoveAll(staging)
		return err
	}
	return nil
}

// recordingDigestFor computes the manifest digest a copied recording would
// have, with the rewritten meta bytes in place of the source meta.
func recordingDigestFor(record domain.BrowserRecordingRecord, rewrittenMeta []byte) (string, error) {
	lines := []string{}
	for _, asset := range record.Manifest {
		size, hash := asset.Size, asset.SHA256
		if asset.RelativePath == "meta.json" {
			sum := sha256.Sum256(rewrittenMeta)
			size, hash = int64(len(rewrittenMeta)), hex.EncodeToString(sum[:])
		}
		lines = append(lines, fmt.Sprintf("%s|%d|%s", asset.RelativePath, size, hash))
	}
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:]), nil
}

// recordingManifestDigest hashes the sorted (path, size, sha256) manifest of
// a recording directory — the same shape import and verify both recompute.
func recordingManifestDigest(dir string) (string, error) {
	lines := []string{}
	err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		hash := sha256.New()
		size, copyErr := io.Copy(hash, file)
		file.Close()
		if copyErr != nil {
			return copyErr
		}
		lines = append(lines, fmt.Sprintf("%s|%d|%s", filepath.ToSlash(rel), size, hex.EncodeToString(hash.Sum(nil))))
		return nil
	})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:]), nil
}
