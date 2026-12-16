package admin

import (
	"context"
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	appbackup "github.com/jahrulnr/nusashell/application/backup"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoautomation "github.com/jahrulnr/nusashell/infrastructure/repository/automation"
	repobackup "github.com/jahrulnr/nusashell/infrastructure/repository/backup"
	repochannel "github.com/jahrulnr/nusashell/infrastructure/repository/channel"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	repomcpserver "github.com/jahrulnr/nusashell/infrastructure/repository/mcpserver"
	repomemory "github.com/jahrulnr/nusashell/infrastructure/repository/memory"
	repoproject "github.com/jahrulnr/nusashell/infrastructure/repository/project"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

const backupUsage = `usage: ` + CLIName + ` backup <command> [flags]

A live snapshot of this install's storage, for agents and operators.
Both commands take the shared storage lease, so they run while the
server does — each unit is copied consistently (rooms under the store
lock, databases through VACUUM INTO), but data written while the backup
runs may be missing from it. The WebUI's Settings → Backup & restore
page is the primary surface; this command exists for agents.

  preflight [--categories a,b,c]    size a selection; prints JSON
  create [--categories a,b,c] [--out FILE] [--password-stdin]
                                    run the backup and write the archive

Categories: settings chats memory uploads credentials logs.
The default is all six — a full backup. A partial selection exports
the DB-backed parts of settings and memory as domains/*.json documents
instead of copying nusashell.db; only a full backup carries the whole
database. settings holds config.json, providers, agents, projects,
automations, MCP servers, and channel settings; credentials holds
secrets.db, secrets.key, whatsapp.db, and browser profiles.

--password-stdin reads the archive password from one stdin line — it is
never accepted on argv. Without it the archive is a plain .zip; with it
a sealed .nsbak (AES-256-GCM, scrypt key derivation).

create prints one-line progress on stderr and
{"file", "size", "sealed", "skipped"} as JSON on stdout.
`

// Backup is the `nusashell backup` handler — a thin boundary over the
// same application/backup use case the HTTP routes call.
func Backup(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, backupUsage)
		return 2
	}
	op, rest := args[0], args[1:]
	if op == "-h" || op == "--help" || op == "help" {
		fmt.Fprint(stdout, backupUsage)
		return 0
	}
	switch op {
	case "preflight":
		return backupPreflight(rest, stdout, stderr)
	case "create":
		return backupCreate(rest, stdin, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "%s: unknown backup command %q\n", CLIName, op)
		fmt.Fprint(stderr, backupUsage)
		return 2
	}
}

// parseBackupCategories turns the --categories value into the selection;
// empty means all six. An unknown name is a usage error.
func parseBackupCategories(raw string) ([]valueobject.BackupCategory, error) {
	if strings.TrimSpace(raw) == "" {
		return valueobject.AllBackupCategories, nil
	}
	var out []valueobject.BackupCategory
	for name := range strings.SplitSeq(raw, ",") {
		cat, ok := valueobject.ParseBackupCategory(strings.TrimSpace(name))
		if !ok {
			return nil, fmt.Errorf("unknown backup category %q — want one of settings, chats, memory, uploads, credentials, logs", strings.TrimSpace(name))
		}
		out = append(out, cat)
	}
	return out, nil
}

func backupPreflight(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("backup preflight", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, backupUsage) }
	catsRaw := fs.String("categories", "", "comma-separated categories (default: all six)")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return 2
	}
	cats, err := parseBackupCategories(*catsRaw)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %s\n", CLIName, err)
		return 2
	}

	b, err := LoadBoot(false)
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	defer func() { _ = b.Close() }()
	app, db, err := openBackupApp(b)
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	defer db.Close()

	p, err := app.Preflight(context.Background(), cats)
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	raw, err := json.MarshalIndent(backupPreflightJSONOf(p), "", "  ")
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	fmt.Fprintln(stdout, string(raw))
	return 0
}

func backupCreate(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("backup create", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, backupUsage) }
	catsRaw := fs.String("categories", "", "comma-separated categories (default: all six)")
	outPath := fs.String("out", "", "archive destination (default: ./<the file name the backup chose>)")
	pwStdin := fs.Bool("password-stdin", false, "read the archive password from one stdin line")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return 2
	}
	cats, err := parseBackupCategories(*catsRaw)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %s\n", CLIName, err)
		return 2
	}
	var password string
	if *pwStdin {
		// The password travels stdin only — never argv, never a log.
		password, err = readSecretLine(stdin, io.Discard, "")
		if err != nil {
			printErr(stderr, err)
			return 1
		}
	}

	b, err := LoadBoot(false)
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	defer func() { _ = b.Close() }()
	app, db, err := openBackupApp(b)
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	defer db.Close()

	prog, err := app.Start(appbackup.Request{Categories: cats, Password: password})
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	prog = waitBackup(app, prog, stderr)
	switch prog.State {
	case appbackup.StateSucceeded:
	case appbackup.StateFailed:
		fmt.Fprintf(stderr, "%s: backup failed: %s\n", CLIName, prog.Error)
		return 1
	default:
		fmt.Fprintf(stderr, "%s: backup %s\n", CLIName, prog.State)
		return 1
	}

	dl, err := app.Open()
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	path := *outPath
	if path == "" {
		path = "./" + dl.Name
	}
	if code := writeBackupFile(path, dl, stderr); code != 0 {
		return code
	}
	dl.Done()
	raw, _ := json.Marshal(map[string]any{
		"file": path, "size": dl.Size, "sealed": prog.Sealed, "skipped": prog.Skipped,
	})
	fmt.Fprintln(stdout, string(raw))
	return 0
}

// waitBackup polls the job to its end, printing one stderr line whenever
// the progress line changes.
func waitBackup(app *appbackup.App, prog appbackup.Progress, stderr io.Writer) appbackup.Progress {
	last := ""
	for prog.State == appbackup.StateRunning {
		line := fmt.Sprintf("backup: %s %d/%d units, %s done",
			prog.Phase, prog.UnitsDone, prog.UnitsTotal, backupSize(prog.BytesDone))
		if line != last {
			fmt.Fprintln(stderr, line)
			last = line
		}
		time.Sleep(100 * time.Millisecond)
		prog = app.Progress()
	}
	return prog
}

// writeBackupFile copies exactly the archive's bytes to path. Any
// failure releases the download for retry and removes the partial file
// this call created.
func writeBackupFile(path string, dl *appbackup.Download, stderr io.Writer) int {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		printErr(stderr, err)
		dl.Release()
		return 1
	}
	n, copyErr := io.CopyN(f, dl.File, dl.Size)
	closeErr := f.Close()
	if copyErr != nil || closeErr != nil || n != dl.Size {
		_ = os.Remove(path)
		if copyErr == nil {
			copyErr = closeErr
		}
		if copyErr == nil {
			copyErr = fmt.Errorf("short write: %d of %d bytes", n, dl.Size)
		}
		fmt.Fprintf(stderr, "%s: writing %s: %s\n", CLIName, path, copyErr)
		dl.Release()
		return 1
	}
	return 0
}

// openBackupApp composes the same backup source the server wires in
// cmd/nusashell/wire.go — that composition is not importable from this
// package, so the minimum the use case needs is rebuilt here over the
// same opened stores: the app DB's repositories, the conversation
// store's room snapshotter, the secret store, and the browser profile
// root. Threads stays nil: a CLI process owns no workers, so the
// manifest's runningThreads is empty — the server's in-flight turns are
// invisible to it, which the live-snapshot rule already tolerates.
func openBackupApp(b *Boot) (*appbackup.App, *sql.DB, error) {
	dir, err := filepath.Abs(b.cfg.Storage.Dir)
	if err != nil {
		return nil, nil, err
	}
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(dir, "nusashell.db"), migration.Files)
	if err != nil {
		return nil, nil, err
	}
	src := repobackup.NewSource(repobackup.SourceConfig{
		StorageDir: dir, ConfigPath: b.ConfigPath(),
		BrowserDir: backupBrowserDir(b.cfg.Browser.Dir, dir),
		Rooms:      repoconversation.NewConversationRepository(filepath.Join(dir, "conversations")),
		Domains: &repobackup.DomainSources{
			Projects:        repoproject.New(db),
			Automations:     repoautomation.New(db),
			MCPServers:      repomcpserver.New(db, b.secrets),
			ChannelSettings: repochannel.New(db),
			Memories:        repomemory.New(db),
		},
	})
	return appbackup.New(appbackup.Deps{
		Source: src, AppVersion: currentBuildVersion(), Lifetime: ctx,
	}), db, nil
}

// backupBrowserDir mirrors the server's browserProfileDir resolver
// (cmd/nusashell/serve.go): the configured directory when set — a
// leading ~ names the owner's home — else <storage.dir>/browser.
func backupBrowserDir(dir, storageDir string) string {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return filepath.Join(storageDir, "browser")
	}
	if dir == "~" || strings.HasPrefix(dir, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			dir = filepath.Join(home, strings.TrimPrefix(strings.TrimPrefix(dir, "~"), "/"))
		}
	}
	return dir
}

// backupPreflightJSON is the preflight response shape — the same fields
// the HTTP boundary answers, so CLI and API output match.
type backupCategorySizeJSON struct {
	Category string `json:"category"`
	Size     int64  `json:"size"`
	Units    int    `json:"units"`
}

type backupBusyThreadJSON struct {
	ConversationID string `json:"conversationId"`
	Title          string `json:"title"`
	Running        bool   `json:"running"`
	Queued         bool   `json:"queued"`
}

type backupPreflightJSON struct {
	Categories          []backupCategorySizeJSON `json:"categories"`
	Whole               bool                     `json:"whole"`
	IncludesCredentials bool                     `json:"includesCredentials"`
	BusyThreads         []backupBusyThreadJSON   `json:"busyThreads"`
}

func backupPreflightJSONOf(p appbackup.Preflight) backupPreflightJSON {
	out := backupPreflightJSON{
		Whole:               p.Whole,
		IncludesCredentials: p.IncludesCredentials,
		Categories:          make([]backupCategorySizeJSON, 0, len(p.Categories)),
		BusyThreads:         make([]backupBusyThreadJSON, 0, len(p.BusyThreads)),
	}
	for _, c := range p.Categories {
		out.Categories = append(out.Categories, backupCategorySizeJSON{
			Category: string(c.Category), Size: c.Size, Units: c.Units,
		})
	}
	for _, b := range p.BusyThreads {
		out.BusyThreads = append(out.BusyThreads, backupBusyThreadJSON{
			ConversationID: b.ConversationID, Title: b.Title,
			Running: b.Running, Queued: b.Queued,
		})
	}
	return out
}

// backupSize renders a byte count for the progress line.
func backupSize(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GiB", float64(n)/float64(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/float64(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/float64(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}
