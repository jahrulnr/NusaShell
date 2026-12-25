package target

import (
	"context"
	"errors"
	"fmt"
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
