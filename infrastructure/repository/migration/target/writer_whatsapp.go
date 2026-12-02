package target

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	domain "github.com/jahrulnr/nusashell/infrastructure/domain/migration"
)

func (r *Repository) importWhatsAppDeviceSurface(ctx context.Context, records []domain.WhatsAppDeviceRecord) (domain.SurfaceOutcome, error) {
	outcome := domain.SurfaceOutcome{Counts: domain.Counts{Source: int64(len(records))}, Issues: []domain.Issue{}, Objects: []domain.ImportedObject{}}
	for _, record := range records {
		target := domain.TargetRef{Kind: "whatsapp-device", ID: "whatsapp.db"}
		targetPath := filepath.Join(r.run.input.Target.StorageRoot, "whatsapp.db")
		sourcePath := filepath.Join(r.run.input.Source.Root, filepath.FromSlash(record.Asset.RelativePath))
		write := func() error {
			if record.Asset.RelativePath != "whatsapp.db" || filepath.Clean(record.Asset.RelativePath) != "whatsapp.db" {
				return errItemFailure
			}
			if existing, err := os.ReadFile(targetPath); err == nil {
				sum := sha256.Sum256(existing)
				if hex.EncodeToString(sum[:]) == record.Asset.SHA256 && int64(len(existing)) == record.Asset.Size {
					return nil
				}
				return targetObjectConflict(target.ID)
			} else if !os.IsNotExist(err) {
				return err
			}
			return copyWorkspaceFile(sourcePath, targetPath, record.Asset.SHA256, record.Asset.Size)
		}
		object, err := r.importObject(ctx, domain.SurfaceWhatsAppDevice, record.Source, target, write, func(context.Context, string) (string, error) {
			return hashTargetFile(targetPath)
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
	if err := r.finishSurfaceCounts(domain.SurfaceWhatsAppDevice, &outcome, "whatsapp-device", int64(len(records))); err != nil {
		return outcome, err
	}
	return outcome, nil
}

func whatsappDeviceStructuralDigest(path string) (string, error) {
	digest, err := hashTargetFile(path)
	if err != nil {
		return "", err
	}
	slashPath := filepath.ToSlash(path)
	if filepath.VolumeName(path) != "" && !strings.HasPrefix(slashPath, "/") {
		slashPath = "/" + slashPath
	}
	uri := (&url.URL{Scheme: "file", Path: slashPath, RawQuery: "mode=ro&immutable=1"}).String()
	db, err := sql.Open("sqlite", uri)
	if err != nil {
		return "", err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	defer db.Close()
	var tableName string
	if err := db.QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND name='whatsmeow_device'`).Scan(&tableName); err != nil {
		return "", fmt.Errorf("whatsmeow_device table missing or unreadable: %w", err)
	}
	return digest, nil
}
