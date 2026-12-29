package runtime

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/system"
)

//go:embed skills.lock
var skillsLock []byte

// skillsProbe imports what the lock promises, so an environment whose native
// parts do not load on this machine is never published.
const skillsProbe = `import docx, openpyxl, pptx, pypdf, reportlab.pdfgen.canvas, pypdfium2, lxml.etree, PIL.Image`

// SkillPython is the interpreter skill scripts run on: the pinned CPython plus
// the locked packages, never the host's. The host's version and packages are
// whatever the owner happens to have, which is why a script could not rely on
// them.
type SkillPython struct {
	python *Python
	store  drepo.PythonRuntime
	lock   []byte
	probe  string
}

func NewSkillPython(store drepo.PythonRuntime, root string) dservice.ManagedRuntime {
	return &SkillPython{python: NewPython(store, root).(*Python), store: store, lock: skillsLock, probe: skillsProbe}
}

// Ensure answers the ready environment, building it first when this version of
// NusaShell has none. Parallel builds each publish a complete environment, so
// they cost time and never a broken result.
func (s *SkillPython) Ensure(ctx context.Context, diagnostics io.Writer) (string, error) {
	asset, err := s.python.artifact(ctx)
	if err != nil {
		return "", err
	}
	sum := sha256.New()
	fmt.Fprintf(sum, "%s\n%s", asset.sha256, s.lock)
	key := hex.EncodeToString(sum.Sum(nil))
	ready, err := s.store.CachedEnvironment(key)
	if err != nil || ready != "" {
		return ready, err
	}
	if diagnostics == nil {
		diagnostics = io.Discard
	}
	fmt.Fprintln(diagnostics, "nusashell: preparing the Python for skills; this happens once per update and needs the network")
	base, err := s.python.managed(ctx, asset, diagnostics)
	if err != nil {
		return "", err
	}
	env, err := s.store.StageEnvironment(key, s.lock)
	if err != nil {
		return "", err
	}
	defer env.Close()
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	run := func(executable string, args ...string) error {
		cmd := exec.CommandContext(ctx, executable, append([]string{"-I"}, args...)...)
		// The owner's package index and proxy still apply, since the lock's
		// hashes decide what is accepted. Settings that move the install
		// elsewhere do not.
		cmd.Env = append(system.LoginEnviron(os.Environ()), "PIP_USER=", "PIP_TARGET=", "PIP_PREFIX=", "PIP_ROOT=")
		var output bytes.Buffer
		cmd.Stdout, cmd.Stderr = &output, &output
		if err := cmd.Run(); err != nil {
			text := bytes.TrimSpace(output.Bytes())
			return fmt.Errorf("%w: %s", err, text[max(0, len(text)-2000):])
		}
		return nil
	}
	if err := run(base, "-m", "venv", env.Root()); err != nil {
		return "", fmt.Errorf("create the skills environment: %w", err)
	}
	if err := run(env.Executable(), "-m", "pip", "install", "--quiet", "--disable-pip-version-check",
		"--no-input", "--no-cache-dir", "--no-deps", "--only-binary=:all:", "--require-hashes", "-r", env.Lock()); err != nil {
		return "", fmt.Errorf("install the skills packages: %w", err)
	}
	if err := run(env.Executable(), "-c", s.probe); err != nil {
		return "", fmt.Errorf("check the skills packages: %w", err)
	}
	if err := env.Commit(); err != nil {
		return "", err
	}
	fmt.Fprintln(diagnostics, "nusashell: Python for skills ready at", env.Executable())
	return env.Executable(), nil
}
