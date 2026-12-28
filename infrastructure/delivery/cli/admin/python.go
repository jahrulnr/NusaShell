package admin

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// RunManaged is the lazy boundary behind the runtime launchers: it provisions the
// program when needed and hands it the arguments and streams. name is what errors
// call it.
func RunManaged(ctx context.Context, name string, args []string, stdin io.Reader, stdout, stderr io.Writer, runtime dservice.ManagedRuntime) int {
	executable, err := runtime.Ensure(ctx, stderr)
	if err != nil {
		fmt.Fprintln(stderr, "nusashell: "+name+":", err)
		return 1
	}
	cmd := exec.CommandContext(ctx, executable, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, stderr
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() >= 0 {
			return exit.ExitCode()
		}
		fmt.Fprintln(stderr, "nusashell: "+name+":", err)
		return 1
	}
	return 0
}
