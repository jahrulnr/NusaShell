package admin

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	appmigration "github.com/jahrulnr/nusashell/application/migration"
	"github.com/jahrulnr/nusashell/infrastructure/config"
)

// nusaMationCandidate is the first NusaMation data directory holding a
// database file, in detection order: the app's own env var, then its
// documented default. No candidate is not an error — most installs have
// nothing to migrate.
func nusaMationCandidate() string {
	for _, dir := range []string{os.Getenv("NUSAMATION_DATA_DIR"), filepath.Join(userHome(), ".nusamation")} {
		if dir == "" {
			continue
		}
		if info, err := os.Stat(filepath.Join(dir, "nusamation.db")); err == nil && info.Mode().IsRegular() {
			return dir
		}
	}
	return ""
}

func userHome() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return home
}

// migrationStorageTarget resolves the install's absolute storage dir with
// the same rule serviceWorkingDir applies: a relative storage.dir is
// interpreted against the user home.
func migrationStorageTarget(configPath string) (string, error) {
	raw, err := os.ReadFile(configPath)
	if err != nil {
		return "", err
	}
	cfg, err := config.Validate(raw)
	if err != nil {
		return "", err
	}
	dir := cfg.Storage.Dir
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(userHome(), dir)
	}
	return filepath.Clean(dir), nil
}

// storagePristine reports whether nothing has ever written to the storage
// dir: missing or empty, and no migration control bundle. Any content —
// user data or a prior migration — silences the offer.
func storagePristine(storage string) bool {
	if _, err := os.Stat(filepath.Join(storage, "migrations")); err == nil {
		return false
	}
	entries, err := os.ReadDir(storage)
	if err != nil {
		return true
	}
	return len(entries) == 0
}

// humanSize walks the database file and the workspace/uploads trees —
// bounded, never opening the database — and formats one decimal MB/GB.
func humanSize(dir string) string {
	var total int64
	if info, err := os.Stat(filepath.Join(dir, "nusamation.db")); err == nil {
		total += info.Size()
	}
	for _, sub := range []string{"workspace", "uploads"} {
		root := filepath.Join(dir, sub)
		_ = filepath.Walk(root, func(_ string, info os.FileInfo, err error) error {
			if err == nil && info != nil && info.Mode().IsRegular() {
				total += info.Size()
			}
			return nil
		})
	}
	const (
		mb = 1024 * 1024
		gb = 1024 * mb
	)
	if total >= gb {
		return fmt.Sprintf("%.1f GB", float64(total)/float64(gb))
	}
	return fmt.Sprintf("%.1f MB", float64(total)/float64(mb))
}

func migrationFallbackLine(source, storage string) string {
	return fmt.Sprintf("           %s migrate nusamation --from '%s' --into '%s'\n", CLIName, source, storage)
}

// offerNusaMationMigration implements the install-time migration offer. It
// is silent unless a candidate exists in a pristine target; its return is
// informational — a refused or failed migration never fails the install.
func offerNusaMationMigration(in io.Reader, interactive bool, stdout, stderr io.Writer, configPath string) int {
	source := nusaMationCandidate()
	if source == "" {
		return 0
	}
	storage, err := migrationStorageTarget(configPath)
	if err != nil {
		return 0
	}
	if !storagePristine(storage) {
		return 0
	}
	// A live WAL means NusaMation may be running: importing now would copy
	// a half-checkpointed database. Point at the CLI and stop.
	if _, err := os.Stat(filepath.Join(source, "nusamation.db-wal")); err == nil {
		fmt.Fprintf(stderr, "%s: NusaMation data found at %s, but its database has live WAL state (NusaMation may be running).\n           Stop NusaMation first, then run:\n%s", CLIName, source, migrationFallbackLine(source, storage))
		return 0
	}
	if _, err := os.Stat(filepath.Join(source, "nusamation.db-shm")); err == nil {
		fmt.Fprintf(stderr, "%s: NusaMation data found at %s, but its database has live WAL state (NusaMation may be running).\n           Stop NusaMation first, then run:\n%s", CLIName, source, migrationFallbackLine(source, storage))
		return 0
	}
	if !interactive {
		fmt.Fprintf(stderr, "%s: NusaMation data found at %s; migrate it with:\n%s", CLIName, source, migrationFallbackLine(source, storage))
		return 0
	}
	// One buffered reader for the whole exchange: a fresh wrapper per line
	// would discard anything the first read already consumed.
	if in == nil {
		in = strings.NewReader("")
	}
	buffered := bufio.NewReader(in)
	fmt.Fprintf(stdout, "NusaMation data found at %s (%s).\nMigrate it into %s now? [Y/n] ", source, humanSize(source), storage)
	answer := readOfferAnswer(buffered)
	if !offerAnswerValid(answer) {
		fmt.Fprintf(stdout, "Migrate it into %s now? [Y/n] ", storage)
		answer = readOfferAnswer(buffered)
	}
	if answer != "" && answer != "y" && answer != "yes" {
		fmt.Fprintf(stdout, "migration skipped\n%s", migrationFallbackLine(source, storage))
		return 0
	}
	code := runNusamationRequest(appmigration.Request{
		SourceRoot: source, TargetRoot: storage, ConfigPath: configPath, Mode: appmigration.ModeImport,
	}, stdout, stderr)
	if code != 0 {
		fmt.Fprintf(stderr, "%s: migration did not complete; retry with:\n%s", CLIName, migrationFallbackLine(source, storage))
	}
	return 0
}

func offerAnswerValid(answer string) bool {
	switch answer {
	case "", "y", "yes", "n", "no":
		return true
	}
	return false
}

func readOfferAnswer(reader *bufio.Reader) string {
	line, err := reader.ReadString('\n')
	if err != nil && line == "" {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(line))
}
