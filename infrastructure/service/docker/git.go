package docker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	servicegit "github.com/jahrulnr/nusashell/infrastructure/service/git"
)

// Git is the container's own git over its own files. The owner's Git
// credentials never go in, so a push works only with what a thread set up
// there.
func (b *Box) Git() dservice.Git { return servicegit.On(gitMachine{files{b}}) }

type gitMachine struct{ files }

// gitMissing is the shell's code for a program it cannot find.
const gitMissing = 127

func (m gitMachine) Git(ctx context.Context, stdout, stderr io.Writer, args ...string) error {
	env := m.b.environ(nil)
	cfg := execConfig{Env: append(env, servicegit.Quiet()...),
		Cmd: append([]string{"/bin/sh", "-c", `exec git "$@"`, "sh"}, args...)}
	s, err := m.b.exec(ctx, cfg, stderr)
	if err != nil {
		return err
	}
	defer s.conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = s.conn.Close() })
	defer stop()
	if _, err := io.Copy(stdout, s.r); err != nil && ctx.Err() == nil {
		return err // the reader had enough
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	switch exit := s.ended(); {
	case exit.Err != nil:
		return exit.Err
	case exit.Code == gitMissing:
		return &dservice.GitUnavailable{Reason: dservice.GitMissingBinary, Detail: "git is not installed in this container"}
	case exit.Code != 0:
		return &exitError{code: exit.Code}
	}
	return nil
}

func (e *exitError) ExitCode() int { return e.code }

// scanWait bounds looking for repositories.
const scanWait = 5 * time.Second

func (m gitMachine) Repositories(ctx context.Context, root string, limit int) ([]string, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, scanWait)
	defer cancel()
	skip := make([]string, 0, 16)
	for _, name := range dservice.DiscoverySkipDirNames() {
		skip = append(skip, "-name "+quote(name))
	}
	// A repository that the one above it ignores is left out.
	out, err := m.b.Output(ctx, fmt.Sprintf(`cd %s || exit 0
find "$PWD" -maxdepth 9 \( %s \) -prune -o -name .git -prune -print 2>/dev/null | head -n %d | while IFS= read -r g; do
	d=${g%%/.git}
	up=$(git -C "$(dirname "$d")" rev-parse --show-toplevel 2>/dev/null)
	if [ -n "$up" ] && git -C "$up" check-ignore -q -- "$d" 2>/dev/null; then continue; fi
	printf '%%s\n' "$d"
done`, quote(root), strings.Join(skip, " -o "), limit), nil)
	if errors.Is(err, context.DeadlineExceeded) {
		return nil, true, nil
	}
	repos := strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
	if len(out) == 0 {
		repos = nil
	}
	slices.Sort(repos) // a folder before what is in it
	return repos, false, err
}

func (m gitMachine) Readlink(name string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), fileTimeout)
	defer cancel()
	out, err := m.b.Output(ctx, "readlink -n -- "+quote(name), nil)
	if err != nil {
		return "", pathError("readlink", name, err)
	}
	return string(out), nil
}

func (m gitMachine) Remove(name string) error {
	ctx, cancel := context.WithTimeout(context.Background(), fileTimeout)
	defer cancel()
	_, err := m.b.Output(ctx, "rm -f -- "+quote(name), nil)
	return fileError("remove", name, err)
}
