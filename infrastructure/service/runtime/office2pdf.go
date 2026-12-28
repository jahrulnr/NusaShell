package runtime

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"runtime"
	"strings"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

const office2PDFVersion = "0.12.1"

// Pinned release assets and their published SHA-256 values:
// https://github.com/developer0hye/office2pdf/releases/tag/v0.12.1
// x86-64 Linux always takes the static build, because the other one needs a newer
// glibc than most distributions have. Windows on ARM runs the x86-64 build
// through its emulation. There is no build for ARM Linux with musl.
var office2PDFAssets = map[string]struct{ file, sha256 string }{
	"x86_64-unknown-linux-gnu":  {"x86_64-unknown-linux-musl.tar.gz", "70a8869e840ff7bf75af03f8ce663a1eeae14588e5e82eae78f3ad9633cf8d8f"},
	"x86_64-unknown-linux-musl": {"x86_64-unknown-linux-musl.tar.gz", "70a8869e840ff7bf75af03f8ce663a1eeae14588e5e82eae78f3ad9633cf8d8f"},
	"aarch64-unknown-linux-gnu": {"aarch64-unknown-linux-gnu.tar.gz", "19e0c52967147f571c943e046f78a94eb2fb28632f11babcbdacb4e8e7ac303e"},
	"x86_64-apple-darwin":       {"x86_64-apple-darwin.tar.gz", "3f6aa297b4768bda1c0d627bd124bd4855ab43fed68dde55f39ec7db4db3e11e"},
	"aarch64-apple-darwin":      {"aarch64-apple-darwin.tar.gz", "fc5eead0f7ab0566491f3bffe1a788f42d1e5bf1a923ffddaf6ff0d7e2f113c5"},
	"x86_64-pc-windows-msvc":    {"x86_64-pc-windows-msvc.zip", "244651536d53b14778ff6886517413456faafd658faead9cc968f43fc6cb08b1"},
	"aarch64-pc-windows-msvc":   {"x86_64-pc-windows-msvc.zip", "244651536d53b14778ff6886517413456faafd658faead9cc968f43fc6cb08b1"},
}

func office2PDFArtifact(ctx context.Context) (artifact, error) {
	asset, ok := office2PDFAssets[hostTarget(ctx)]
	if !ok {
		return artifact{}, fmt.Errorf("office2pdf has no build for %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	return artifact{url: "https://github.com/developer0hye/office2pdf/releases/download/v" + office2PDFVersion + "/office2pdf-v" + office2PDFVersion + "-" + asset.file, sha256: asset.sha256, version: office2PDFVersion}, nil
}

// Office2PDF is the converter skills render Office files with. It stands apart
// from the skills' Python so that a failed download costs only the rendering.
type Office2PDF struct {
	store    drepo.ProgramRuntime
	client   *http.Client
	artifact func(context.Context) (artifact, error)
}

func NewOffice2PDF(store drepo.ProgramRuntime) dservice.ManagedRuntime {
	return &Office2PDF{store: store, client: &http.Client{Timeout: 10 * time.Minute}, artifact: office2PDFArtifact}
}

func (o *Office2PDF) Ensure(ctx context.Context, diagnostics io.Writer) (string, error) {
	asset, err := o.artifact(ctx)
	if err != nil {
		return "", err
	}
	ready, err := o.store.CachedProgram("office2pdf", asset.version)
	if err != nil || ready != "" {
		return ready, err
	}
	if diagnostics != nil {
		fmt.Fprintln(diagnostics, "nusashell: downloading office2pdf from", asset.url)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, asset.url, nil)
	if err != nil {
		return "", err
	}
	res, err := o.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("download: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download: HTTP %d from %s", res.StatusCode, asset.url)
	}
	// A larger body fails the checksum, so cutting it off needs no error.
	const maxArchive = 128 << 20
	archive, err := io.ReadAll(io.LimitReader(res.Body, maxArchive))
	if err != nil {
		return "", fmt.Errorf("download: %w", err)
	}
	if sum := sha256.Sum256(archive); hex.EncodeToString(sum[:]) != asset.sha256 {
		return "", fmt.Errorf("download checksum mismatch: got %x, want %s", sum, asset.sha256)
	}
	install, err := o.store.StageProgram("office2pdf", asset.version, archive)
	if err != nil {
		return "", fmt.Errorf("extraction: %w", err)
	}
	defer install.Close()
	check, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(check, install.Executable(), "--version").CombinedOutput()
	if err != nil || !strings.Contains(string(out), asset.version) {
		return "", fmt.Errorf("the downloaded program does not run on this machine: %v: %s", err, bytes.TrimSpace(out))
	}
	if err := install.Commit(); err != nil {
		return "", err
	}
	return o.store.CachedProgram("office2pdf", asset.version)
}
