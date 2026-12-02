// Package migration coordinates BL-34's admission-only NusaMation lifecycle.
// Slice 1 performs no import, receipt, marker, ID-map, or ledger mutation.
package migration

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"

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
		verify, err := a.targets.VerifyRun(ctx, lease.Path())
		if err != nil {
			return Report{}, err
		}
		checks := []domain.VerifyCheck{
			{Surface: "migration", Name: "target identity", Status: domain.CheckPass, Expected: inspection.Receipt.Target.Identity.Path + "|" + inspection.Receipt.Target.Identity.Volume + "|" + inspection.Receipt.Target.Identity.File, Actual: lease.Identity().Path + "|" + lease.Identity().Volume + "|" + lease.Identity().File},
			{Surface: "source", Name: "fingerprint", Status: domain.CheckPass, Expected: inspection.Receipt.Source.Fingerprint.DBSHA256, Actual: snapshot.Fingerprint.DBSHA256},
			{Surface: "migration", Name: "selection", Status: domain.CheckPass, Expected: domain.JoinSurfaces(inspection.Receipt.Selection.Effective), Actual: domain.JoinSurfaces(selection.Effective)},
			{Surface: "migration", Name: "plan digest", Status: domain.CheckPass, Expected: inspection.Receipt.PlanDigest, Actual: snapshot.PlanDigest},
		}
		verify.Checks = append(checks, verify.Checks...)
		report.Verify = verify
		if verify.Status == domain.VerifyFail {
			return Report{}, withMessage(domain.ErrVerifyFailed, "verification failed: target data does not match the migration receipt, ID map, and ledger. No repair was attempted and no target data was changed.")
		}
		report.Result = "verified complete"
		if inspection.Receipt.Status == domain.ReceiptPartial || report.ExitCode == 3 {
			report.Result = "verified partial"
		}
		report.ExitCode = 0
		return report, nil
	default:
		if inspection.Receipt != nil && inspection.Receipt.Status == domain.ReceiptComplete && inspection.Marker == nil {
			verify, err := a.targets.VerifyRun(ctx, lease.Path())
			if err != nil {
				return Report{}, err
			}
			report.Verify = verify
			if verify.Status == domain.VerifyFail {
				return Report{}, withMessage(domain.ErrVerifyFailed, "verification failed: target data does not match the migration receipt, ID map, and ledger. No repair was attempted and no target data was changed.")
			}
			report.Surfaces = inspection.Receipt.Surfaces
			report.Result = "idempotent no-op"
			report.NoOp = true
			report.ExitCode = 0
			return report, nil
		}
		return a.runImport(ctx, selection, sourceRoot, lease, resolved, snapshot, report)
	}
}

// runImport is the mutating lifecycle phase: every surface's source records
// are read before the first target write (a source refusal leaves no marker),
// then StartRun, per-surface import in contract order, and FinishRun compose
// one durable receipt/marker lifecycle. It is separate from runWithLease
// because the admission half and the mutating half have independent failure
// contracts.
func (a *App) runImport(ctx context.Context, selection domain.Selection, sourceRoot string, lease domain.MigrationLease, resolved domain.TargetConfig, snapshot domain.SourceSnapshot, report Report) (Report, error) {
	type loadedSurface struct {
		payload domain.SurfacePayload
		issues  []domain.Issue
	}
	loaded := map[domain.SurfaceID]loadedSurface{}
	for _, surface := range selection.Effective {
		switch surface {
		case domain.SurfaceProjects:
			records, issues, err := a.sources.Projects(ctx, sourceRoot)
			if err != nil {
				return Report{}, err
			}
			loaded[surface] = loadedSurface{payload: domain.SurfacePayload{Projects: records}, issues: issues}
		case domain.SurfaceAgents:
			records, issues, err := a.sources.Agents(ctx, sourceRoot)
			if err != nil {
				return Report{}, err
			}
			loaded[surface] = loadedSurface{payload: domain.SurfacePayload{Agents: records}, issues: issues}
		case domain.SurfaceMCP:
			records, issues, err := a.sources.MCPServers(ctx, sourceRoot)
			if err != nil {
				return Report{}, err
			}
			loaded[surface] = loadedSurface{payload: domain.SurfacePayload{MCPServers: records}, issues: issues}
		case domain.SurfaceWorkspace:
			records, issues, err := a.sources.WorkspaceFiles(ctx, sourceRoot)
			if err != nil {
				return Report{}, err
			}
			loaded[surface] = loadedSurface{payload: domain.SurfacePayload{Workspace: records}, issues: issues}
		case domain.SurfaceUploads:
			records, issues, err := a.sources.Uploads(ctx, sourceRoot)
			if err != nil {
				return Report{}, err
			}
			loaded[surface] = loadedSurface{payload: domain.SurfacePayload{Uploads: records}, issues: issues}
		case domain.SurfaceConversations:
			records, issues, err := a.sources.Conversations(ctx, sourceRoot)
			if err != nil {
				return Report{}, err
			}
			// Messages are read with their rooms before the first target
			// write: a room and its tail are one atomic object, and a source
			// refusal must still arrive before any marker exists.
			for i := range records {
				messages, messageIssues, err := a.sources.ConversationMessages(ctx, sourceRoot, records[i].Source)
				if err != nil {
					return Report{}, err
				}
				records[i].Messages = messages
				issues = append(issues, messageIssues...)
			}
			loaded[surface] = loadedSurface{payload: domain.SurfacePayload{Conversations: records}, issues: issues}
		case domain.SurfaceSettings:
			records, issues, err := a.sources.Settings(ctx, sourceRoot)
			if err != nil {
				return Report{}, err
			}
			loaded[surface] = loadedSurface{payload: domain.SurfacePayload{Settings: records}, issues: issues}
		case domain.SurfaceAutomations:
			records, issues, err := a.sources.Automations(ctx, sourceRoot)
			if err != nil {
				return Report{}, err
			}
			loaded[surface] = loadedSurface{payload: domain.SurfacePayload{Automations: records}, issues: issues}
		case domain.SurfaceAutomationRuns:
			records, issues, err := a.sources.AutomationRuns(ctx, sourceRoot)
			if err != nil {
				return Report{}, err
			}
			loaded[surface] = loadedSurface{payload: domain.SurfacePayload{AutomationRuns: records}, issues: issues}
		case domain.SurfaceApprovalRules:
			records, issues, err := a.sources.ApprovalRules(ctx, sourceRoot)
			if err != nil {
				return Report{}, err
			}
			loaded[surface] = loadedSurface{payload: domain.SurfacePayload{ApprovalRules: records}, issues: issues}
		case domain.SurfaceChannelLinks:
			records, issues, err := a.sources.ChannelLinks(ctx, sourceRoot)
			if err != nil {
				return Report{}, err
			}
			loaded[surface] = loadedSurface{payload: domain.SurfacePayload{ChannelLinks: records}, issues: issues}
		case domain.SurfaceChannelHistory:
			records, issues, err := a.sources.ChatHistory(ctx, sourceRoot)
			if err != nil {
				return Report{}, err
			}
			loaded[surface] = loadedSurface{payload: domain.SurfacePayload{ChannelHistory: records}, issues: issues}
		case domain.SurfaceBrowserHistory:
			records, issues, err := a.sources.BrowserHistory(ctx, sourceRoot)
			if err != nil {
				return Report{}, err
			}
			loaded[surface] = loadedSurface{payload: domain.SurfacePayload{BrowserHistory: records}, issues: issues}
		case domain.SurfaceBrowserLogins:
			records, issues, err := a.sources.BrowserLogins(ctx, sourceRoot)
			if err != nil {
				return Report{}, err
			}
			loaded[surface] = loadedSurface{payload: domain.SurfacePayload{BrowserLogins: records}, issues: issues}
		case domain.SurfaceBrowserRecordings:
			records, issues, err := a.sources.BrowserRecordings(ctx, sourceRoot)
			if err != nil {
				return Report{}, err
			}
			loaded[surface] = loadedSurface{payload: domain.SurfacePayload{BrowserRecordings: records}, issues: issues}
		case domain.SurfaceWhatsAppDevice:
			records, issues, err := a.sources.WhatsAppDevice(ctx, sourceRoot)
			if err != nil {
				return Report{}, err
			}
			loaded[surface] = loadedSurface{payload: domain.SurfacePayload{WhatsAppDevice: records}, issues: issues}
		}
	}
	// Attachments join: uploads name their owning message by source id; the
	// writer resolves target upload ids at build time.
	if conversationsStep, ok := loaded[domain.SurfaceConversations]; ok {
		if uploadsStep, ok := loaded[domain.SurfaceUploads]; ok {
			byMessage := map[string][]domain.UploadRecord{}
			for _, upload := range uploadsStep.payload.Uploads {
				if upload.Message != nil && len(upload.Message.IDParts) > 1 {
					byMessage[upload.Message.IDParts[1]] = append(byMessage[upload.Message.IDParts[1]], upload)
				}
			}
			for i := range conversationsStep.payload.Conversations {
				for j := range conversationsStep.payload.Conversations[i].Messages {
					messageID := conversationsStep.payload.Conversations[i].Messages[j].Source.IDParts[len(conversationsStep.payload.Conversations[i].Messages[j].Source.IDParts)-1]
					conversationsStep.payload.Conversations[i].Messages[j].Attachments = byMessage[messageID]
				}
			}
			loaded[domain.SurfaceConversations] = conversationsStep
		}
	}
	runStart := domain.RunStart{
		Source: domain.SourceDescriptor{
			Kind:          domain.SourceKind,
			Root:          sourceRoot,
			SchemaVersion: snapshot.SchemaVersion,
			Fingerprint:   snapshot.Fingerprint,
		},
		Target: domain.TargetDescriptor{
			Identity:       lease.Identity(),
			StorageRoot:    lease.Path(),
			WorkspaceRoot:  resolved.WorkspaceRoot,
			WorkspaceChild: resolved.WorkspaceChild,
		},
		Selection:     selection,
		PlanDigest:    snapshot.PlanDigest,
		Fingerprint:   snapshot.Fingerprint,
		SchemaVersion: snapshot.SchemaVersion,
		Lease:         lease,
	}
	if _, err := a.targets.StartRun(ctx, runStart); err != nil {
		return Report{}, err
	}

	outcomes := map[domain.SurfaceID]domain.SurfaceOutcome{}
	unimplemented := map[domain.SurfaceID]bool{}
	var importErr error
	// Import order follows the selection with one dependency exception:
	// uploads are imported ahead of conversations because message attachments
	// reference committed upload ids. Derived surfaces never import.
	importStep := func(surface domain.SurfaceID) bool {
		if _, done := outcomes[surface]; done || unimplemented[surface] {
			return true
		}
		step, ok := loaded[surface]
		if !ok {
			unimplemented[surface] = true
			return true
		}
		outcome, err := a.targets.ImportSurface(ctx, domain.SurfaceInput{Surface: surface, Payload: step.payload})
		if err != nil {
			if errors.Is(err, domain.ErrMigrationIncomplete) {
				unimplemented[surface] = true
				return true
			}
			importErr = err
			return false
		}
		outcomes[surface] = outcome
		return true
	}
	for _, surface := range selection.Effective {
		if surface == domain.SurfaceConversations {
			if !importStep(domain.SurfaceUploads) {
				break
			}
		}
		if surface == domain.SurfaceSecrets || surface == domain.SurfaceMessages || surface == domain.SurfaceLabels {
			continue
		}
		if !importStep(surface) {
			break
		}
	}

	results := domain.NewSurfaceResults()
	for _, surface := range domain.ExcludedSurfaces() {
		results[surface] = domain.SurfaceResult{State: domain.SurfaceExcluded, Counts: snapshot.Counts[surface], Issues: []domain.Issue{}}
	}
	var secretsImported int64
	derivedCounts := map[domain.SurfaceID]domain.Counts{}
	for _, outcome := range outcomes {
		secretsImported += outcome.Secrets
		for surface, counts := range outcome.Derived {
			existing := derivedCounts[surface]
			existing.Source += counts.Source
			existing.Imported += counts.Imported
			existing.Blocked += counts.Blocked
			existing.Failed += counts.Failed
			existing.Unsupported += counts.Unsupported
			derivedCounts[surface] = existing
		}
	}
	// Derived surfaces ride along with their owner: when conversations is
	// imported, messages and labels are composed whether or not the selection
	// names them, because they have no independent import step.
	compose := append([]domain.SurfaceID(nil), selection.Effective...)
	if slices.Contains(selection.Effective, domain.SurfaceConversations) {
		for _, derived := range []domain.SurfaceID{domain.SurfaceMessages, domain.SurfaceLabels} {
			if !slices.Contains(compose, derived) {
				compose = append(compose, derived)
			}
		}
	}
	for _, surface := range compose {
		counts := snapshot.Counts[surface]
		issues := []domain.Issue{}
		state := domain.SurfaceComplete
		switch {
		case surface == domain.SurfaceSecrets:
			counts.Imported = secretsImported
			counts.Skipped = 0
			if counts.Imported != counts.Source {
				state = domain.SurfacePartial
			}
		case surface == domain.SurfaceMessages || surface == domain.SurfaceLabels:
			// Derived surfaces: counts come from the conversations outcome,
			// with the snapshot keeping the source authority.
			if derived, ok := derivedCounts[surface]; ok {
				// The snapshot only counts surfaces in the effective
				// selection, so a derived surface's authority is the owning
				// import itself: the writer counts what the source rows
				// actually carried.
				counts.Source = derived.Source
				counts.Imported = derived.Imported
				counts.Blocked = derived.Blocked
				counts.Failed = derived.Failed
				if surface == domain.SurfaceLabels {
					counts.Unsupported = derived.Unsupported
				}
			} else {
				counts.Imported = 0
				counts.Skipped = counts.Source
			}
			if counts.Imported != counts.Source || counts.Blocked > 0 || counts.Unsupported > 0 {
				state = domain.SurfacePartial
			}
		case unimplemented[surface]:
			counts.Imported = 0
			counts.Skipped = counts.Source
			state = domain.SurfacePartial
			issues = []domain.Issue{{Code: "SURFACE_NOT_IMPLEMENTED", Message: "surface import is not implemented in this migration slice; the surface was skipped without target writes.", Retryable: false}}
		default:
			outcome := outcomes[surface]
			counts.Imported = outcome.Counts.Imported
			counts.Skipped = outcome.Counts.Skipped
			counts.Failed = outcome.Counts.Failed
			issues = append(issues, loaded[surface].issues...)
			issues = append(issues, outcome.Issues...)
		}
		if counts.Unsupported > 0 || counts.Failed > 0 || counts.Blocked > 0 {
			state = domain.SurfacePartial
		}
		results[surface] = domain.SurfaceResult{State: state, Counts: counts, Issues: issues}
	}

	if importErr != nil {
		// Fatal failure: best-effort failed receipt, marker stays for resume.
		_ = a.targets.FinishRun(ctx, domain.RunOutcome{Status: domain.ReceiptFailed, Surfaces: results, Warnings: []string{}})
		return Report{}, importErr
	}

	status := domain.ReceiptComplete
	for _, surface := range compose {
		result := results[surface]
		if result.State != domain.SurfaceComplete || result.Counts.Unsupported != 0 || result.Counts.Failed != 0 || result.Counts.Blocked != 0 {
			status = domain.ReceiptPartial
		}
	}
	if err := a.targets.FinishRun(ctx, domain.RunOutcome{Status: status, Surfaces: results, Warnings: []string{}}); err != nil {
		return Report{}, err
	}
	report.Surfaces = results
	if status == domain.ReceiptPartial {
		report.Result = "partial"
		report.ExitCode = 3
	} else {
		report.Result = "complete"
		report.ExitCode = 0
	}
	return report, nil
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
		// Derived surfaces are exempt like in ValidateBundle: their counts
		// depend on target-side reconciliation (label uniqueness, fused
		// message writes), so the receipt is their authority.
		if surface == domain.SurfaceMessages || surface == domain.SurfaceLabels {
			continue
		}
		receiptCounts := receipt.Surfaces[surface].Counts
		snapshotCounts := snapshot.Counts[surface]
		if receiptCounts.Source != snapshotCounts.Source || receiptCounts.Unsupported != snapshotCounts.Unsupported {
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
