//go:build darwin

package notify

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

type darwinSender struct {
	bin, app string
	run      commandRunner
}

func newDarwinSender(bin, app string, runner ...commandRunner) darwinSender {
	s := darwinSender{bin: bin, app: app, run: runDarwinCommand}
	if len(runner) > 0 {
		s.run = runner[0]
	}
	return s
}

func platformSender(app, _ string) dservice.Notifier {
	bin, err := lookPath("osascript")
	if err != nil {
		return none{reason: "osascript is not installed"}
	}
	return newDarwinSender(bin, app)
}

func (s darwinSender) Name() string    { return "osascript" }
func (s darwinSender) Available() bool { return true }
func (s darwinSender) Reason() string  { return "" }

func (s darwinSender) Notify(ctx context.Context, n dservice.Notification) (dservice.NotificationReceipt, error) {
	if err := n.Validate(); err != nil {
		return dservice.NotificationReceipt{}, err
	}
	title := n.Title
	if strings.TrimSpace(title) == "" {
		title = s.app
	}
	script := fmt.Sprintf(`display notification %s with title %s`, appleQuote(n.Body), appleQuote(title))
	out, err := s.run(ctx, s.bin, "-e", script)
	if err != nil {
		return dservice.NotificationReceipt{Replacement: dservice.ReplacementUnknown},
			fmt.Errorf("osascript: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	// AppleScript has no replacement identity. A successful send remains a
	// successful standalone delivery, not an error.
	return dservice.NotificationReceipt{Replacement: dservice.ReplacementUnsupported}, nil
}

func runDarwinCommand(ctx context.Context, bin string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = loginEnviron(os.Environ())
	return cmd.CombinedOutput()
}

func appleQuote(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return `"` + s + `"`
}
