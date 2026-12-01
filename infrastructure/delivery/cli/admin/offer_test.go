package admin

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/repository/migration/nusamation/nusamationtest"
)

func offerSandbox(t *testing.T) (home, storage, configPath string) {
	t.Helper()
	base, err := os.MkdirTemp("/var/tmp", "offer-test-")
	if err != nil {
		t.Skipf("certified /var/tmp is unavailable: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	home = filepath.Join(base, "home")
	storage = filepath.Join(base, "storage")
	configPath = filepath.Join(base, "config.json")
	for _, dir := range []string{home, storage} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cfg := config.NewConfig()
	cfg.Storage.Dir = storage
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("NUSAMATION_DATA_DIR", "")
	return home, storage, configPath
}

func writeCandidate(t *testing.T, dir string) {
	t.Helper()
	if err := nusamationtest.Write(dir, nil); err != nil {
		t.Fatal(err)
	}
}

func runOffer(in string, interactive bool, configPath string) (int, string, string) {
	var out, errs strings.Builder
	var reader *strings.Reader
	reader = strings.NewReader(in)
	code := offerNusaMationMigration(reader, interactive, &out, &errs, configPath)
	return code, out.String(), errs.String()
}

func TestOfferSilentWithoutCandidate(t *testing.T) {
	_, _, configPath := offerSandbox(t)
	code, out, errs := runOffer("", false, configPath)
	if code != 0 || out != "" || errs != "" {
		t.Fatalf("code=%d out=%q errs=%q", code, out, errs)
	}
}

func TestOfferDetectsCandidateViaEnv(t *testing.T) {
	base, _, configPath := offerSandbox(t)
	source := filepath.Join(base, "nm-env")
	writeCandidate(t, source)
	t.Setenv("NUSAMATION_DATA_DIR", source)
	_, out, errs := runOffer("", false, configPath)
	if out != "" {
		t.Fatalf("non-interactive prompt text on stdout: %q", out)
	}
	if !strings.Contains(errs, "NusaMation data found at "+source) {
		t.Fatalf("stderr = %q", errs)
	}
	want := "nusashell migrate nusamation --from '" + source + "' --into '"
	if !strings.Contains(errs, want) {
		t.Fatalf("missing fallback %q in %q", want, errs)
	}
}

func TestOfferDetectsCandidateViaHome(t *testing.T) {
	home, _, configPath := offerSandbox(t)
	writeCandidate(t, filepath.Join(home, ".nusamation"))
	_, _, errs := runOffer("", false, configPath)
	if !strings.Contains(errs, "NusaMation data found at "+filepath.Join(home, ".nusamation")) {
		t.Fatalf("stderr = %q", errs)
	}
}

func TestOfferSilentWhenTargetNotPristine(t *testing.T) {
	base, storage, configPath := offerSandbox(t)
	source := filepath.Join(base, "nm")
	writeCandidate(t, source)
	t.Setenv("NUSAMATION_DATA_DIR", source)
	if err := os.WriteFile(filepath.Join(storage, "anything"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, out, errs := runOffer("", false, configPath)
	if out != "" || errs != "" {
		t.Fatalf("out=%q errs=%q", out, errs)
	}
}

func TestOfferSilentWhenMigrationsBundleExists(t *testing.T) {
	base, storage, configPath := offerSandbox(t)
	source := filepath.Join(base, "nm")
	writeCandidate(t, source)
	t.Setenv("NUSAMATION_DATA_DIR", source)
	if err := os.MkdirAll(filepath.Join(storage, "migrations"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, out, errs := runOffer("", false, configPath)
	if out != "" || errs != "" {
		t.Fatalf("out=%q errs=%q", out, errs)
	}
}

func TestOfferLiveWALStopsFirst(t *testing.T) {
	base, storage, configPath := offerSandbox(t)
	source := filepath.Join(base, "nm")
	writeCandidate(t, source)
	t.Setenv("NUSAMATION_DATA_DIR", source)
	if err := os.WriteFile(filepath.Join(source, "nusamation.db-wal"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, errs := runOffer("", false, configPath)
	if code != 0 {
		t.Fatalf("code=%d", code)
	}
	if !strings.Contains(errs, "live WAL state") || !strings.Contains(errs, "Stop NusaMation first") {
		t.Fatalf("stderr = %q", errs)
	}
	if !strings.Contains(errs, "nusashell migrate nusamation --from '"+source+"' --into '") {
		t.Fatalf("missing fallback in %q", errs)
	}
	// Target untouched: still empty.
	entries, err := os.ReadDir(storage)
	if err != nil || len(entries) != 0 {
		t.Fatalf("target entries = %v err %v", entries, err)
	}
}

func TestOfferNonInteractiveFallbackLine(t *testing.T) {
	base, storage, configPath := offerSandbox(t)
	source := filepath.Join(base, "nm")
	writeCandidate(t, source)
	t.Setenv("NUSAMATION_DATA_DIR", source)
	_, out, errs := runOffer("", false, configPath)
	if out != "" {
		t.Fatalf("stdout = %q", out)
	}
	want := "nusashell: NusaMation data found at " + source + "; migrate it with:\n" +
		"           nusashell migrate nusamation --from '" + source + "' --into '" + storage + "'\n"
	if errs != want {
		t.Fatalf("stderr = %q, want %q", errs, want)
	}
}

func TestOfferInteractiveNoSkips(t *testing.T) {
	base, storage, configPath := offerSandbox(t)
	source := filepath.Join(base, "nm")
	writeCandidate(t, source)
	t.Setenv("NUSAMATION_DATA_DIR", source)
	_, out, errs := runOffer("n\n", true, configPath)
	if !strings.Contains(out, "Migrate it into "+storage+" now? [Y/n] ") {
		t.Fatalf("prompt missing in %q", out)
	}
	if !strings.Contains(out, "migration skipped") {
		t.Fatalf("skip line missing in %q", out)
	}
	if !strings.Contains(out, "nusashell migrate nusamation --from '"+source+"'") {
		t.Fatalf("fallback missing in %q", out)
	}
	if errs != "" {
		t.Fatalf("stderr = %q", errs)
	}
	entries, _ := os.ReadDir(storage)
	if len(entries) != 0 {
		t.Fatalf("target touched: %v", entries)
	}
}

func TestOfferInteractiveInvalidThenNo(t *testing.T) {
	base, _, configPath := offerSandbox(t)
	source := filepath.Join(base, "nm")
	writeCandidate(t, source)
	t.Setenv("NUSAMATION_DATA_DIR", source)
	_, out, _ := runOffer("maybe\nn\n", true, configPath)
	if strings.Count(out, "[Y/n]") != 2 {
		t.Fatalf("re-ask missing: %q", out)
	}
	if !strings.Contains(out, "migration skipped") {
		t.Fatalf("skip line missing in %q", out)
	}
}

func TestOfferInteractiveYesRunsMigration(t *testing.T) {
	base, storage, configPath := offerSandbox(t)
	source := filepath.Join(base, "nm")
	writeCandidate(t, source)
	t.Setenv("NUSAMATION_DATA_DIR", source)
	code, out, errs := runOffer("y\n", true, configPath)
	if code != 0 {
		t.Fatalf("offer code=%d stderr=%s", code, errs)
	}
	if !strings.Contains(out, "BL-34 NusaMation migration") {
		t.Fatalf("migration report missing in stdout:\n%s", out)
	}
	// The target now holds the migration control bundle.
	if _, err := os.Stat(filepath.Join(storage, "migrations", "nusamation", "receipt.json")); err != nil {
		t.Fatalf("receipt missing: %v (stderr=%s)", err, errs)
	}
}
