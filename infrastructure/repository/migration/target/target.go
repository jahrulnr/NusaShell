// Package target implements read-only admission for a NusaShell migration
// target. It resolves config, inspects control files, and plans confined paths;
// it never creates or changes target data.
package target

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/config"
	domain "github.com/jahrulnr/nusashell/infrastructure/domain/migration"
	repoagent "github.com/jahrulnr/nusashell/infrastructure/repository/agent"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	repomcpserver "github.com/jahrulnr/nusashell/infrastructure/repository/mcpserver"
	"github.com/jahrulnr/nusashell/infrastructure/repository/migration/control"
	"github.com/jahrulnr/nusashell/infrastructure/repository/migration/pathutil"
	repoproject "github.com/jahrulnr/nusashell/infrastructure/repository/project"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
	"github.com/jahrulnr/nusashell/infrastructure/repository/storagelease"
	repoupload "github.com/jahrulnr/nusashell/infrastructure/repository/upload"
)

const maxControlFileBytes = 16 << 20

type ResolvedConfig = domain.TargetConfig

type Inspection = domain.TargetInspection

type Repository struct {
	controlStore  *control.Store
	db            *sql.DB
	projects      *repoproject.Repository
	agents        *repoagent.Repository
	mcpservers    *repomcpserver.Repository
	conversations *repoconversation.ConversationRepository
	uploads       *repoupload.Store
	secrets       *reposecret.Store
	run           *activeRun
}

func NewRepository() *Repository { return &Repository{} }

var _ domain.MigrationTargetRepository = (*Repository)(nil)

func (*Repository) PlanWorkspacePaths(ctx context.Context, workspaceChild string, relativePaths []string) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("%w: %v", domain.ErrMigrationIncomplete, err)
	}
	return PlanWorkspacePaths(workspaceChild, relativePaths, nil)
}

func (*Repository) ResolveConfig(ctx context.Context, storageRoot, configPath, sourceName string) (ResolvedConfig, error) {
	if err := ctx.Err(); err != nil {
		return ResolvedConfig{}, fmt.Errorf("%w: %v", domain.ErrMigrationIncomplete, err)
	}
	if err := pathutil.SafeComponent(sourceName); err != nil {
		return ResolvedConfig{}, fail("WORKSPACE_NAME_INVALID", "source directory name is not a safe target workspace component; rename the offline snapshot and retry. No target data was changed.")
	}
	if configPath == "" {
		dir, err := os.UserConfigDir()
		if err != nil {
			return ResolvedConfig{}, fail("TARGET_CONFIG_INVALID", "target config path cannot be resolved; set CONFIG_PATH to an explicit isolated config. No target data was changed.")
		}
		configPath = filepath.Join(dir, "nusashell", "config.json")
	}
	absoluteConfig, err := filepath.Abs(configPath)
	if err != nil {
		return ResolvedConfig{}, fail("TARGET_CONFIG_INVALID", "target config path cannot be made absolute. No target data was changed.")
	}
	cfg := config.NewConfig()
	exists := false
	raw, err := os.ReadFile(absoluteConfig)
	if err == nil {
		exists = true
		cfg, err = config.Validate(raw)
		if err != nil {
			return ResolvedConfig{}, fail("TARGET_CONFIG_INVALID", "target config is malformed or contains invalid values; repair the config and retry. No target data was changed.")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return ResolvedConfig{}, fail("TARGET_CONFIG_INVALID", "target config cannot be read; check CONFIG_PATH and retry. No target data was changed.")
	}
	configuredStorage := cfg.Storage.Dir
	if configuredStorage == "" {
		return ResolvedConfig{}, fail("TARGET_CONFIG_INVALID", "target config has no storage.dir. No target data was changed.")
	}
	if exists {
		canonicalStorage, err := pathutil.Canonical(configuredStorage)
		if err != nil || pathutil.IsRoot(canonicalStorage) {
			return ResolvedConfig{}, fail("TARGET_CONFIG_INVALID", "target config storage.dir cannot be canonicalized safely. No target data was changed.")
		}
		if !pathutil.PathsEqual(canonicalStorage, storageRoot) {
			return ResolvedConfig{}, fail("TARGET_CONFIG_INVALID", "config storage.dir does not match --into; use the same canonical storage directory. No target data was changed.")
		}
	}
	workspaceRoot, err := cfg.Boss.WorkspaceDir()
	if err != nil {
		return ResolvedConfig{}, fail("TARGET_CONFIG_INVALID", "target boss.workspace cannot be resolved. No target data was changed.")
	}
	workspaceRoot, err = pathutil.Canonical(workspaceRoot)
	if err != nil || pathutil.IsRoot(workspaceRoot) {
		return ResolvedConfig{}, fail("TARGET_CONFIG_INVALID", "target boss.workspace cannot be canonicalized safely. No target data was changed.")
	}
	workspaceChild := filepath.Join(workspaceRoot, sourceName)
	childExists := false
	if info, err := os.Lstat(workspaceChild); err == nil {
		childExists = true
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return ResolvedConfig{}, fail("TARGET_CONFIG_INVALID", "source-named workspace child is not a real directory; choose a safe destination. No target data was changed.")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return ResolvedConfig{}, fail("TARGET_CONFIG_INVALID", "source-named workspace child cannot be inspected. No target data was changed.")
	}
	return ResolvedConfig{
		ConfigPath: absoluteConfig, ConfigExists: exists, StorageRoot: storageRoot,
		WorkspaceRoot: workspaceRoot, WorkspaceChild: workspaceChild,
		WorkspaceChildExists: childExists,
	}, nil
}

func (*Repository) Inspect(ctx context.Context, storageRoot string, identity domain.StorageIdentity) (Inspection, error) {
	if err := ctx.Err(); err != nil {
		return Inspection{}, fmt.Errorf("%w: %v", domain.ErrMigrationIncomplete, err)
	}
	inspection := Inspection{Empty: true}
	rootInfo, err := os.Lstat(storageRoot)
	if errors.Is(err, os.ErrNotExist) {
		return inspection, nil
	}
	if err != nil || rootInfo.Mode()&os.ModeSymlink != 0 || !rootInfo.IsDir() {
		return Inspection{}, fail("TARGET_CONFIG_INVALID", "target root must be a real directory. No target data was changed.")
	}
	root, err := os.OpenRoot(storageRoot)
	if err != nil {
		return Inspection{}, fail("TARGET_CONFIG_INVALID", "target root cannot be opened read-only. No target data was changed.")
	}
	defer root.Close()
	if err := validateControlParents(root); err != nil {
		return Inspection{}, err
	}
	entries, err := readRootDir(root, ".")
	if err != nil {
		return Inspection{}, fail("TARGET_CONFIG_INVALID", "target contents cannot be inspected safely. No target data was changed.")
	}
	inspection.Empty = len(entries) == 0
	inspection.OtherContent = hasNonControlContent(root)

	marker, err := readMarker(root)
	if err != nil {
		return Inspection{}, err
	}
	inspection.Marker = marker
	if marker != nil && !sameIdentity(marker.Target.Path, marker.Target.Volume, marker.Target.File, identity) {
		return Inspection{}, fail("MIGRATION_STATE_CONFLICT", "migration marker target identity does not match this storage lease. No target data was changed.")
	}

	receiptRaw, exists, err := readRegularFile(root, control.ReceiptPath, maxControlFileBytes)
	if err != nil {
		return Inspection{}, err
	}
	if !exists {
		return inspection, nil
	}
	receiptDTO, err := control.UnmarshalReceipt(receiptRaw)
	if err != nil {
		return Inspection{}, err
	}
	receipt := control.DomainReceipt(receiptDTO)
	if err := receipt.Validate(); err != nil {
		return Inspection{}, err
	}
	if !sameIdentity(receipt.Target.Identity.Path, receipt.Target.Identity.Volume, receipt.Target.Identity.File, identity) {
		return Inspection{}, fail("MIGRATION_RECEIPT_CORRUPT", "receipt target identity does not match this storage lease. No target data was changed.")
	}
	inspection.Receipt = &receipt

	idMapRaw, exists, err := readRegularFile(root, control.IDMapPath, maxControlFileBytes)
	if err != nil {
		return Inspection{}, err
	}
	if !exists {
		return Inspection{}, fail("MIGRATION_STATE_CONFLICT", "receipt exists without its ID map. No target data was changed.")
	}
	idMapDTO, err := control.UnmarshalIDMap(idMapRaw)
	if err != nil {
		return Inspection{}, err
	}
	idMap := control.DomainIDMap(idMapDTO)
	if idMap.MigrationID != receipt.MigrationID || idMap.PlanDigest != receipt.PlanDigest {
		return Inspection{}, fail("MIGRATION_STATE_CONFLICT", "receipt and ID map headers disagree. No target data was changed.")
	}
	inspection.IDMap = &idMap

	ledgerDTO, err := readLedger(root, control.LedgerPath, receiptDTO)
	if err != nil {
		return Inspection{}, err
	}
	ledger := control.DomainLedger(ledgerDTO)
	inspection.Ledger = ledger
	if err := domain.ValidateBundle(receipt, idMap, ledger); err != nil {
		return Inspection{}, err
	}
	if marker != nil && marker.MigrationID != receipt.MigrationID {
		return Inspection{}, fail("MIGRATION_STATE_CONFLICT", "migration marker and receipt identify different migrations. No target data was changed.")
	}
	if receipt.ImportedTotal() == 0 && inspection.OtherContent {
		return Inspection{}, fail("MIGRATION_STATE_CONFLICT", "zero-object receipt has unexplained non-control target content. No target data was changed.")
	}
	return inspection, nil
}

func sameIdentity(_ string, volume, file string, identity domain.StorageIdentity) bool {
	return volume == identity.Volume && file == identity.File
}

func validateControlParents(root *os.Root) error {
	for _, component := range []struct {
		name string
		code string
	}{
		{"migrations", "MIGRATION_MARKER_CORRUPT"},
		{"migrations/nusamation", "MIGRATION_RECEIPT_CORRUPT"},
	} {
		info, err := root.Lstat(component.name)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return fail(component.code, "migration control directory must be a real directory beneath the leased target. No target data was changed.")
		}
	}
	return nil
}

func readMarker(root *os.Root) (*domain.MigrationMarker, error) {
	const relative = "migrations/in-progress.json"
	info, err := root.Lstat(relative)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, fail("MIGRATION_MARKER_CORRUPT", "migration marker must be a regular file beneath the leased target; do not edit or remove it. No target data was changed.")
	}
	file, err := root.Open(relative)
	if err != nil {
		return nil, fail("MIGRATION_MARKER_CORRUPT", "migration marker cannot be opened read-only; do not edit or remove it. No target data was changed.")
	}
	defer file.Close()
	openedInfo, err := file.Stat()
	if err != nil || !os.SameFile(info, openedInfo) {
		return nil, fail("MIGRATION_MARKER_CORRUPT", "migration marker identity changed while opening; do not edit or remove it. No target data was changed.")
	}
	raw, err := io.ReadAll(io.LimitReader(file, (1<<20)+1))
	if err != nil || len(raw) > 1<<20 {
		return nil, fail("MIGRATION_MARKER_CORRUPT", "migration marker cannot be read safely; do not edit or remove it. No target data was changed.")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var marker storagelease.Marker
	if err := dec.Decode(&marker); err != nil {
		return nil, fail("MIGRATION_MARKER_CORRUPT", "migration marker cannot be parsed/validated; do not edit or remove it. No target data was changed.")
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, fail("MIGRATION_MARKER_CORRUPT", "migration marker cannot be parsed/validated; do not edit or remove it. No target data was changed.")
	}
	if err := marker.Validate(); err != nil {
		return nil, fail("MIGRATION_MARKER_CORRUPT", "migration marker cannot be parsed/validated; do not edit or remove it. No target data was changed.")
	}
	mapped := domain.MigrationMarker{
		FormatVersion: marker.FormatVersion, MigrationID: marker.MigrationID,
		Target:    domain.StorageIdentity{Path: marker.Target.Path, Volume: marker.Target.Volume, File: marker.Target.File},
		StartedAt: marker.StartedAt, Status: marker.Status,
	}
	if err := mapped.Validate(); err != nil {
		return nil, err
	}
	return &mapped, nil
}

func readRootDir(root *os.Root, name string) ([]os.DirEntry, error) {
	directory, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer directory.Close()
	return directory.ReadDir(-1)
}

func hasNonControlContent(root *os.Root) bool {
	nonControl := false
	_ = fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			nonControl = true
			return nil
		}
		if name == "." {
			return nil
		}
		if entry.IsDir() {
			switch name {
			case "migrations", "migrations/nusamation", "migrations/nusamation/revisions":
				return nil
			default:
				nonControl = true
				return fs.SkipDir
			}
		}
		if !entry.Type().IsRegular() {
			nonControl = true
			return nil
		}
		switch name {
		case "migrations/in-progress.json", control.ReceiptPath, control.IDMapPath, control.LedgerPath:
			return nil
		}
		if strings.HasPrefix(name, "migrations/nusamation/revisions/") && validRevisionName(name) {
			return nil
		}
		nonControl = true
		return nil
	})
	return nonControl
}

func validRevisionName(name string) bool {
	base := strings.TrimPrefix(name, "migrations/nusamation/revisions/")
	if base == name || strings.Contains(base, "/") || !strings.HasSuffix(base, ".receipt.json") {
		return false
	}
	digits := strings.TrimSuffix(base, ".receipt.json")
	if digits == "" || digits[0] == '0' {
		return false
	}
	for _, r := range digits {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func readRegularFile(root *os.Root, relative string, limit int64) ([]byte, bool, error) {
	info, err := root.Lstat(relative)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fail("MIGRATION_RECEIPT_CORRUPT", "migration control file cannot be inspected. No target data was changed.")
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, false, fail("MIGRATION_RECEIPT_CORRUPT", "migration control file is not a regular file. No target data was changed.")
	}
	file, err := root.Open(relative)
	if err != nil {
		return nil, false, fail("MIGRATION_RECEIPT_CORRUPT", "migration control file cannot be opened read-only. No target data was changed.")
	}
	defer file.Close()
	openedInfo, err := file.Stat()
	if err != nil || !os.SameFile(info, openedInfo) {
		return nil, false, fail("MIGRATION_RECEIPT_CORRUPT", "migration control file identity changed while opening. No target data was changed.")
	}
	raw, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, false, fail("MIGRATION_RECEIPT_CORRUPT", "migration control file cannot be read. No target data was changed.")
	}
	if int64(len(raw)) > limit {
		return nil, false, fail("MIGRATION_RECEIPT_CORRUPT", "migration control file exceeds the safety limit. No target data was changed.")
	}
	return raw, true, nil
}

func readLedger(root *os.Root, relative string, receipt control.Receipt) ([]control.LedgerEntry, error) {
	info, err := root.Lstat(relative)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fail("MIGRATION_STATE_CONFLICT", "receipt exists without its ledger. No target data was changed.")
	}
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, fail("MIGRATION_STATE_CONFLICT", "migration ledger is not a safe regular file. No target data was changed.")
	}
	if info.Size() > 64<<20 {
		return nil, fail("MIGRATION_STATE_CONFLICT", "migration ledger exceeds the safety limit. No target data was changed.")
	}
	file, err := root.Open(relative)
	if err != nil {
		return nil, fail("MIGRATION_STATE_CONFLICT", "migration ledger cannot be opened read-only. No target data was changed.")
	}
	defer file.Close()
	openedInfo, err := file.Stat()
	if err != nil || !os.SameFile(info, openedInfo) {
		return nil, fail("MIGRATION_STATE_CONFLICT", "migration ledger identity changed while opening. No target data was changed.")
	}
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64<<10), maxControlFileBytes)
	entries := []control.LedgerEntry{}
	for line := 1; scanner.Scan(); line++ {
		raw := bytes.TrimSuffix(scanner.Bytes(), []byte{'\r'})
		entry, err := control.UnmarshalLedgerEntry(raw)
		if err != nil {
			return nil, err
		}
		if entry.Seq != int64(line) || entry.MigrationID != receipt.MigrationID || entry.PlanDigest != receipt.PlanDigest {
			return nil, fail("MIGRATION_STATE_CONFLICT", "migration ledger sequence or headers disagree with the receipt. No target data was changed.")
		}
		entries = append(entries, entry)
	}
	if err := scanner.Err(); err != nil {
		return nil, fail("MIGRATION_STATE_CONFLICT", "migration ledger cannot be read safely. No target data was changed.")
	}
	return entries, nil
}

type PathComparator = func(a, b string) int

// PlanWorkspacePaths confines every relative source path beneath the
// source-named workspace child, then proves there are no target-fold clashes.
func PlanWorkspacePaths(workspaceChild string, relativePaths []string, compare PathComparator) ([]string, error) {
	if compare == nil {
		compare = pathutil.CompareTargetPaths
	}
	paths := make([]string, 0, len(relativePaths))
	for _, relative := range relativePaths {
		joined, err := pathutil.SafeJoin(workspaceChild, relative)
		if err != nil {
			return nil, fail("SOURCE_PATH_ESCAPE", "a planned workspace path escapes the source-named target child. No target data was changed.")
		}
		paths = append(paths, joined)
	}
	if err := CheckCaseCollisions(paths, compare); err != nil {
		return nil, err
	}
	return paths, nil
}

func CheckCaseCollisions(paths []string, compare PathComparator) error {
	if compare == nil {
		compare = pathutil.CompareTargetPaths
	}
	ordered := append([]string(nil), paths...)
	sort.Slice(ordered, func(i, j int) bool { return compare(ordered[i], ordered[j]) < 0 })
	for i := 1; i < len(ordered); i++ {
		if compare(ordered[i-1], ordered[i]) == 0 {
			return fail("PATH_CASE_COLLISION", fmt.Sprintf("planned target paths %q and %q collide after target case-fold; rename one source path and retry. No target data was changed.", ordered[i-1], ordered[i]))
		}
	}
	return nil
}
