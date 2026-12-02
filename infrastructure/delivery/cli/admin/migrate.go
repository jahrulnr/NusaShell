package admin

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	appmigration "github.com/jahrulnr/nusashell/application/migration"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/cli/term"
	domain "github.com/jahrulnr/nusashell/infrastructure/domain/migration"
	"github.com/jahrulnr/nusashell/infrastructure/repository/migration/control"
	"github.com/jahrulnr/nusashell/infrastructure/repository/migration/nusamation"
	"github.com/jahrulnr/nusashell/infrastructure/repository/migration/pathutil"
	migrationtarget "github.com/jahrulnr/nusashell/infrastructure/repository/migration/target"
	"github.com/jahrulnr/nusashell/infrastructure/repository/storagelease"
)

const migrateUsage = `Usage: nusashell migrate <source> --from <dir> --into <storage> [flags]

Sources:
  nusamation        migrate an explicit offline NusaMation snapshot

` + nusamationUsage

const nusamationUsage = `Usage: nusashell migrate nusamation --from <dir> --into <storage> [--dry-run] [--verify] [--only <surface[,surface...]>]

Required exactly once:
  --from <dir>       OS-native absolute path to a stopped, offline snapshot
  --into <storage>   OS-native absolute target storage directory

Modes and selection:
  --dry-run          exclusive read-only preflight; writes no target data
  --verify           read-only receipt/source validation; never repairs
  --only <list>      comma-separated canonical surface IDs; dependencies expand

Selectable surfaces:
  settings, agents, mcp, secrets, projects, workspace, conversations,
  messages, labels, uploads, automations, automation-runs, approval-rules,
  channel-links, channel-history, browser-history, browser-logins,
  browser-recordings, whatsapp-device

secrets requires agents, mcp, browser-logins, or settings. whatsapp-device is
Windows-only and is never selected by default.

Import writes through durable control files (marker, receipt, ID map, ledger)
under the target storage and resumes an interrupted run when the source,
selection, and plan still match. A complete repeat run is an idempotent no-op.
No server or port is probed.
`

type nusamationArgs struct {
	from    string
	into    string
	only    string
	dryRun  bool
	verify  bool
	fromSet bool
	intoSet bool
	onlySet bool
}

// Migrate is the `nusashell migrate` argv boundary.
func Migrate(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		return migrationUsageError(stderr, "migrate requires a source subcommand.")
	}
	switch args[0] {
	case "-h", "--help", "help":
		fmt.Fprint(stdout, migrateUsage)
		return 0
	case "nusamation":
	default:
		return migrationUsageError(stderr, fmt.Sprintf("unknown migration source %q.", args[0]))
	}
	if len(args) == 2 && (args[1] == "-h" || args[1] == "--help" || args[1] == "help") {
		fmt.Fprint(stdout, nusamationUsage)
		return 0
	}
	parsed, err := parseNusamationArgs(args[1:])
	if err != nil {
		return migrationUsageError(stderr, err.Error())
	}
	mode := appmigration.ModeImport
	if parsed.dryRun {
		mode = appmigration.ModeDryRun
	}
	if parsed.verify {
		mode = appmigration.ModeVerify
	}
	return runNusamationCLI(appmigration.Request{
		SourceRoot: parsed.from, TargetRoot: parsed.into, ConfigPath: os.Getenv("CONFIG_PATH"),
		Mode: mode, Only: parsed.only, OnlySet: parsed.onlySet,
	}, stdout, stderr)
}

func parseNusamationArgs(args []string) (nusamationArgs, error) {
	var parsed nusamationArgs
	if len(args) > 0 && (args[0] == "-h" || args[0] == "--help" || args[0] == "help") {
		return parsed, errors.New("help is only valid as the sole nusamation argument")
	}
	for i := 0; i < len(args); i++ {
		token := args[i]
		name, value, hasValue := strings.Cut(token, "=")
		switch name {
		case "--from", "--into", "--only":
			seen := false
			switch name {
			case "--from":
				seen = parsed.fromSet
				parsed.fromSet = true
			case "--into":
				seen = parsed.intoSet
				parsed.intoSet = true
			case "--only":
				seen = parsed.onlySet
				parsed.onlySet = true
			}
			if seen {
				return parsed, fmt.Errorf("%s may occur at most once", name)
			}
			if !hasValue {
				i++
				if i >= len(args) {
					return parsed, fmt.Errorf("%s requires a value", name)
				}
				value = args[i]
			}
			switch name {
			case "--from":
				parsed.from = value
			case "--into":
				parsed.into = value
			case "--only":
				parsed.only = value
			}
		case "--dry-run", "--verify":
			if hasValue {
				return parsed, fmt.Errorf("%s does not take a value", name)
			}
			if name == "--dry-run" {
				if parsed.dryRun {
					return parsed, errors.New("--dry-run may occur at most once")
				}
				parsed.dryRun = true
			} else {
				if parsed.verify {
					return parsed, errors.New("--verify may occur at most once")
				}
				parsed.verify = true
			}
		default:
			return parsed, fmt.Errorf("unexpected argument %q", token)
		}
	}
	if !parsed.fromSet || parsed.from == "" {
		return parsed, errors.New("--from is required exactly once")
	}
	if !parsed.intoSet || parsed.into == "" {
		return parsed, errors.New("--into is required exactly once")
	}
	if !filepath.IsAbs(parsed.from) {
		return parsed, errors.New("--from must be an OS-native absolute path")
	}
	if !filepath.IsAbs(parsed.into) {
		return parsed, errors.New("--into must be an OS-native absolute path")
	}
	if parsed.dryRun && parsed.verify {
		return parsed, errors.New("--dry-run and --verify are mutually exclusive")
	}
	return parsed, nil
}

func runNusamationCLI(request appmigration.Request, stdout, stderr io.Writer) int {
	return runNusamationRequest(request, stdout, stderr)
}

func runNusamationRequest(request appmigration.Request, stdout, stderr io.Writer) int {
	app := appmigration.New(migratorLeaseAcquirer{}, nusamation.NewReader(), migrationtarget.NewRepository(), pathutil.NewAdapter())
	report, err := app.Run(context.Background(), request)
	if err != nil {
		printMigrationError(stderr, err)
		return appmigration.ExitCode(err)
	}
	report.ReceiptPath = filepath.Join(report.Target, control.ReceiptPath)
	var out strings.Builder
	renderMigrationReport(&out, report)
	_, _ = io.WriteString(stdout, out.String())
	return report.ExitCode
}

func renderMigrationReport(out *strings.Builder, report appmigration.Report) {
	fmt.Fprintln(out, "NusaMation migration")
	fmt.Fprintf(out, "Mode: %s\n", report.Mode)
	fmt.Fprintf(out, "Source: %s\n", report.Source)
	fmt.Fprintf(out, "Target: %s\n", report.Target)
	fmt.Fprintf(out, "Source schema: %d\n", report.Schema)
	fmt.Fprintf(out, "Source fingerprint: sha256:%s\n", report.Fingerprint)
	fmt.Fprintf(out, "Selection: %s\n", domain.JoinSurfaces(report.Selection.Requested))
	fmt.Fprintf(out, "Effective: %s\n", domain.JoinSurfaces(report.Selection.Effective))
	fmt.Fprintln(out)
	fmt.Fprintln(out, "Surface          Source  Import  Skip  Unsupported  Failed  Blocked")
	for _, surface := range appmigration.SurfaceOrder() {
		result := report.Surfaces[surface]
		counts := result.Counts
		fmt.Fprintf(out, "%-16s %6d %7d %5d %11d %7d %8d\n", surface, counts.Source, counts.Imported, counts.Skipped, counts.Unsupported, counts.Failed, counts.Blocked)
	}
	for _, surface := range domain.ExcludedSurfaces() {
		result := report.Surfaces[surface]
		counts := result.Counts
		fmt.Fprintf(out, "%-16s %6d %7d %5d %11d %7d %8d\n", surface, counts.Source, counts.Imported, counts.Skipped, counts.Unsupported, counts.Failed, counts.Blocked)
	}
	fmt.Fprintln(out)
	for _, surface := range appmigration.SurfaceOrder() {
		result := report.Surfaces[surface]
		if result.State == domain.SurfaceNotSelected {
			continue
		}
		codes := make([]string, 0, 3)
		for i, issue := range result.Issues {
			if i == 3 {
				break
			}
			codes = append(codes, issue.Code)
		}
		issueText := "-"
		if len(codes) > 0 {
			issueText = strings.Join(codes, ",")
		}
		fmt.Fprintf(out, "%s: %s (imported %d, skipped %d, failed %d) issues: %s\n", surface, result.State, result.Counts.Imported, result.Counts.Skipped, result.Counts.Failed, issueText)
	}
	fmt.Fprintln(out)
	fmt.Fprintf(out, "Result: %s\n", report.Result)
	if report.Mode == appmigration.ModeDryRun {
		fmt.Fprintln(out, "Receipt: not written (dry-run)")
	} else if report.NoOp {
		fmt.Fprintf(out, "Receipt: %s (unchanged; idempotent no-op)\n", report.ReceiptPath)
	} else {
		fmt.Fprintf(out, "Receipt: %s\n", report.ReceiptPath)
	}
	if report.Mode == appmigration.ModeImport && slices.Contains(report.Selection.Effective, domain.SurfaceWhatsAppDevice) && report.Surfaces[domain.SurfaceWhatsAppDevice].Counts.Imported > 0 {
		fmt.Fprintln(out, "Note: the WhatsApp device store was copied. Stop NusaMation before starting NusaShell; if WhatsApp rejects the copied device, re-pair it from the web UI.")
	}
}

func migrationUsageError(stderr io.Writer, message string) int {
	fmt.Fprintf(stderr, "nusashell: MIGRATION_USAGE: %s\n", term.Sanitize(message))
	return 2
}

func printMigrationError(stderr io.Writer, err error) {
	migrationErr := appmigration.FromError(err)
	message := migrationErr.Message
	if !strings.HasPrefix(message, migrationErr.Code+":") {
		message = migrationErr.Code + ": " + message
	}
	fmt.Fprintf(stderr, "nusashell: %s\n", term.Sanitize(message))
}

type migratorLeaseAcquirer struct{}

var _ domain.MigrationLeaseAcquirer = migratorLeaseAcquirer{}

func (migratorLeaseAcquirer) Acquire(ctx context.Context, storageRoot string) (domain.MigrationLease, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("%w: %v", domain.ErrMigrationIncomplete, err)
	}
	lease, err := storagelease.Acquire(storageRoot, storagelease.Exclusive, storagelease.Options{
		Role: storagelease.RoleMigrator, Command: CLIName, Version: currentBuildVersion(),
	})
	if err != nil {
		return nil, mapLeaseError(err)
	}
	return migratorLease{Lease: lease}, nil
}

func mapLeaseError(err error) error {
	if leaseErr, ok := errors.AsType[*storagelease.Error](err); ok {
		switch leaseErr.Code {
		case storagelease.CodeBusy:
			return appmigration.NewError("STORAGE_LEASE_BUSY", leaseErr.Message, 1, err)
		case storagelease.CodeUnsupported:
			return appmigration.NewError("STORAGE_LEASE_UNSUPPORTED", leaseErr.Message, 1, err)
		case storagelease.CodePath:
			return appmigration.NewError("STORAGE_LEASE_PATH", leaseErr.Message, 1, err)
		}
	}
	return fmt.Errorf("%w: %v", domain.ErrLeasePath, err)
}

type migratorLease struct{ *storagelease.Lease }

var _ domain.MigrationLease = migratorLease{}

func (l migratorLease) Identity() domain.StorageIdentity {
	identity := l.Lease.Identity()
	return domain.StorageIdentity{Path: identity.Path, Volume: identity.Volume, File: identity.File}
}

func (l migratorLease) WriteMarker(marker domain.MigrationMarker) error {
	return l.Lease.WriteMarker(storagelease.Marker{
		FormatVersion: marker.FormatVersion,
		MigrationID:   marker.MigrationID,
		Target:        storagelease.Identity{Path: marker.Target.Path, Volume: marker.Target.Volume, File: marker.Target.File},
		StartedAt:     marker.StartedAt,
		Status:        marker.Status,
	})
}

func (l migratorLease) CloseMarker(marker domain.MigrationMarker) error {
	return l.Lease.CloseMarker(storagelease.Marker{
		FormatVersion: marker.FormatVersion,
		MigrationID:   marker.MigrationID,
		Target:        storagelease.Identity{Path: marker.Target.Path, Volume: marker.Target.Volume, File: marker.Target.File},
		StartedAt:     marker.StartedAt,
		Status:        marker.Status,
	})
}
