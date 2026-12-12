//go:build darwin

package notify

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

func TestMacOSStaysStandaloneAndReportsUnsupported(t *testing.T) {
	var scripts []string
	sender := newDarwinSender("osascript", "NusaShell", func(_ context.Context, _ string, args ...string) ([]byte, error) {
		scripts = append(scripts, args[len(args)-1])
		return nil, nil
	})
	for range 2 {
		receipt, err := sender.Notify(context.Background(), dservice.Notification{
			Title: "Reply ready", Body: "room", Category: enum.NotificationReplyReady, Key: "reply-ready",
		})
		if err != nil || receipt.OSID != 0 || receipt.Replacement != dservice.ReplacementUnsupported {
			t.Fatalf("macOS receipt/error = %+v / %v", receipt, err)
		}
	}
	if len(scripts) != 2 || scripts[0] != scripts[1] {
		t.Fatalf("same logical key did not produce two standalone sends: %v", scripts)
	}
	if !strings.Contains(scripts[0], `display notification "room" with title "Reply ready"`) {
		t.Fatalf("current AppleScript arguments changed: %q", scripts[0])
	}
}

func TestMacOSInvalidNotificationNeverStartsAppleScript(t *testing.T) {
	var calls int
	sender := newDarwinSender("osascript", "NusaShell", func(context.Context, string, ...string) ([]byte, error) {
		calls++
		return nil, nil
	})
	_, err := sender.Notify(context.Background(), dservice.Notification{Category: "unknown", Key: "key"})
	if !errors.Is(err, dservice.ErrInvalidNotification) || calls != 0 {
		t.Fatalf("invalid error/calls = %v / %d", err, calls)
	}
}

func TestMacOSBackendErrorIsReturned(t *testing.T) {
	sender := newDarwinSender("osascript", "NusaShell", func(context.Context, string, ...string) ([]byte, error) {
		return []byte("denied"), errors.New("exit status 1")
	})
	receipt, err := sender.Notify(context.Background(), dservice.Notification{
		Title: "title", Category: enum.NotificationTest, Key: "test:epoch:1",
	})
	if err == nil || !strings.Contains(err.Error(), "denied") || receipt.Replacement != dservice.ReplacementUnknown {
		t.Fatalf("receipt/error = %+v / %v", receipt, err)
	}
}
