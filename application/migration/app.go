// Package migration coordinates BL-34's admission-only NusaMation lifecycle.
// Slice 1 performs no import, receipt, marker, ID-map, or ledger mutation.
package migration

import (
	"context"
	"fmt"
	"path/filepath"

	domain "github.com/jahrulnr/nusashell/infrastructure/domain/migration"
)

type Mode string

const (
	ModeDryRun Mode = "dry-run"
	ModeVerify Mode = "verify"
	ModeImport Mode = "import"
)

type Request struct {
	SourceRoot string
	TargetRoot string
	ConfigPath string
	Mode       Mode
	Only       string
	OnlySet    bool
}

type Report struct {
	Mode        Mode
	Source      string
	Target      string
	Schema      int
	Fingerprint string
	Selection   domain.Selection
	Surfaces    map[domain.SurfaceID]domain.SurfaceResult
	Result      string
	ReceiptPath string
	NoOp        bool
	Verify      domain.VerifyResult
	ExitCode    int
}

type App struct {
	leases  domain.MigrationLeaseAcquirer
	sources domain.MigrationSourceReader
	targets domain.MigrationTargetRepository
	paths   domain.MigrationPaths
}

func New(leases domain.MigrationLeaseAcquirer, sources domain.MigrationSourceReader, targets domain.MigrationTargetRepository, paths domain.MigrationPaths) *App {
	return &App{leases: leases, sources: sources, targets: targets, paths: paths}
}

func (a *App) Run(ctx context.Context, request Request) (Report, error) {
	selection, err := ResolveSelection(request.Only, request.OnlySet)
	if err != nil {
		return Report{}, err
	}
	if request.Mode != ModeDryRun && request.Mode != ModeVerify && request.Mode != ModeImport {
		return Report{}, Usage("migration mode is invalid.")
	}
	if !filepath.IsAbs(request.SourceRoot) {
		return Report{}, Usage("--from must be an OS-native absolute path.")
	}
	if !filepath.IsAbs(request.TargetRoot) {
		return Report{}, Usage("--into must be an OS-native absolute path.")
	}
	if a.paths == nil {
		return Report{}, fmt.Errorf("%w: path port is required", domain.ErrMigrationIncomplete)
	}
	sourceRoot, err := a.canonicalSource(request.SourceRoot)
	if err != nil {
		return Report{}, err
	}
	targetRoot, err := a.paths.Canonical(request.TargetRoot)
	if err != nil || a.paths.IsRoot(targetRoot) {
		return Report{}, fmt.Errorf("%w: target path cannot be canonicalized safely", domain.ErrTargetConfigInvalid)
	}
	if a.paths.PathsOverlap(sourceRoot, targetRoot) {
		return Report{}, fmt.Errorf("%w: source and target must be disjoint", domain.ErrSourceTargetOverlap)
	}
	lease, err := a.leases.Acquire(ctx, targetRoot)
	if err != nil {
		return Report{}, err
	}
	report, runErr := a.runWithLease(ctx, request, selection, sourceRoot, lease)
	closeErr := lease.Close()
	if runErr != nil {
		return report, runErr
	}
	if closeErr != nil {
		return report, fmt.Errorf("%w: exclusive lease close failed", domain.ErrLeasePath)
	}
	return report, nil
}

func (a *App) runWithLease(ctx context.Context, request Request, selection domain.Selection, sourceRoot string, lease domain.MigrationLease) (Report, error) {
	inspection, err := a.targets.Inspect(ctx, lease.Path(), lease.Identity())
	if err != nil {
		return Report{}, err
	}
	if inspection.Receipt != nil {
		if err := inspection.Receipt.ValidateStatus(); err != nil {
			return Report{}, err
		}
	}
	if inspection.Receipt == nil {
		if inspection.Marker != nil {
			if inspection.OtherContent {
				return Report{}, fmt.Errorf("%w: marker has no receipt and target has other content", domain.ErrStateConflict)
			}
			return Report{}, fmt.Errorf("%w: marker has no validated control bundle", domain.ErrMigrationIncomplete)
		}
		if !inspection.Empty {
			return Report{}, fmt.Errorf("%w: populated target has no matching receipt", domain.ErrTargetNotEmpty)
		}
	} else {
		if inspection.Receipt.Status == domain.ReceiptInProgress && inspection.Marker == nil {
			return Report{}, fmt.Errorf("%w: in-progress receipt has no marker", domain.ErrStateConflict)
		}
		if !sameSelection(inspection.Receipt.Selection, selection) {
			return Report{}, fmt.Errorf("%w: requested/effective selection differs", domain.ErrSelectionConflict)
		}
		if !a.paths.PathsEqual(inspection.Receipt.Source.Root, sourceRoot) {
			return Report{}, fmt.Errorf("%w: receipt source root differs", domain.ErrStateConflict)
		}
	}
	if request.Mode == ModeVerify && inspection.Receipt == nil {
		return Report{}, fmt.Errorf("%w: verify requires a terminal receipt", domain.ErrReceiptMissing)
	}

	resolved, err := a.targets.ResolveConfig(ctx, lease.Path(), request.ConfigPath, filepath.Base(sourceRoot))
	if err != nil {
		return Report{}, err
	}
	if resolved.WorkspaceChildExists && inspection.Receipt == nil {
		return Report{}, fmt.Errorf("%w: source-named workspace child already exists", domain.ErrTargetNotEmpty)
	}
	if a.paths.PathsOverlap(sourceRoot, resolved.WorkspaceRoot) || a.paths.PathsOverlap(sourceRoot, resolved.WorkspaceChild) {
		return Report{}, fmt.Errorf("%w: source overlaps target workspace", domain.ErrSourceTargetOverlap)
	}
	if inspection.Receipt != nil && (!a.paths.PathsEqual(inspection.Receipt.Target.StorageRoot, lease.Path()) ||
		!a.paths.PathsEqual(inspection.Receipt.Target.WorkspaceRoot, resolved.WorkspaceRoot) ||
		!a.paths.PathsEqual(inspection.Receipt.Target.WorkspaceChild, resolved.WorkspaceChild)) {
		return Report{}, fmt.Errorf("%w: receipt target paths differ", domain.ErrStateConflict)
	}

	snapshot, err := a.sources.Read(ctx, sourceRoot, selection.Effective)
	if err != nil {
		return Report{}, err
	}
	if inspection.Receipt != nil {
		if inspection.Receipt.Source.Fingerprint != snapshot.Fingerprint {
			return Report{}, fmt.Errorf("%w: source differs from receipt", domain.ErrSourceFingerprintMismatch)
		}
		if inspection.Receipt.PlanDigest != snapshot.PlanDigest {
			return Report{}, fmt.Errorf("%w: source plan differs from receipt", domain.ErrStateConflict)
		}
		if !receiptCountsMatchSnapshot(inspection.Receipt, snapshot) {
			return Report{}, fmt.Errorf("%w: receipt counts differ from source snapshot", domain.ErrStateConflict)
		}
	}
	if _, err := a.targets.PlanWorkspacePaths(ctx, resolved.WorkspaceChild, snapshot.WorkspacePaths); err != nil {
		return Report{}, err
	}

	report := Report{
		Mode: request.Mode, Source: sourceRoot, Target: lease.Path(), Schema: snapshot.SchemaVersion,
		Fingerprint: snapshot.Fingerprint.DBSHA256, Selection: selection,
		Surfaces: surfaceResults(snapshot, selection),
		Verify:   domain.VerifyResult{Status: domain.VerifyNotRun, Checks: []domain.VerifyCheck{}},
	}
	report.ExitCode = 0
	if hasPartialItems(report.Surfaces) {
		report.Result = "partial"
		report.ExitCode = 3
	} else {
		report.Result = "ready"
	}

	switch request.Mode {
	case ModeDryRun:
		return report, nil
	case ModeVerify:
		if inspection.Receipt.Status != domain.ReceiptComplete && inspection.Receipt.Status != domain.ReceiptPartial {
			return Report{}, fmt.Errorf("%w: verify requires complete or partial receipt", domain.ErrStateConflict)
		}
		for _, surface := range selection.Effective {
			if inspection.Receipt.Surfaces[surface].Counts.Imported != 0 {
				return Report{}, withMessage(domain.ErrMigrationIncomplete, "slice 1 validates receipt/source identity only; target-object verification arrives with the writer. No target data was changed.")
			}
		}
		status := domain.VerifyPass
		result := "verified complete"
		if inspection.Receipt.Status == domain.ReceiptPartial || report.ExitCode == 3 {
			status = domain.VerifyPartial
			result = "verified partial"
		}
		report.Verify = domain.VerifyResult{Status: status, Checks: []domain.VerifyCheck{
			{Surface: "migration", Name: "target identity", Status: domain.CheckPass, Expected: inspection.Receipt.Target.Identity.Path + "|" + inspection.Receipt.Target.Identity.Volume + "|" + inspection.Receipt.Target.Identity.File, Actual: lease.Identity().Path + "|" + lease.Identity().Volume + "|" + lease.Identity().File},
			{Surface: "source", Name: "fingerprint", Status: domain.CheckPass, Expected: inspection.Receipt.Source.Fingerprint.DBSHA256, Actual: snapshot.Fingerprint.DBSHA256},
			{Surface: "migration", Name: "selection", Status: domain.CheckPass, Expected: domain.JoinSurfaces(inspection.Receipt.Selection.Effective), Actual: domain.JoinSurfaces(selection.Effective)},
			{Surface: "migration", Name: "plan digest", Status: domain.CheckPass, Expected: inspection.Receipt.PlanDigest, Actual: snapshot.PlanDigest},
		}}
		report.Result = result
		report.ExitCode = 0
		return report, nil
	default:
		if inspection.Receipt != nil && inspection.Receipt.Status == domain.ReceiptComplete && inspection.Receipt.ImportedTotal() == 0 && inspection.Marker == nil {
			report.Result = "idempotent no-op"
			report.NoOp = true
			report.ExitCode = 0
			return report, nil
		}
		return Report{}, withMessage(domain.ErrMigrationIncomplete, "mutating NusaMation migration is disabled until BL-36 exposes validated marker closure; preflight passed and no marker, receipt, ID map, ledger, or target object was written.")
	}
}

func (a *App) canonicalSource(path string) (string, error) {
	canonical, err := a.paths.Canonical(path)
	if err != nil || a.paths.IsRoot(canonical) {
		return "", fmt.Errorf("%w: source cannot be canonicalized", domain.ErrSourcePathInvalid)
	}
	return canonical, nil
}

func sameSelection(a, b domain.Selection) bool {
	return sameSurfaceList(a.Requested, b.Requested) && sameSurfaceList(a.Effective, b.Effective)
}

func sameSurfaceList(a, b []domain.SurfaceID) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func receiptCountsMatchSnapshot(receipt *domain.Receipt, snapshot domain.SourceSnapshot) bool {
	if receipt == nil {
		return false
	}
	for _, surface := range domain.AllSurfaces() {
		if receipt.Surfaces[surface].Counts != snapshot.Counts[surface] {
			return false
		}
	}
	return true
}

func surfaceResults(snapshot domain.SourceSnapshot, selection domain.Selection) map[domain.SurfaceID]domain.SurfaceResult {
	results := domain.NewSurfaceResults()
	for _, surface := range domain.ExcludedSurfaces() {
		results[surface] = domain.SurfaceResult{State: domain.SurfaceExcluded, Counts: snapshot.Counts[surface], Issues: []domain.Issue{}}
	}
	for _, surface := range selection.Effective {
		counts := snapshot.Counts[surface]
		state := domain.SurfaceComplete
		if counts.Unsupported > 0 || counts.Failed > 0 || counts.Blocked > 0 {
			state = domain.SurfacePartial
		}
		issues := append([]domain.Issue(nil), snapshot.Issues[surface]...)
		if issues == nil {
			issues = []domain.Issue{}
		}
		results[surface] = domain.SurfaceResult{State: state, Counts: counts, Issues: issues}
	}
	return results
}

func hasPartialItems(results map[domain.SurfaceID]domain.SurfaceResult) bool {
	for _, surface := range effectiveOrder {
		if result, ok := results[surface]; ok && (result.Counts.Unsupported > 0 || result.Counts.Failed > 0 || result.Counts.Blocked > 0) {
			return true
		}
	}
	return false
}
