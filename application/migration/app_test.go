package migration

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	domain "github.com/jahrulnr/nusashell/infrastructure/domain/migration"
)

const (
	testPlanDigest     = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	testDBDigest       = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	testManifestDigest = "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
	testEmptyKeyHMAC   = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
)

type fakeLease struct {
	path     string
	identity domain.StorageIdentity
	closed   bool
}

func (l *fakeLease) Path() string                             { return l.path }
func (l *fakeLease) Identity() domain.StorageIdentity         { return l.identity }
func (l *fakeLease) WriteMarker(domain.MigrationMarker) error { return nil }
func (l *fakeLease) CloseMarker(domain.MigrationMarker) error { return nil }
func (l *fakeLease) Close() error                             { l.closed = true; return nil }

type fakeLeaseAcquirer struct{ lease *fakeLease }

func (a fakeLeaseAcquirer) Acquire(context.Context, string) (domain.MigrationLease, error) {
	return a.lease, nil
}

type fakePaths struct{}

func (fakePaths) Canonical(path string) (string, error) { return filepath.Clean(path), nil }
func (fakePaths) IsRoot(path string) bool               { return path == "/" }
func (fakePaths) PathsEqual(a, b string) bool           { return a == b }
func (fakePaths) PathsOverlap(a, b string) bool {
	return a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}

type fakeSourceReader struct {
	snapshot   domain.SourceSnapshot
	projects   []domain.ProjectRecord
	issues     []domain.Issue
	agents     []domain.AgentRecord
	mcpServers []domain.MCPServerRecord
}

func (r fakeSourceReader) Read(context.Context, string, []domain.SurfaceID) (domain.SourceSnapshot, error) {
	return r.snapshot, nil
}

func (r fakeSourceReader) Projects(context.Context, string) ([]domain.ProjectRecord, []domain.Issue, error) {
	return r.projects, r.issues, nil
}

func (r fakeSourceReader) Agents(context.Context, string) ([]domain.AgentRecord, []domain.Issue, error) {
	return r.agents, nil, nil
}

func (r fakeSourceReader) MCPServers(context.Context, string) ([]domain.MCPServerRecord, []domain.Issue, error) {
	return r.mcpServers, nil, nil
}

func (r fakeSourceReader) Conversations(context.Context, string) ([]domain.ConversationRecord, []domain.Issue, error) {
	return nil, nil, nil
}

func (r fakeSourceReader) ConversationMessages(context.Context, string, domain.SourceRef) ([]domain.MessageRecord, []domain.Issue, error) {
	return nil, nil, nil
}

func (r fakeSourceReader) Uploads(context.Context, string) ([]domain.UploadRecord, []domain.Issue, error) {
	return nil, nil, nil
}

func (r fakeSourceReader) WorkspaceFiles(context.Context, string) ([]domain.WorkspaceRecord, []domain.Issue, error) {
	return nil, nil, nil
}

type fakeTarget struct {
	inspection   domain.TargetInspection
	config       domain.TargetConfig
	verify       domain.VerifyResult
	verifyErr    error
	startErr     error
	importErr    error
	outcome      domain.SurfaceOutcome
	outcomes     map[domain.SurfaceID]domain.SurfaceOutcome
	finishErr    error
	started      bool
	imported     []domain.SurfaceInput
	finished     *domain.RunOutcome
	verifyCalled int
}

func (t *fakeTarget) ResolveConfig(context.Context, string, string, string) (domain.TargetConfig, error) {
	return t.config, nil
}

func (t *fakeTarget) Inspect(context.Context, string, domain.StorageIdentity) (domain.TargetInspection, error) {
	return t.inspection, nil
}

func (t *fakeTarget) PlanWorkspacePaths(context.Context, string, []string) ([]string, error) {
	return nil, nil
}

func (t *fakeTarget) StartRun(context.Context, domain.RunStart) (domain.RunState, error) {
	if t.startErr != nil {
		return domain.RunState{}, t.startErr
	}
	t.started = true
	return domain.RunState{MigrationID: "0123456789abcdef0123456789abcdef"}, nil
}

func (t *fakeTarget) ImportSurface(_ context.Context, input domain.SurfaceInput) (domain.SurfaceOutcome, error) {
	if t.importErr != nil {
		return domain.SurfaceOutcome{}, t.importErr
	}
	t.imported = append(t.imported, input)
	if t.outcomes != nil {
		return t.outcomes[input.Surface], nil
	}
	return t.outcome, nil
}

func (t *fakeTarget) FinishRun(_ context.Context, outcome domain.RunOutcome) error {
	if t.finishErr != nil {
		return t.finishErr
	}
	t.finished = &outcome
	return nil
}

func (t *fakeTarget) VerifyRun(context.Context, string) (domain.VerifyResult, error) {
	t.verifyCalled++
	return t.verify, t.verifyErr
}

func testFingerprint() domain.SourceFingerprint {
	return domain.SourceFingerprint{DBSHA256: testDBDigest, ManifestSHA256: testManifestDigest, SecretKeyHMAC: testEmptyKeyHMAC, SchemaVersion: 14}
}

func testCounts() map[domain.SurfaceID]domain.Counts {
	counts := map[domain.SurfaceID]domain.Counts{}
	for _, surface := range domain.AllSurfaces() {
		counts[surface] = domain.Counts{}
	}
	counts[domain.SurfaceProjects] = domain.Counts{Source: 2}
	counts[domain.SurfaceAgents] = domain.Counts{Source: 4}
	return counts
}

func testSnapshot() domain.SourceSnapshot {
	return domain.SourceSnapshot{
		Root: "/source", SchemaVersion: 14, Fingerprint: testFingerprint(), PlanDigest: testPlanDigest,
		Counts: testCounts(), Issues: map[domain.SurfaceID][]domain.Issue{},
	}
}

func testConfig() domain.TargetConfig {
	return domain.TargetConfig{
		ConfigPath: "/target/config.json", StorageRoot: "/target",
		WorkspaceRoot: "/target/workspace", WorkspaceChild: "/target/workspace/source",
	}
}

func testApp(target *fakeTarget, snapshot domain.SourceSnapshot) (*App, *fakeLease) {
	lease := &fakeLease{path: "/target", identity: domain.StorageIdentity{Path: "/target", Volume: "v", File: "f"}}
	reader := fakeSourceReader{snapshot: snapshot, projects: []domain.ProjectRecord{
		{Source: domain.SourceRef{Kind: "project", IDParts: []string{"p1"}}, Name: "Alpha", RootPaths: []string{"/x/a"}, CreatedAtMs: 1, UpdatedAtMs: 2},
	}}
	return New(fakeLeaseAcquirer{lease}, reader, target, fakePaths{}), lease
}

func importRequest() Request {
	return Request{SourceRoot: "/source", TargetRoot: "/target", Mode: ModeImport}
}

func emptyInspection() domain.TargetInspection {
	return domain.TargetInspection{Empty: true}
}

func TestImportSuccessCompletes(t *testing.T) {
	target := &fakeTarget{inspection: emptyInspection(), config: testConfig(), outcome: domain.SurfaceOutcome{Counts: domain.Counts{Imported: 2}, Issues: []domain.Issue{}, Objects: []domain.ImportedObject{}}}
	app, _ := testApp(target, testSnapshot())
	request := importRequest()
	request.Only = "projects"
	request.OnlySet = true
	report, err := app.Run(context.Background(), request)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if report.ExitCode != 0 || report.Result != "complete" {
		t.Fatalf("report = %q exit %d", report.Result, report.ExitCode)
	}
	if !target.started || target.finished == nil {
		t.Fatal("lifecycle methods not called")
	}
	if len(target.imported) != 1 || target.imported[0].Surface != domain.SurfaceProjects {
		t.Fatalf("imported surfaces = %+v", target.imported)
	}
	if target.finished.Status != domain.ReceiptComplete {
		t.Fatalf("finish status = %q", target.finished.Status)
	}
	if report.Surfaces[domain.SurfaceProjects].Counts.Imported != 2 {
		t.Fatalf("report counts = %+v", report.Surfaces[domain.SurfaceProjects].Counts)
	}
}

func TestWhatsAppDeviceSelectionIsPolicyRefused(t *testing.T) {
	// Every selectable surface except whatsapp-device is implemented, and
	// the device surface is refused at selection time — no run can make it
	// partial because no run can select it.
	target := &fakeTarget{inspection: emptyInspection(), config: testConfig(), outcome: domain.SurfaceOutcome{Counts: domain.Counts{Imported: 2}, Issues: []domain.Issue{}}}
	app, _ := testApp(target, testSnapshot())
	request := importRequest()
	request.Only = "whatsapp-device"
	request.OnlySet = true
	_, err := app.Run(context.Background(), request)
	if err == nil || !strings.Contains(err.Error(), "whatsapp-device") {
		t.Fatalf("err = %v", err)
	}
	if target.started {
		t.Fatalf("a refused selection must never start a run")
	}
}

func testReceipt(status string, counts map[domain.SurfaceID]domain.Counts) *domain.Receipt {
	selection, _ := ResolveSelection("projects", true)
	now := time.Now().UTC()
	surfaces := domain.NewSurfaceResults()
	for _, surface := range domain.AllSurfaces() {
		surfaces[surface] = domain.SurfaceResult{State: domain.SurfaceNotSelected, Counts: counts[surface], Issues: []domain.Issue{}}
	}
	for _, surface := range domain.ExcludedSurfaces() {
		surfaces[surface] = domain.SurfaceResult{State: domain.SurfaceExcluded, Counts: counts[surface], Issues: []domain.Issue{}}
	}
	for _, surface := range selection.Effective {
		surfaces[surface] = domain.SurfaceResult{State: domain.SurfaceComplete, Counts: counts[surface], Issues: []domain.Issue{}}
	}
	verify := domain.VerifyResult{Status: domain.VerifyPass, Checks: []domain.VerifyCheck{}}
	if status == domain.ReceiptInProgress {
		verify = domain.VerifyResult{Status: domain.VerifyNotRun, Checks: []domain.VerifyCheck{}}
	}
	finished := now
	r := &domain.Receipt{
		FormatVersion: domain.FormatVersion, MigrationID: "0123456789abcdef0123456789abcdef", Revision: 1, Status: status,
		Source:     domain.SourceDescriptor{Kind: domain.SourceKind, Root: "/source", SchemaVersion: 14, Fingerprint: testFingerprint()},
		Target:     domain.TargetDescriptor{Identity: domain.StorageIdentity{Path: "/target", Volume: "v", File: "f"}, StorageRoot: "/target", WorkspaceRoot: "/target/workspace", WorkspaceChild: "/target/workspace/source"},
		Selection:  selection,
		PlanDigest: testPlanDigest,
		StartedAt:  now, UpdatedAt: now,
		Surfaces:  surfaces,
		Verify:    verify,
		Artifacts: domain.Artifacts{PreviousRevisions: []int64{}},
		Warnings:  []string{},
	}
	if status != domain.ReceiptInProgress {
		r.FinishedAt = &finished
	}
	return r
}

func TestResumeInProgressReceiptContinues(t *testing.T) {
	counts := testCounts()
	counts[domain.SurfaceProjects] = domain.Counts{Source: 2, Imported: 1}
	receipt := testReceipt(domain.ReceiptInProgress, counts)
	receipt.Surfaces[domain.SurfaceProjects] = domain.SurfaceResult{State: domain.SurfacePending, Counts: counts[domain.SurfaceProjects], Issues: []domain.Issue{}}
	target := &fakeTarget{
		inspection: domain.TargetInspection{
			Receipt: receipt,
			Marker:  &domain.MigrationMarker{FormatVersion: 1, MigrationID: receipt.MigrationID, Target: domain.StorageIdentity{Path: "/target", Volume: "v", File: "f"}, StartedAt: time.Now().UTC(), Status: domain.MarkerStatusInProgress},
		},
		config:  testConfig(),
		outcome: domain.SurfaceOutcome{Counts: domain.Counts{Imported: 2}, Issues: []domain.Issue{}},
	}
	app, _ := testApp(target, testSnapshot())
	request := importRequest()
	request.Only = "projects"
	request.OnlySet = true
	report, err := app.Run(context.Background(), request)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if !target.started {
		t.Fatal("StartRun not called for resume")
	}
	if report.ExitCode != 0 {
		t.Fatalf("exit = %d result %q", report.ExitCode, report.Result)
	}
}

func TestCompleteReceiptIdempotentNoOp(t *testing.T) {
	counts := testCounts()
	counts[domain.SurfaceProjects] = domain.Counts{Source: 2, Imported: 2}
	receipt := testReceipt(domain.ReceiptComplete, counts)
	target := &fakeTarget{
		inspection: domain.TargetInspection{Receipt: receipt},
		config:     testConfig(),
		verify:     domain.VerifyResult{Status: domain.VerifyPass, Checks: []domain.VerifyCheck{}},
	}
	app, _ := testApp(target, testSnapshot())
	request := importRequest()
	request.Only = "projects"
	request.OnlySet = true
	report, err := app.Run(context.Background(), request)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if !report.NoOp || report.Result != "idempotent no-op" || report.ExitCode != 0 {
		t.Fatalf("report = %+v", report)
	}
	if target.started {
		t.Fatal("StartRun must not be called for a no-op")
	}
	if target.verifyCalled != 1 {
		t.Fatalf("verify calls = %d", target.verifyCalled)
	}
}

func TestCompleteReceiptVerifyMismatchFails(t *testing.T) {
	counts := testCounts()
	counts[domain.SurfaceProjects] = domain.Counts{Source: 2, Imported: 2}
	receipt := testReceipt(domain.ReceiptComplete, counts)
	target := &fakeTarget{
		inspection: domain.TargetInspection{Receipt: receipt},
		config:     testConfig(),
		verify:     domain.VerifyResult{Status: domain.VerifyFail, Checks: []domain.VerifyCheck{{Status: domain.CheckFail}}},
	}
	app, _ := testApp(target, testSnapshot())
	request := importRequest()
	request.Only = "projects"
	request.OnlySet = true
	_, err := app.Run(context.Background(), request)
	if !errors.Is(err, domain.ErrVerifyFailed) {
		t.Fatalf("err = %v, want VERIFY_FAILED", err)
	}
	if ExitCode(err) != 1 {
		t.Fatalf("exit = %d", ExitCode(err))
	}
}

func TestVerifyModeMismatchFails(t *testing.T) {
	counts := testCounts()
	counts[domain.SurfaceProjects] = domain.Counts{Source: 2, Imported: 2}
	receipt := testReceipt(domain.ReceiptComplete, counts)
	target := &fakeTarget{
		inspection: domain.TargetInspection{Receipt: receipt},
		config:     testConfig(),
		verify:     domain.VerifyResult{Status: domain.VerifyFail, Checks: []domain.VerifyCheck{}},
	}
	app, _ := testApp(target, testSnapshot())
	request := importRequest()
	request.Mode = ModeVerify
	request.Only = "projects"
	request.OnlySet = true
	_, err := app.Run(context.Background(), request)
	if !errors.Is(err, domain.ErrVerifyFailed) {
		t.Fatalf("err = %v, want VERIFY_FAILED", err)
	}
}

func TestVerifyModePassReportsVerified(t *testing.T) {
	counts := testCounts()
	counts[domain.SurfaceProjects] = domain.Counts{Source: 2, Imported: 2}
	receipt := testReceipt(domain.ReceiptComplete, counts)
	target := &fakeTarget{
		inspection: domain.TargetInspection{Receipt: receipt},
		config:     testConfig(),
		verify:     domain.VerifyResult{Status: domain.VerifyPass, Checks: []domain.VerifyCheck{{Surface: "projects", Name: "object digest", Status: domain.CheckPass}}},
	}
	app, _ := testApp(target, testSnapshot())
	request := importRequest()
	request.Mode = ModeVerify
	request.Only = "projects"
	request.OnlySet = true
	report, err := app.Run(context.Background(), request)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if report.Result != "verified complete" || report.ExitCode != 0 {
		t.Fatalf("report = %q exit %d", report.Result, report.ExitCode)
	}
	if len(report.Verify.Checks) != 5 {
		t.Fatalf("checks = %d, want 4 admission + 1 object", len(report.Verify.Checks))
	}
}

func TestSecretsSurfaceDerivesFromOwnerOutcomes(t *testing.T) {
	snapshot := testSnapshot()
	counts := testCounts()
	counts[domain.SurfaceSecrets] = domain.Counts{Source: 3}
	counts[domain.SurfaceAgents] = domain.Counts{Source: 1}
	counts[domain.SurfaceMCP] = domain.Counts{Source: 1}
	snapshot.Counts = counts
	target := &fakeTarget{inspection: emptyInspection(), config: testConfig()}
	// Agents write 2 secret values, MCP writes 1: the derived secrets surface
	// must report imported 3 against the snapshot source count 3.
	target.outcomes = map[domain.SurfaceID]domain.SurfaceOutcome{
		domain.SurfaceAgents: {Counts: domain.Counts{Imported: 1}, Issues: []domain.Issue{}, Secrets: 2},
		domain.SurfaceMCP:    {Counts: domain.Counts{Imported: 1}, Issues: []domain.Issue{}, Secrets: 1},
	}
	app, _ := testApp(target, snapshot)
	request := importRequest()
	request.Only = "agents,mcp"
	request.OnlySet = true
	report, err := app.Run(context.Background(), request)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	secrets := report.Surfaces[domain.SurfaceSecrets]
	if secrets.Counts.Source != 3 || secrets.Counts.Imported != 3 {
		t.Fatalf("secrets counts = %+v", secrets.Counts)
	}
	if secrets.State != domain.SurfaceComplete {
		t.Fatalf("secrets state = %q", secrets.State)
	}
	if report.ExitCode != 0 {
		t.Fatalf("exit = %d result %q", report.ExitCode, report.Result)
	}
	// Fewer secrets written than the snapshot count: derived partial.
	target2 := &fakeTarget{inspection: emptyInspection(), config: testConfig(), outcomes: map[domain.SurfaceID]domain.SurfaceOutcome{
		domain.SurfaceAgents: {Counts: domain.Counts{Imported: 1}, Issues: []domain.Issue{}, Secrets: 1},
		domain.SurfaceMCP:    {Counts: domain.Counts{Imported: 1}, Issues: []domain.Issue{}, Secrets: 1},
	}}
	app2, _ := testApp(target2, snapshot)
	report2, err := app2.Run(context.Background(), request)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if report2.Surfaces[domain.SurfaceSecrets].State != domain.SurfacePartial || report2.ExitCode != 3 {
		t.Fatalf("derived partial = %+v exit %d", report2.Surfaces[domain.SurfaceSecrets], report2.ExitCode)
	}
}

func TestOnlyAgentsExpandsToSecretsClosure(t *testing.T) {
	selection, err := ResolveSelection("agents", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(selection.Effective) != 2 || selection.Effective[0] != domain.SurfaceAgents || selection.Effective[1] != domain.SurfaceSecrets {
		t.Fatalf("effective = %v", selection.Effective)
	}
}

func (f fakeSourceReader) Settings(ctx context.Context, root string) ([]domain.SettingRecord, []domain.Issue, error) {
	return nil, nil, nil
}
func (f fakeSourceReader) Automations(ctx context.Context, root string) ([]domain.AutomationRecord, []domain.Issue, error) {
	return nil, nil, nil
}
func (f fakeSourceReader) AutomationRuns(ctx context.Context, root string) ([]domain.AutomationRunRecord, []domain.Issue, error) {
	return nil, nil, nil
}
func (f fakeSourceReader) ApprovalRules(ctx context.Context, root string) ([]domain.ApprovalRuleRecord, []domain.Issue, error) {
	return nil, nil, nil
}
func (f fakeSourceReader) ChannelLinks(ctx context.Context, root string) ([]domain.ChannelLinkRecord, []domain.Issue, error) {
	return nil, nil, nil
}
func (f fakeSourceReader) ChatHistory(ctx context.Context, root string) ([]domain.ChannelHistoryRecord, []domain.Issue, error) {
	return nil, nil, nil
}

func (f fakeSourceReader) BrowserHistory(ctx context.Context, root string) ([]domain.BrowserHistoryRecord, []domain.Issue, error) {
	return nil, nil, nil
}
func (f fakeSourceReader) BrowserLogins(ctx context.Context, root string) ([]domain.BrowserLoginRecord, []domain.Issue, error) {
	return nil, nil, nil
}
func (f fakeSourceReader) BrowserRecordings(ctx context.Context, root string) ([]domain.BrowserRecordingRecord, []domain.Issue, error) {
	return nil, nil, nil
}
func (f fakeSourceReader) WhatsAppDevice(ctx context.Context, root string) ([]domain.WhatsAppDeviceRecord, []domain.Issue, error) {
	return nil, nil, nil
}
