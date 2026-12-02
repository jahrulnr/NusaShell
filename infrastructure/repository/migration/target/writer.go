package target

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	domain "github.com/jahrulnr/nusashell/infrastructure/domain/migration"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoagent "github.com/jahrulnr/nusashell/infrastructure/repository/agent"
	repoapprovalrule "github.com/jahrulnr/nusashell/infrastructure/repository/approvalrule"
	repoautomation "github.com/jahrulnr/nusashell/infrastructure/repository/automation"
	repobrowserhistory "github.com/jahrulnr/nusashell/infrastructure/repository/browserhistory"
	repobrowserlogin "github.com/jahrulnr/nusashell/infrastructure/repository/browserlogin"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	repomcpserver "github.com/jahrulnr/nusashell/infrastructure/repository/mcpserver"
	"github.com/jahrulnr/nusashell/infrastructure/repository/migration/control"
	"github.com/jahrulnr/nusashell/infrastructure/repository/migration/pathutil"
	repoproject "github.com/jahrulnr/nusashell/infrastructure/repository/project"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
	"github.com/jahrulnr/nusashell/infrastructure/repository/storagelease"
	repostore "github.com/jahrulnr/nusashell/infrastructure/repository/store"
	repoupload "github.com/jahrulnr/nusashell/infrastructure/repository/upload"
	rootmigration "github.com/jahrulnr/nusashell/migration"
)

var errItemFailure = errors.New("item failure")

// snapshotFlushInterval is the number of newly reserved objects that
// accumulate before the control snapshot is flushed mid-surface.
const snapshotFlushInterval = 250

type activeRun struct {
	input                domain.RunStart
	marker               domain.MigrationMarker
	receipt              domain.Receipt
	idMap                domain.IDMap
	ledger               int64
	lastState            map[string]string
	index                map[string]int
	committedKinds       map[string]int64
	committedTargets     map[string]bool
	committedByFirstPart map[string]string
	dirty                int64
}

// StartRun creates or resumes the migration control bundle and opens the
// target database. The marker is written before the first control or data
// object; resume reuses the existing migration ID and ledger sequence.
func (r *Repository) StartRun(ctx context.Context, input domain.RunStart) (domain.RunState, error) {
	if err := ctx.Err(); err != nil {
		return domain.RunState{}, err
	}
	if input.Lease == nil {
		return domain.RunState{}, fmt.Errorf("%w: migration lease capability is required", domain.ErrStateConflict)
	}
	if r.run != nil {
		return domain.RunState{}, fmt.Errorf("%w: migration run is already active", domain.ErrStateConflict)
	}
	store := control.NewStore(input.Target.StorageRoot)
	receipt, receiptExists, err := store.ReadReceipt()
	if err != nil {
		return domain.RunState{}, err
	}
	now := time.Now().UTC()
	var idMap domain.IDMap
	var ledgerEntries []domain.LedgerEntry
	var marker domain.MigrationMarker
	if receiptExists {
		var exists bool
		idMap, exists, err = store.ReadIDMap()
		if err != nil {
			return domain.RunState{}, err
		}
		if !exists {
			return domain.RunState{}, fmt.Errorf("%w: receipt exists without its ID map", domain.ErrStateConflict)
		}
		ledgerEntries, exists, err = store.ReadLedger()
		if err != nil {
			return domain.RunState{}, err
		}
		if !exists {
			return domain.RunState{}, fmt.Errorf("%w: receipt exists without its ledger", domain.ErrStateConflict)
		}
		if err := validateResumeHeaders(receipt, idMap, ledgerEntries); err != nil {
			return domain.RunState{}, err
		}
		if receipt.Source.Fingerprint != input.Fingerprint {
			return domain.RunState{}, fmt.Errorf("%w: source differs from receipt", domain.ErrSourceFingerprintMismatch)
		}
		if receipt.PlanDigest != input.PlanDigest || !sameSurfaceSlice(receipt.Selection.Requested, input.Selection.Requested) || !sameSurfaceSlice(receipt.Selection.Effective, input.Selection.Effective) {
			return domain.RunState{}, fmt.Errorf("%w: migration plan or selection differs from receipt", domain.ErrStateConflict)
		}
		if receipt.Target.Identity.Volume != input.Target.Identity.Volume || receipt.Target.Identity.File != input.Target.Identity.File {
			return domain.RunState{}, fmt.Errorf("%w: target identity differs from receipt", domain.ErrStateConflict)
		}
		if receipt.Status == domain.ReceiptComplete {
			return domain.RunState{}, fmt.Errorf("%w: complete receipt must be handled as an idempotent no-op", domain.ErrStateConflict)
		}
		existing, err := storagelease.ReadMarker(input.Target.StorageRoot)
		if err != nil {
			return domain.RunState{}, err
		}
		if existing != nil {
			if existing.MigrationID != receipt.MigrationID || existing.Target.Volume != input.Target.Identity.Volume || existing.Target.File != input.Target.Identity.File {
				return domain.RunState{}, fmt.Errorf("%w: marker and receipt identify different migrations", domain.ErrStateConflict)
			}
			marker = domain.MigrationMarker{FormatVersion: existing.FormatVersion, MigrationID: existing.MigrationID, Target: input.Target.Identity, StartedAt: existing.StartedAt, Status: existing.Status}
		}
		inProgressWithoutMarker := existing == nil && receipt.Status == domain.ReceiptInProgress
		if receipt.Status == domain.ReceiptPartial || receipt.Status == domain.ReceiptFailed {
			archived := receipt
			if err := store.WriteReceiptRevision(archived); err != nil {
				existingRevision, exists, readErr := store.ReadReceiptRevision(archived.Revision)
				if readErr != nil || !exists || existingRevision.MigrationID != archived.MigrationID || existingRevision.PlanDigest != archived.PlanDigest {
					return domain.RunState{}, migrationWriteError(err)
				}
			}
			previous := append([]int64(nil), receipt.Artifacts.PreviousRevisions...)
			if !containsRevision(previous, receipt.Revision) {
				previous = append(previous, receipt.Revision)
			}
			receipt.Revision++
			receipt.Status = domain.ReceiptInProgress
			receipt.FinishedAt = nil
			receipt.Verify = domain.VerifyResult{Status: domain.VerifyNotRun, Checks: []domain.VerifyCheck{}}
			receipt.Artifacts.PreviousRevisions = previous
		}
		if existing == nil {
			if inProgressWithoutMarker {
				return domain.RunState{}, fmt.Errorf("%w: in-progress receipt has no marker", domain.ErrStateConflict)
			}
			marker = domain.MigrationMarker{FormatVersion: domain.MarkerFormatVersion, MigrationID: receipt.MigrationID, Target: input.Target.Identity, StartedAt: now, Status: domain.MarkerStatusInProgress}
			if err := input.Lease.WriteMarker(marker); err != nil {
				return domain.RunState{}, migrationWriteError(err)
			}
		}
		receipt.UpdatedAt = now
		if err := store.WriteReceipt(receipt); err != nil {
			return domain.RunState{}, migrationWriteError(err)
		}
	} else {
		migrationID, err := newMigrationID()
		if err != nil {
			return domain.RunState{}, err
		}
		marker = domain.MigrationMarker{FormatVersion: domain.MarkerFormatVersion, MigrationID: migrationID, Target: input.Target.Identity, StartedAt: now, Status: domain.MarkerStatusInProgress}
		if err := input.Lease.WriteMarker(marker); err != nil {
			return domain.RunState{}, migrationWriteError(err)
		}
		surfaces := domain.NewSurfaceResults()
		for _, surface := range input.Selection.Effective {
			surfaces[surface] = domain.SurfaceResult{State: domain.SurfacePending, Counts: domain.Counts{}, Issues: []domain.Issue{}}
		}
		for _, surface := range domain.ExcludedSurfaces() {
			surfaces[surface] = domain.SurfaceResult{State: domain.SurfaceExcluded, Counts: domain.Counts{}, Issues: []domain.Issue{}}
		}
		receipt = domain.Receipt{
			FormatVersion: domain.FormatVersion, MigrationID: migrationID, Revision: 1, Status: domain.ReceiptInProgress,
			Source:     input.Source,
			Target:     input.Target,
			Selection:  input.Selection,
			PlanDigest: input.PlanDigest,
			StartedAt:  now, UpdatedAt: now,
			Surfaces:  surfaces,
			Verify:    domain.VerifyResult{Status: domain.VerifyNotRun, Checks: []domain.VerifyCheck{}},
			Artifacts: domain.Artifacts{PreviousRevisions: []int64{}},
			Warnings:  []string{},
		}
		receipt.Source.Fingerprint = input.Fingerprint
		receipt.Source.SchemaVersion = input.SchemaVersion
		if err := store.WriteReceipt(receipt); err != nil {
			return domain.RunState{}, migrationWriteError(err)
		}
		idMap = domain.IDMap{FormatVersion: domain.FormatVersion, MigrationID: migrationID, PlanDigest: input.PlanDigest, UpdatedAt: now, Bindings: []domain.IDBinding{}}
		if err := store.WriteIDMap(idMap); err != nil {
			return domain.RunState{}, migrationWriteError(err)
		}
		if err := store.CreateLedger(); err != nil {
			return domain.RunState{}, migrationWriteError(err)
		}
		ledgerEntries = []domain.LedgerEntry{}
	}
	lastState := map[string]string{}
	index := map[string]int{}
	committedKinds := map[string]int64{}
	committedTargets := map[string]bool{}
	committedByFirstPart := map[string]string{}
	if len(ledgerEntries) > 0 {
		// The ledger is authoritative: rebuild bindings rather than trusting
		// the snapshot, which a crash may have left behind the ledger.
		replayed, err := replayLedger(ledgerEntries)
		if err != nil {
			return domain.RunState{}, err
		}
		idMap.Bindings = replayed.bindings
		lastState = replayed.lastState
		index = replayed.index
		committedKinds = replayed.committedKinds
		committedTargets = replayed.committedTargets
		committedByFirstPart = replayed.committedByFirstPart
	}
	db, err := repostore.Open(ctx, filepath.Join(input.Target.StorageRoot, "nusashell.db"), rootmigration.Files)
	if err != nil {
		return domain.RunState{}, migrationWriteError(err)
	}
	secrets, err := reposecret.New(filepath.Join(input.Target.StorageRoot, "secrets.db"))
	if err != nil {
		_ = db.Close()
		return domain.RunState{}, migrationWriteError(err)
	}
	r.controlStore = store
	r.db = db
	r.projects = repoproject.New(db)
	r.secrets = secrets
	r.agents = repoagent.New(filepath.Join(input.Target.StorageRoot, "agents"), secrets)
	r.mcpservers = repomcpserver.New(db, secrets)
	r.conversations = repoconversation.NewConversationRepository(filepath.Join(input.Target.StorageRoot, "conversations"))
	uploads, err := repoupload.New(filepath.Join(input.Target.StorageRoot, "uploads"))
	if err != nil {
		_ = secrets.Close()
		_ = db.Close()
		return domain.RunState{}, migrationWriteError(err)
	}
	r.uploads = uploads
	r.run = &activeRun{input: input, marker: marker, receipt: receipt, idMap: idMap, ledger: int64(len(ledgerEntries)), lastState: lastState, index: index, committedKinds: committedKinds, committedTargets: committedTargets, committedByFirstPart: committedByFirstPart}
	return domain.RunState{MigrationID: receipt.MigrationID, Receipt: receipt, IDMap: idMap, Ledger: ledgerEntries}, nil
}

// ImportSurface imports one selected surface. A2 implements projects, agents,
// and MCP servers; other surfaces return ErrMigrationIncomplete so the
// application records its explicit skip outcome.
func (r *Repository) ImportSurface(ctx context.Context, input domain.SurfaceInput) (domain.SurfaceOutcome, error) {
	if err := input.Validate(); err != nil {
		return domain.SurfaceOutcome{}, err
	}
	if r.run == nil || r.controlStore == nil {
		return domain.SurfaceOutcome{}, fmt.Errorf("%w: migration run is not active", domain.ErrStateConflict)
	}
	switch input.Surface {
	case domain.SurfaceProjects:
		return r.importProjectsSurface(ctx, input.Payload.Projects)
	case domain.SurfaceAgents:
		return r.importAgentsSurface(ctx, input.Payload.Agents)
	case domain.SurfaceMCP:
		return r.importMCPSurface(ctx, input.Payload.MCPServers)
	case domain.SurfaceWorkspace:
		return r.importWorkspaceSurface(ctx, input.Payload.Workspace)
	case domain.SurfaceUploads:
		return r.importUploadsSurface(ctx, input.Payload.Uploads)
	case domain.SurfaceConversations:
		return r.importConversationsSurface(ctx, input.Payload.Conversations)
	case domain.SurfaceSettings:
		return r.importSettingsSurface(ctx, input.Payload.Settings)
	case domain.SurfaceAutomations:
		return r.importAutomationsSurface(ctx, input.Payload.Automations)
	case domain.SurfaceAutomationRuns:
		return r.importAutomationRunsSurface(ctx, input.Payload.AutomationRuns)
	case domain.SurfaceApprovalRules:
		return r.importApprovalRulesSurface(ctx, input.Payload.ApprovalRules)
	case domain.SurfaceChannelLinks:
		return r.importChannelLinksSurface(ctx, input.Payload.ChannelLinks)
	case domain.SurfaceChannelHistory:
		return r.importChannelHistorySurface(ctx, input.Payload.ChannelHistory)
	case domain.SurfaceBrowserHistory:
		return r.importBrowserHistorySurface(ctx, input.Payload.BrowserHistory)
	case domain.SurfaceBrowserLogins:
		return r.importBrowserLoginsSurface(ctx, input.Payload.BrowserLogins)
	case domain.SurfaceBrowserRecordings:
		return r.importBrowserRecordingsSurface(ctx, input.Payload.BrowserRecordings)
	case domain.SurfaceWhatsAppDevice:
		return r.importWhatsAppDeviceSurface(ctx, input.Payload.WhatsAppDevice)
	}
	return domain.SurfaceOutcome{}, fmt.Errorf("%w: surface %s is not implemented by the target writer", domain.ErrMigrationIncomplete, input.Surface)
}

func (r *Repository) importProjectsSurface(ctx context.Context, records []domain.ProjectRecord) (domain.SurfaceOutcome, error) {
	outcome := domain.SurfaceOutcome{Counts: domain.Counts{Source: int64(len(records))}, Issues: []domain.Issue{}, Objects: []domain.ImportedObject{}}
	for _, record := range records {
		object, err := r.importProject(ctx, record)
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
	if err := r.finishSurfaceCounts(domain.SurfaceProjects, &outcome, "project", int64(len(records))); err != nil {
		return outcome, err
	}
	return outcome, nil
}

func (r *Repository) importAgentsSurface(ctx context.Context, records []domain.AgentRecord) (domain.SurfaceOutcome, error) {
	outcome := domain.SurfaceOutcome{Counts: domain.Counts{Source: int64(len(records))}, Issues: []domain.Issue{}, Objects: []domain.ImportedObject{}}
	for _, record := range records {
		object, secrets, issues, err := r.importAgent(ctx, record)
		outcome.Issues = append(outcome.Issues, issues...)
		outcome.Secrets += secrets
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
	for _, issue := range outcome.Issues {
		if issue.Code == "AGENT_ENABLED_UNSUPPORTED" {
			outcome.Counts.Unsupported++
		}
	}
	if err := r.finishSurfaceCounts(domain.SurfaceAgents, &outcome, "agent", int64(len(records))); err != nil {
		return outcome, err
	}
	return outcome, nil
}

func (r *Repository) importMCPSurface(ctx context.Context, records []domain.MCPServerRecord) (domain.SurfaceOutcome, error) {
	outcome := domain.SurfaceOutcome{Counts: domain.Counts{Source: int64(len(records))}, Issues: []domain.Issue{}, Objects: []domain.ImportedObject{}}
	for _, record := range records {
		object, secrets, err := r.importMCPServer(ctx, record)
		outcome.Secrets += secrets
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
	if err := r.finishSurfaceCounts(domain.SurfaceMCP, &outcome, "mcp", int64(len(records))); err != nil {
		return outcome, err
	}
	return outcome, nil
}

// finishSurfaceCounts reconciles the per-surface receipt counters after the
// object loop and durably writes the in-progress receipt.
func (r *Repository) finishSurfaceCounts(surface domain.SurfaceID, outcome *domain.SurfaceOutcome, kind string, source int64) error {
	imported := r.run.committedKinds[kind]
	outcome.Counts.Imported = imported
	result := r.run.receipt.Surfaces[surface]
	result.State = domain.SurfaceComplete
	if outcome.Counts.Failed > 0 || outcome.Counts.Unsupported > 0 {
		result.State = domain.SurfacePartial
	}
	result.Counts.Source = source
	result.Counts.Imported = imported
	result.Counts.Failed = outcome.Counts.Failed
	result.Counts.Unsupported = outcome.Counts.Unsupported
	if result.Issues == nil {
		result.Issues = []domain.Issue{}
	}
	r.run.receipt.Surfaces[surface] = result
	return r.flushSnapshot()
}

// importObject runs the shared reserve/write/digest/commit lifecycle for one
// object. writeObject performs the actual target write (including any secret
// values) and digestOf re-reads the stored digest; both are surface-specific.
func (r *Repository) importObject(ctx context.Context, surface domain.SurfaceID, source domain.SourceRef, target domain.TargetRef, writeObject func() error, digestOf func(context.Context, string) (string, error)) (domain.ImportedObject, error) {
	key, err := source.Key()
	if err != nil {
		return domain.ImportedObject{}, err
	}
	bindingIndex, known := r.run.index[key]
	if !known {
		bindingIndex = -1
	}
	if bindingIndex >= 0 && r.run.idMap.Bindings[bindingIndex].Status == domain.BindingCommitted {
		digest, err := digestOf(ctx, target.ID)
		if err != nil || digest != r.run.idMap.Bindings[bindingIndex].ObjectDigest {
			return domain.ImportedObject{}, targetObjectConflict(target.ID)
		}
		return domain.ImportedObject{Source: source, Target: target, Digest: digest, State: domain.LedgerSkipped}, nil
	}
	if bindingIndex < 0 {
		if err := r.appendLedger(surface, source, target, domain.OperationReserve, domain.LedgerReserved, "", "", ""); err != nil {
			return domain.ImportedObject{}, err
		}
		r.run.idMap.Bindings = append(r.run.idMap.Bindings, domain.IDBinding{Source: source, Target: target, Status: domain.BindingReserved})
		bindingIndex = len(r.run.idMap.Bindings) - 1
		r.run.index[key] = bindingIndex
		r.run.dirty++
	} else if r.run.lastState[key] == domain.LedgerFailed {
		if err := r.appendLedger(surface, source, target, domain.OperationReserve, domain.LedgerReserved, "", "", ""); err != nil {
			return domain.ImportedObject{}, err
		}
	}
	if err := writeObject(); err != nil {
		if errors.Is(err, errItemFailure) {
			if ledgerErr := r.appendLedger(surface, source, target, domain.OperationFail, domain.LedgerFailed, "", "UNSUPPORTED_FIELD", "object cannot be represented by the target"); ledgerErr != nil {
				return domain.ImportedObject{}, ledgerErr
			}
			if r.run.dirty >= snapshotFlushInterval {
				if flushErr := r.flushSnapshot(); flushErr != nil {
					return domain.ImportedObject{}, flushErr
				}
			}
			return domain.ImportedObject{Source: source, Target: target, State: domain.LedgerFailed}, errItemFailure
		}
		_ = r.appendLedger(surface, source, target, domain.OperationFail, domain.LedgerFailed, "", "TARGET_OBJECT_CONFLICT", "target object differs from the imported object")
		if errors.Is(err, repoproject.ErrProjectImportConflict) || errors.Is(err, repoagent.ErrAgentImportConflict) || errors.Is(err, repomcpserver.ErrMCPServerImportConflict) {
			return domain.ImportedObject{}, targetObjectConflict(target.ID)
		}
		return domain.ImportedObject{}, migrationWriteError(err)
	}
	digest, err := digestOf(ctx, target.ID)
	if err != nil {
		_ = r.appendLedger(surface, source, target, domain.OperationFail, domain.LedgerFailed, "", "MIGRATION_WRITE_FAILED", "object digest cannot be read")
		return domain.ImportedObject{}, migrationWriteError(err)
	}
	if err := r.appendLedger(surface, source, target, domain.OperationCommit, domain.LedgerCommitted, digest, "", ""); err != nil {
		return domain.ImportedObject{}, err
	}
	r.run.idMap.Bindings[bindingIndex].Status = domain.BindingCommitted
	r.run.idMap.Bindings[bindingIndex].ObjectDigest = digest
	r.run.committedKinds[target.Kind]++
	r.run.committedTargets[target.Kind+"/"+target.ID] = true
	if len(source.IDParts) > 0 {
		r.run.committedByFirstPart[source.Kind+"|"+source.IDParts[0]] = target.ID
	}
	result := r.run.receipt.Surfaces[surface]
	result.Counts.Imported = r.run.committedKinds[target.Kind]
	r.run.receipt.Surfaces[surface] = result
	if r.run.dirty >= snapshotFlushInterval {
		if err := r.flushSnapshot(); err != nil {
			return domain.ImportedObject{}, err
		}
	}
	return domain.ImportedObject{Source: source, Target: target, Digest: digest, State: domain.LedgerCommitted}, nil
}

func surfaceTargetID(surface domain.SurfaceID, kind string, source domain.SourceRef) (string, error) {
	canonical, err := source.Canonical()
	if err != nil {
		return "", err
	}
	input := append([]byte(string(surface)+"|"), canonical...)
	return domain.DeterministicID(domain.TargetPrefix(kind), input), nil
}

func (r *Repository) importProject(ctx context.Context, record domain.ProjectRecord) (domain.ImportedObject, error) {
	targetID, err := surfaceTargetID(domain.SurfaceProjects, "project", record.Source)
	if err != nil {
		return domain.ImportedObject{}, err
	}
	target := domain.TargetRef{Kind: "project", ID: targetID}
	write := func() error {
		paths := mapProjectRootPaths(record.RootPaths, r.run.input.Source.Root, r.run.input.Target.WorkspaceChild)
		created := time.UnixMilli(record.CreatedAtMs).UTC()
		updated := time.UnixMilli(record.UpdatedAtMs).UTC()
		project, err := aggregate.NewProject(targetID, record.Name, paths, created)
		if err != nil {
			return errItemFailure
		}
		project.SetPinned(record.Pinned)
		return r.projects.Import(ctx, project, created, updated)
	}
	return r.importObject(ctx, domain.SurfaceProjects, record.Source, target, write, r.projects.ImportDigest)
}

// importAgent writes the agent's secret values first and the JSON record
// second, so the file never references a vault entry that does not exist.
func (r *Repository) importAgent(ctx context.Context, record domain.AgentRecord) (domain.ImportedObject, int64, []domain.Issue, error) {
	targetID, err := surfaceTargetID(domain.SurfaceAgents, "agent", record.Source)
	if err != nil {
		return domain.ImportedObject{}, 0, nil, err
	}
	target := domain.TargetRef{Kind: "agent", ID: targetID}
	issues := []domain.Issue{}
	if !record.Enabled {
		issues = append(issues, domain.Issue{Code: "AGENT_ENABLED_UNSUPPORTED", Source: &record.Source, Field: "enabled",
			Message: "disabled agent state has no exact target equivalent; imported with auto-start off", Retryable: false})
	}
	nonPortable := agentNonPortableFields(record)
	if len(nonPortable) > 0 {
		issues = append(issues, domain.Issue{Code: "FIELD_NOT_PORTABLE", Source: &record.Source, Field: strings.Join(nonPortable, ","),
			Message: "source agent metadata has no target representation and was not imported", Retryable: false})
	}
	var secretCount int64
	write := func() error {
		env := map[string]string{}
		for _, named := range record.Env {
			if named.Name == "" {
				continue
			}
			if named.HasValue {
				plaintext := named.Value.Reveal()
				key := drepo.AgentSecretKey(targetID, named.Name)
				if err := r.secrets.Set(ctx, key, string(plaintext)); err != nil {
					clearBytes(plaintext)
					return migrationWriteError(err)
				}
				clearBytes(plaintext)
				secretCount++
				env[named.Name] = valueobject.SecretRef(key)
			} else {
				env[named.Name] = ""
			}
		}
		policy, ok := enum.ParseApprovalPolicy(record.ApprovalPolicy)
		if !ok {
			return errItemFailure
		}
		agent, err := aggregate.NewAgent(targetID, record.Name, record.Command, record.Args, policy)
		if err != nil {
			return errItemFailure
		}
		if err := agent.SetEnv(env); err != nil {
			return errItemFailure
		}
		agent.SetAutoStart(record.Enabled && record.AutoStart)
		return r.agents.Import(ctx, &agent)
	}
	object, err := r.importObject(ctx, domain.SurfaceAgents, record.Source, target, write, r.agents.ImportDigest)
	return object, secretCount, issues, err
}

func (r *Repository) importMCPServer(ctx context.Context, record domain.MCPServerRecord) (domain.ImportedObject, int64, error) {
	targetID, err := surfaceTargetID(domain.SurfaceMCP, "mcp", record.Source)
	if err != nil {
		return domain.ImportedObject{}, 0, err
	}
	target := domain.TargetRef{Kind: "mcp", ID: targetID}
	var secretCount int64
	write := func() error {
		created := time.UnixMilli(record.CreatedAtMs).UTC()
		updated := time.UnixMilli(record.UpdatedAtMs).UTC()
		server, err := aggregate.NewMCPServer(targetID, record.Name, created)
		if err != nil {
			return errItemFailure
		}
		reveal := func(named []domain.NamedSecret) map[string]string {
			out := map[string]string{}
			for _, entry := range named {
				if entry.Name == "" {
					continue
				}
				plaintext := entry.Value.Reveal()
				out[entry.Name] = string(plaintext)
				clearBytes(plaintext)
				if entry.HasValue {
					secretCount++
				}
			}
			return out
		}
		transport, ok := enum.ParseMCPTransport(record.Transport)
		if !ok {
			return errItemFailure
		}
		if transport.Remote() {
			if err := server.SetRemote(transport, record.URL, reveal(record.Headers)); err != nil {
				return errItemFailure
			}
		} else if err := server.SetStdio(record.Command, record.Args, reveal(record.Env)); err != nil {
			return errItemFailure
		}
		server.SetEnabled(record.Enabled)
		server.Restore(created, updated)
		return r.mcpservers.Import(ctx, server)
	}
	object, err := r.importObject(ctx, domain.SurfaceMCP, record.Source, target, write, r.mcpservers.ImportDigest)
	return object, secretCount, err
}

// agentNonPortableFields lists source agent metadata with no target
// representation, so the loss is explicit rather than silent.
func agentNonPortableFields(record domain.AgentRecord) []string {
	fields := []string{}
	add := func(cond bool, name string) {
		if cond {
			fields = append(fields, name)
		}
	}
	add(record.Slug != "", "slug")
	add(record.Description != "", "description")
	add(record.Cwd != "", "cwd")
	add(record.Icon != "", "icon")
	add(record.Color != "", "color")
	add(record.DefaultModel != "", "default_model")
	add(len(record.Models) > 0 && string(record.Models) != "[]", "models_json")
	add(len(record.ConfigOptions) > 0 && string(record.ConfigOptions) != "[]", "config_options_json")
	add(len(record.Capabilities) > 0 && string(record.Capabilities) != "{}", "capabilities_json")
	add(len(record.AuthMethods) > 0 && string(record.AuthMethods) != "[]", "auth_methods_json")
	add(record.Status != "" && record.Status != "unknown", "status")
	add(record.LastError != "", "last_error")
	add(record.LastProbeAtMs != 0, "last_probe_at")
	add(true, "created_at")
	add(true, "updated_at")
	return fields
}

// FinishRun verifies committed objects, writes the terminal receipt, and
// closes the marker as the last target metadata operation.
func (r *Repository) FinishRun(ctx context.Context, outcome domain.RunOutcome) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.run == nil || r.controlStore == nil {
		return fmt.Errorf("%w: migration run is not active", domain.ErrStateConflict)
	}
	verify := outcome.Verify
	status := outcome.Status
	if status != domain.ReceiptFailed {
		var failed bool
		verify, failed = r.verifyCommittedObjects(status)
		if failed {
			status = domain.ReceiptFailed
		}
	}
	if r.db != nil {
		if _, err := r.db.ExecContext(ctx, `PRAGMA wal_checkpoint(FULL)`); err != nil {
			return migrationWriteError(err)
		}
		if err := r.db.Close(); err != nil {
			return migrationWriteError(err)
		}
		r.db = nil
	}
	if r.secrets != nil {
		if err := r.secrets.Close(); err != nil {
			return migrationWriteError(err)
		}
		r.secrets = nil
	}
	receipt := r.run.receipt
	for surface, result := range outcome.Surfaces {
		receipt.Surfaces[surface] = result
	}
	receipt.Status = status
	receipt.Verify = verify
	receipt.Warnings = append([]string(nil), outcome.Warnings...)
	now := time.Now().UTC()
	receipt.UpdatedAt = now
	receipt.FinishedAt = &now
	if err := r.writeIDMap(); err != nil {
		return err
	}
	if err := r.controlStore.WriteReceipt(receipt); err != nil {
		return migrationWriteError(err)
	}
	r.run.dirty = 0
	if verify.Status == domain.VerifyFail {
		return fmt.Errorf("%w: committed target objects fail digest verification", domain.ErrVerifyFailed)
	}
	if status == domain.ReceiptFailed {
		// Fatal failure leaves the marker: the next run resumes through it.
		r.controlStore = nil
		r.projects = nil
		r.agents = nil
		r.mcpservers = nil
		r.run = nil
		return nil
	}
	if err := r.run.input.Lease.CloseMarker(r.run.marker); err != nil {
		return migrationWriteError(err)
	}
	r.controlStore = nil
	r.projects = nil
	r.agents = nil
	r.mcpservers = nil
	r.run = nil
	return nil
}

// verifyCommittedObjects recomputes every committed project binding digest
// while the writer still holds the database open. It is the internal verify
// step the contract requires before the terminal receipt.
func (r *Repository) verifyCommittedObjects(status string) (domain.VerifyResult, bool) {
	checks := []domain.VerifyCheck{}
	failed := false
	for _, binding := range r.run.idMap.Bindings {
		if binding.Status != domain.BindingCommitted {
			continue
		}
		surface, digestOf := r.digestFn(binding.Target.Kind)
		if digestOf == nil {
			continue
		}
		actual, err := digestOf(context.Background(), binding.Target.ID)
		check := domain.VerifyCheck{Surface: surface, Name: "object digest", Status: domain.CheckPass, Expected: binding.ObjectDigest, Actual: actual}
		if err != nil || actual != binding.ObjectDigest {
			check.Status = domain.CheckFail
			if err != nil {
				check.Actual = "unreadable"
			}
			failed = true
		}
		checks = append(checks, check)
	}
	verifyStatus := domain.VerifyPass
	if status == domain.ReceiptPartial {
		verifyStatus = domain.VerifyPartial
	}
	if failed {
		verifyStatus = domain.VerifyFail
	}
	return domain.VerifyResult{Status: verifyStatus, Checks: checks}, failed
}

func (r *Repository) digestFn(kind string) (string, func(context.Context, string) (string, error)) {
	switch kind {
	case "project":
		return string(domain.SurfaceProjects), r.projects.ImportDigest
	case "agent":
		return string(domain.SurfaceAgents), r.agents.ImportDigest
	case "mcp":
		return string(domain.SurfaceMCP), r.mcpservers.ImportDigest
	case "conversation":
		return string(domain.SurfaceConversations), r.conversations.ImportDigest
	case "upload":
		return string(domain.SurfaceUploads), r.uploads.ImportDigest
	case "automation":
		return string(domain.SurfaceAutomations), func(ctx context.Context, id string) (string, error) {
			return repoautomation.New(r.db).ImportDigest(ctx, id)
		}
	case "automation-run":
		return string(domain.SurfaceAutomationRuns), func(ctx context.Context, id string) (string, error) {
			return repoautomation.New(r.db).RunDigest(ctx, id)
		}
	case "approval-rule":
		return string(domain.SurfaceApprovalRules), func(ctx context.Context, id string) (string, error) {
			return repoapprovalrule.New(r.db).ImportDigest(ctx, id)
		}
	case "setting":
		return string(domain.SurfaceSettings), r.settingDigestByID
	case "channel-link":
		return string(domain.SurfaceChannelLinks), r.channelLinkDigestByID
	case "channel-message":
		return string(domain.SurfaceChannelHistory), r.chatMessageDigestByID
	case "browser-history":
		return string(domain.SurfaceBrowserHistory), r.browserHistoryDigestByID
	case "browser-login":
		return string(domain.SurfaceBrowserLogins), func(ctx context.Context, id string) (string, error) {
			return repobrowserlogin.New(r.db, r.secrets).ImportDigest(ctx, id)
		}
	case "browser-recording":
		return string(domain.SurfaceBrowserRecordings), func(ctx context.Context, id string) (string, error) {
			return recordingManifestDigest(filepath.Join(r.run.input.Target.StorageRoot, "recordings", id))
		}
	case "whatsapp-device":
		return string(domain.SurfaceWhatsAppDevice), func(_ context.Context, id string) (string, error) {
			return whatsappDeviceStructuralDigest(filepath.Join(r.run.input.Target.StorageRoot, "whatsapp.db"))
		}
	case "workspace":
		return string(domain.SurfaceWorkspace), func(_ context.Context, id string) (string, error) {
			path, err := r.workspacePathForID(id)
			if err != nil {
				return "", err
			}
			return hashTargetFile(path)
		}
	}
	return "", nil
}

// workspacePathForID recovers the copied file a workspace binding refers to.
// The binding's source id part is the workspace-relative path, so the target
// file is the workspace child plus that relative path.
func (r *Repository) workspacePathForID(id string) (string, error) {
	if r.run == nil {
		return "", fmt.Errorf("%w: migration run is not active", domain.ErrStateConflict)
	}
	for _, binding := range r.run.idMap.Bindings {
		if binding.Target.Kind == "workspace" && binding.Target.ID == id && len(binding.Source.IDParts) > 0 {
			relative := filepath.Clean(binding.Source.IDParts[0])
			if strings.HasPrefix(relative, "..") || filepath.IsAbs(relative) {
				return "", fmt.Errorf("workspace binding path escapes")
			}
			return filepath.Join(r.run.input.Target.WorkspaceChild, relative), nil
		}
	}
	return "", fmt.Errorf("workspace binding %s not found", id)
}

// VerifyRun is the read-only `--verify` implementation: it re-reads the
// control bundle, reconciles receipt/ledger/ID map, and recomputes every
// committed object digest. It never writes and never repairs.
func (r *Repository) VerifyRun(ctx context.Context, storageRoot string) (domain.VerifyResult, error) {
	if err := ctx.Err(); err != nil {
		return domain.VerifyResult{}, err
	}
	store := control.NewStore(storageRoot)
	receipt, exists, err := store.ReadReceipt()
	if err != nil {
		return domain.VerifyResult{}, err
	}
	if !exists {
		return domain.VerifyResult{}, fmt.Errorf("%w: verify requires a terminal receipt", domain.ErrReceiptMissing)
	}
	idMap, exists, err := store.ReadIDMap()
	if err != nil {
		return domain.VerifyResult{}, err
	}
	if !exists {
		return domain.VerifyResult{}, fmt.Errorf("%w: receipt exists without its ID map", domain.ErrStateConflict)
	}
	ledger, exists, err := store.ReadLedger()
	if err != nil {
		return domain.VerifyResult{}, err
	}
	if !exists {
		return domain.VerifyResult{}, fmt.Errorf("%w: receipt exists without its ledger", domain.ErrStateConflict)
	}
	if err := domain.ValidateBundle(receipt, idMap, ledger); err != nil {
		return domain.VerifyResult{}, err
	}
	checks := []domain.VerifyCheck{}
	failed := false
	committed := int64(0)
	dbPath := filepath.Join(storageRoot, "nusashell.db")
	var dbProjects *repoproject.Repository
	var dbMCP *repomcpserver.Repository
	var fileAgents *repoagent.Repository
	var secretStore *reposecret.Store
	var appDB *sql.DB
	openDB := func() bool {
		if dbProjects != nil {
			return true
		}
		if info, statErr := os.Stat(dbPath); statErr != nil || info.IsDir() {
			return false
		}
		db, openErr := repostore.Open(ctx, dbPath, rootmigration.Files)
		if openErr != nil {
			return false
		}
		appDB = db
		secrets, secErr := reposecret.New(filepath.Join(storageRoot, "secrets.db"))
		if secErr != nil {
			_ = db.Close()
			return false
		}
		secretStore = secrets
		dbProjects = repoproject.New(db)
		dbMCP = repomcpserver.New(db, secrets)
		fileAgents = repoagent.New(filepath.Join(storageRoot, "agents"), secrets)
		// The By-ID digest helpers read through these fields; standalone
		// verify opens the same target state, so wiring them here keeps one
		// digest implementation per kind.
		r.db = db
		r.secrets = secrets
		r.agents = fileAgents
		return true
	}
	defer func() {
		if secretStore != nil {
			_ = secretStore.Close()
		}
	}()
	for _, binding := range idMap.Bindings {
		if binding.Status != domain.BindingCommitted {
			continue
		}
		committed++
		var surface string
		var digestOf func(context.Context, string) (string, error)
		switch binding.Target.Kind {
		case "project":
			surface = string(domain.SurfaceProjects)
			if openDB() {
				digestOf = dbProjects.ImportDigest
			}
		case "agent":
			surface = string(domain.SurfaceAgents)
			if openDB() {
				digestOf = fileAgents.ImportDigest
			}
		case "mcp":
			surface = string(domain.SurfaceMCP)
			if openDB() {
				digestOf = dbMCP.ImportDigest
			}
		case "conversation":
			surface = string(domain.SurfaceConversations)
			digestOf = repoconversation.NewConversationRepository(filepath.Join(storageRoot, "conversations")).ImportDigest
		case "upload":
			surface = string(domain.SurfaceUploads)
			if uploadStore, err := repoupload.New(filepath.Join(storageRoot, "uploads")); err == nil {
				digestOf = uploadStore.ImportDigest
			}
		case "workspace":
			surface = string(domain.SurfaceWorkspace)
			workspaceChild := receipt.Target.WorkspaceChild
			if workspaceChild != "" && len(binding.Source.IDParts) > 0 {
				relative := filepath.Clean(binding.Source.IDParts[0])
				if !strings.HasPrefix(relative, "..") && !filepath.IsAbs(relative) {
					path := filepath.Join(workspaceChild, relative)
					digestOf = func(context.Context, string) (string, error) {
						return hashTargetFile(path)
					}
				}
			}
		case "automation":
			surface = string(domain.SurfaceAutomations)
			if openDB() {
				digestOf = repoautomation.New(appDB).ImportDigest
			}
		case "automation-run":
			surface = string(domain.SurfaceAutomationRuns)
			if openDB() {
				digestOf = repoautomation.New(appDB).RunDigest
			}
		case "approval-rule":
			surface = string(domain.SurfaceApprovalRules)
			if openDB() {
				digestOf = repoapprovalrule.New(appDB).ImportDigest
			}
		case "browser-history":
			surface = string(domain.SurfaceBrowserHistory)
			if openDB() {
				digestOf = func(ctx context.Context, id string) (string, error) {
					profile, url, _ := strings.Cut(id, "|")
					return repobrowserhistory.New(appDB).ImportDigest(ctx, profile, url)
				}
			}
		case "browser-login":
			surface = string(domain.SurfaceBrowserLogins)
			if openDB() {
				digestOf = repobrowserlogin.New(appDB, secretStore).ImportDigest
			}
		case "browser-recording":
			surface = string(domain.SurfaceBrowserRecordings)
			digestOf = func(ctx context.Context, id string) (string, error) {
				return recordingManifestDigest(filepath.Join(storageRoot, "recordings", id))
			}
		case "whatsapp-device":
			surface = string(domain.SurfaceWhatsAppDevice)
			path := filepath.Join(storageRoot, "whatsapp.db")
			digestOf = func(context.Context, string) (string, error) {
				return whatsappDeviceStructuralDigest(path)
			}
		case "setting":
			surface = string(domain.SurfaceSettings)
			if openDB() {
				digestOf = func(ctx context.Context, id string) (string, error) {
					return r.settingDigestByID(ctx, id)
				}
			}
		case "channel-link":
			surface = string(domain.SurfaceChannelLinks)
			if openDB() {
				digestOf = func(ctx context.Context, id string) (string, error) {
					return r.channelLinkDigestByID(ctx, id)
				}
			}
		case "channel-message":
			surface = string(domain.SurfaceChannelHistory)
			if openDB() {
				digestOf = func(ctx context.Context, id string) (string, error) {
					return r.chatMessageDigestByID(ctx, id)
				}
			}
		default:
			continue
		}
		if digestOf == nil {
			checks = append(checks, domain.VerifyCheck{Surface: surface, Name: "object digest", Status: domain.CheckFail, Expected: binding.ObjectDigest, Actual: "target database missing"})
			failed = true
			continue
		}
		actual, err := digestOf(ctx, binding.Target.ID)
		check := domain.VerifyCheck{Surface: surface, Name: "object digest", Status: domain.CheckPass, Expected: binding.ObjectDigest, Actual: actual}
		if err != nil || actual != binding.ObjectDigest {
			check.Status = domain.CheckFail
			if err != nil {
				check.Actual = "unreadable"
			}
			failed = true
		}
		checks = append(checks, check)
	}
	// Derived-surface evidence: messages/labels have no ledger lines, so
	// their receipt counts are verified by reading the rooms themselves.
	{
		convs := repoconversation.NewConversationRepository(filepath.Join(storageRoot, "conversations"))
		var messageLines int64
		var labelledRooms int64
		roomSeen := map[string]bool{}
		for _, binding := range idMap.Bindings {
			if binding.Status != domain.BindingCommitted || binding.Target.Kind != "conversation" || roomSeen[binding.Target.ID] {
				continue
			}
			roomSeen[binding.Target.ID] = true
			activeRaw, err := os.ReadFile(filepath.Join(storageRoot, "conversations", binding.Target.ID, "active.jsonl"))
			if err != nil {
				messageLines = -1
				break
			}
			count := int64(0)
			for _, line := range strings.Split(strings.TrimSpace(string(activeRaw)), "\n") {
				if strings.Contains(line, `"type":"message"`) {
					count++
				}
			}
			messageLines += count
			metaRaw, err := os.ReadFile(filepath.Join(storageRoot, "conversations", binding.Target.ID, "meta.json"))
			if err == nil {
				var meta struct {
					Label string `json:"label"`
				}
				if json.Unmarshal(metaRaw, &meta) == nil && meta.Label != "" {
					labelledRooms++
				}
			}
		}
		_ = convs
		wantMessages := receipt.Surfaces[domain.SurfaceMessages].Counts.Imported
		lineCheck := domain.VerifyCheck{Surface: string(domain.SurfaceMessages), Name: "imported message lines", Status: domain.CheckPass, Expected: wantMessages, Actual: messageLines}
		if messageLines != wantMessages {
			lineCheck.Status = domain.CheckFail
			failed = true
		}
		wantLabels := receipt.Surfaces[domain.SurfaceLabels].Counts.Imported
		labelCheck := domain.VerifyCheck{Surface: string(domain.SurfaceLabels), Name: "labelled rooms", Status: domain.CheckPass, Expected: wantLabels, Actual: labelledRooms}
		if labelledRooms != wantLabels {
			labelCheck.Status = domain.CheckFail
			failed = true
		}
		checks = append(checks, lineCheck, labelCheck)
	}

	var wantCommitted int64
	for _, surface := range domain.AllSurfaces() {
		// Derived surfaces have no committed bindings of their own.
		if surface == domain.SurfaceSecrets || surface == domain.SurfaceMessages || surface == domain.SurfaceLabels {
			continue
		}
		wantCommitted += receipt.Surfaces[surface].Counts.Imported
	}
	countCheck := domain.VerifyCheck{Surface: "migration", Name: "committed count", Status: domain.CheckPass, Expected: wantCommitted, Actual: committed}
	if committed != wantCommitted {
		countCheck.Status = domain.CheckFail
		failed = true
	}
	checks = append([]domain.VerifyCheck{countCheck}, checks...)
	status := domain.VerifyPass
	if receipt.Status == domain.ReceiptPartial {
		status = domain.VerifyPartial
	}
	result := domain.VerifyResult{Status: status, Checks: checks}
	if failed {
		// A failed verification downgrades the receipt to `failed` with the
		// failing checks inside, archiving the prior revision first. This is
		// control-plane bookkeeping, never a repair of target data.
		result.Status = domain.VerifyFail
		archived := receipt
		if err := store.WriteReceiptRevision(archived); err != nil {
			if existingRevision, exists, readErr := store.ReadReceiptRevision(archived.Revision); readErr != nil || !exists || existingRevision.MigrationID != archived.MigrationID || existingRevision.PlanDigest != archived.PlanDigest {
				return domain.VerifyResult{}, migrationWriteError(err)
			}
		}
		previous := append([]int64(nil), receipt.Artifacts.PreviousRevisions...)
		if !containsRevision(previous, receipt.Revision) {
			previous = append(previous, receipt.Revision)
		}
		receipt.Artifacts.PreviousRevisions = previous
		receipt.Revision++
		receipt.Status = domain.ReceiptFailed
		receipt.Verify = result
		if err := store.WriteReceipt(receipt); err != nil {
			return domain.VerifyResult{}, migrationWriteError(err)
		}
	}
	return result, nil
}

func (r *Repository) committedKindCount(kind string) int64 {
	if r.run == nil {
		return 0
	}
	return r.run.committedKinds[kind]
}

func (r *Repository) appendLedger(surface domain.SurfaceID, source domain.SourceRef, target domain.TargetRef, operation, state, digest, code, message string) error {
	entry := domain.LedgerEntry{
		FormatVersion: domain.FormatVersion,
		MigrationID:   r.run.receipt.MigrationID,
		Seq:           r.run.ledger + 1,
		At:            time.Now().UTC(),
		Surface:       string(surface),
		Source:        source,
		Target:        target,
		Operation:     operation,
		State:         state,
		PlanDigest:    r.run.receipt.PlanDigest,
		ObjectDigest:  digest,
		Code:          code,
		Message:       message,
	}
	if err := r.controlStore.AppendLedger(entry); err != nil {
		return migrationWriteError(err)
	}
	r.run.ledger++
	key, _ := source.Key()
	r.run.lastState[key] = state
	return nil
}

// flushSnapshot persists the ID map and receipt together so the pair on disk
// is always a consistent snapshot of one point in the ledger. Objects
// accumulate in memory between flushes; the ledger replay at StartRun owns
// recovery of anything the snapshot has not reached yet.
func (r *Repository) flushSnapshot() error {
	if err := r.writeIDMap(); err != nil {
		return err
	}
	if err := r.writeReceipt(); err != nil {
		return err
	}
	r.run.dirty = 0
	return nil
}

func (r *Repository) writeIDMap() error {
	r.run.idMap.UpdatedAt = time.Now().UTC()
	if err := r.controlStore.WriteIDMap(r.run.idMap); err != nil {
		return migrationWriteError(err)
	}
	return nil
}

func (r *Repository) writeReceipt() error {
	r.run.receipt.UpdatedAt = time.Now().UTC()
	if err := r.controlStore.WriteReceipt(r.run.receipt); err != nil {
		return migrationWriteError(err)
	}
	return nil
}

func mapProjectRootPaths(paths []string, sourceRoot, workspaceChild string) []string {
	sourceWorkspace := filepath.Join(sourceRoot, "workspace")
	out := make([]string, len(paths))
	for i, path := range paths {
		clean := filepath.Clean(path)
		if pathutil.IsWithin(sourceWorkspace, clean) {
			if rel, err := filepath.Rel(sourceWorkspace, clean); err == nil {
				out[i] = filepath.Join(workspaceChild, rel)
				continue
			}
		}
		out[i] = clean
	}
	return out
}

func newMigrationID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}

func containsRevision(revisions []int64, revision int64) bool {
	for _, existing := range revisions {
		if existing == revision {
			return true
		}
	}
	return false
}

func sameSurfaceSlice(a, b []domain.SurfaceID) bool {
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

func clearBytes(value []byte) {
	for i := range value {
		value[i] = 0
	}
}

func targetObjectConflict(id string) error {
	return fmt.Errorf("%w: target project %q already exists with different content", domain.ErrTargetObjectConflict, id)
}

func migrationWriteError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, domain.ErrTargetObjectConflict) || errors.Is(err, domain.ErrStateConflict) || errors.Is(err, domain.ErrReceiptCorrupt) || errors.Is(err, domain.ErrMarkerCorrupt) || errors.Is(err, domain.ErrVerifyFailed) || errors.Is(err, domain.ErrMigrationWriteFailed) {
		return err
	}
	return fmt.Errorf("%w: migration target write failed", domain.ErrMigrationWriteFailed)
}
