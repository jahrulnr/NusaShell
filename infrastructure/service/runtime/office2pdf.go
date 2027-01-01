package runtime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"runtime"
	"strings"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/system"
)

const office2PDFVersion = "0.12.1"

// Pinned release assets and their published SHA-256 values:
// https://github.com/developer0hye/office2pdf/releases/tag/v0.12.1
// Windows on ARM runs the x86-64 build through its emulation. There is no
// build for ARM Linux with musl. x86-64 Linux is not listed by C library:
// it always takes the static build, which needs none.
var office2PDFAssets = map[string]struct{ file, sha256 string }{
	"aarch64-unknown-linux-gnu": {"aarch64-unknown-linux-gnu.tar.gz", "19e0c52967147f571c943e046f78a94eb2fb28632f11babcbdacb4e8e7ac303e"},
	"x86_64-apple-darwin":       {"x86_64-apple-darwin.tar.gz", "3f6aa297b4768bda1c0d627bd124bd4855ab43fed68dde55f39ec7db4db3e11e"},
	"aarch64-apple-darwin":      {"aarch64-apple-darwin.tar.gz", "fc5eead0f7ab0566491f3bffe1a788f42d1e5bf1a923ffddaf6ff0d7e2f113c5"},
	"x86_64-pc-windows-msvc":    {"x86_64-pc-windows-msvc.zip", "244651536d53b14778ff6886517413456faafd658faead9cc968f43fc6cb08b1"},
	"aarch64-pc-windows-msvc":   {"x86_64-pc-windows-msvc.zip", "244651536d53b14778ff6886517413456faafd658faead9cc968f43fc6cb08b1"},
}

var office2PDFStatic = struct{ file, sha256 string }{"x86_64-unknown-linux-musl.tar.gz", "70a8869e840ff7bf75af03f8ce663a1eeae14588e5e82eae78f3ad9633cf8d8f"}

func office2PDFArtifact(ctx context.Context) (artifact, error) {
	asset := office2PDFStatic
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		target, err := hostTarget(ctx)
		if err != nil {
			return artifact{}, err
		}
		var ok bool
		if asset, ok = office2PDFAssets[target]; !ok {
			return artifact{}, fmt.Errorf("office2pdf has no build for %s/%s", runtime.GOOS, runtime.GOARCH)
		}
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

// Ensure answers a converter that starts. The stored one is asked for its
// version every time: each launch is a process of its own that is about to run
// the program anyway, and the answer takes milliseconds beside a conversion.
// One that no longer starts is downloaded again, and never answered.
func (o *Office2PDF) Ensure(ctx context.Context, diagnostics io.Writer) (_ string, retErr error) {
	asset, err := o.artifact(ctx)
	if err != nil {
		return "", err
	}
	ready, err := o.store.CachedProgram("office2pdf", asset.version)
	if err != nil {
		return "", err
	}
	if ready != "" {
		broken := office2PDFStarts(ctx, ready, asset.version)
		if broken == nil {
			return ready, nil
		}
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if diagnostics != nil {
			fmt.Fprintln(diagnostics, "nusashell: the stored office2pdf does not run on this machine:", broken)
		}
		defer func() {
			if retErr != nil && ctx.Err() == nil {
				retErr = fmt.Errorf("the stored program does not run on this machine (%w) and replacing it failed: %w", broken, retErr)
			}
		}()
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
	if err := office2PDFStarts(ctx, install.Executable(), asset.version); err != nil {
		return "", fmt.Errorf("the downloaded program does not run on this machine: %w", err)
	}
	if err := install.Commit(); err != nil {
		return "", err
	}
	// Commit keeps the program in place when Windows would not replace it, so
	// what is stored now is asked, not what was staged.
	stored, err := o.store.CachedProgram("office2pdf", asset.version)
	if err != nil {
		return "", err
	}
	if err := office2PDFStarts(ctx, stored, asset.version); err != nil {
		return "", fmt.Errorf("the stored program does not run on this machine: %w", err)
	}
	return stored, nil
}

// office2PDFStarts reports why the program at path does not answer with its
// version, nil when it does.
func office2PDFStarts(ctx context.Context, path, version string) error {
	check, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(check, path, "--version").CombinedOutput()
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case check.Err() != nil:
		return errors.New("it did not answer within 30 seconds")
	case err != nil:
		return errors.New(system.StartFailure(path, err, string(out)))
	case !strings.Contains(string(out), version):
		return fmt.Errorf("it is not version %s: %s", version, system.OneLine(string(out)))
	}
	return nil
}
