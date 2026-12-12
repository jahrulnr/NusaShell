//go:build windows

package notify

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

func decodedWindowsCommand(t *testing.T, encoded string) string {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatal(err)
	}
	units := make([]uint16, len(raw)/2)
	for i := range units {
		units[i] = uint16(raw[2*i]) | uint16(raw[2*i+1])<<8
	}
	return string(utf16.Decode(units))
}

func TestWindowsSenderSetsProcessGroupAndKeyTagBeforeShow(t *testing.T) {
	var scripts []string
	sender := newWindowsSender("powershell.exe", "NusaShell", "", func(_ context.Context, _ string, args ...string) ([]byte, error) {
		scripts = append(scripts, decodedWindowsCommand(t, args[len(args)-1]))
		return nil, nil
	})
	keys := []string{"reply-ready", "reply-ready", "approval:apr_1:epoch:1"}
	for i, key := range keys {
		category := enum.NotificationReplyReady
		if i == 2 {
			category = enum.NotificationApproval
		}
		receipt, err := sender.Notify(context.Background(), dservice.Notification{
			Title: "title", Body: "body", Category: category, Key: key,
		})
		if err != nil || receipt.OSID != 0 || receipt.Replacement != dservice.ReplacementUnknown {
			t.Fatalf("Windows receipt/error = %+v / %v", receipt, err)
		}
	}
	if len(scripts) != 3 {
		t.Fatalf("PowerShell calls = %d", len(scripts))
	}
	groupPattern := regexp.MustCompile(`\$toast\.Group = 'nusashell-([0-9a-f]{32})'`)
	var group string
	for i, script := range scripts {
		digest := sha256.Sum256([]byte(keys[i]))
		tag := hex.EncodeToString(digest[:])
		if !strings.Contains(script, "$toast.Tag = '"+tag+"'") {
			t.Errorf("script %d lacks exact SHA-256 Tag %s", i, tag)
		}
		match := groupPattern.FindStringSubmatch(script)
		if match == nil {
			t.Fatalf("script %d lacks process Group", i)
		}
		if group == "" {
			group = match[1]
		} else if match[1] != group {
			t.Fatalf("process Group changed between sends: %q / %q", group, match[1])
		}
		if strings.Index(script, "$toast.Tag =") > strings.Index(script, ".Show($toast)") ||
			strings.Index(script, "$toast.Group =") > strings.Index(script, ".Show($toast)") {
			t.Fatalf("script %d sets identity after Show", i)
		}
		if !strings.Contains(script, "$appId = 'NusaShell.Desktop'") {
			t.Fatalf("script %d changed AppUserModelID", i)
		}
		for _, forbidden := range []string{"ExpirationTime", "ToastNotificationHistory", ".Remove(", ".Clear("} {
			if strings.Contains(script, forbidden) {
				t.Fatalf("script %d contains forbidden expiry/close API %q", i, forbidden)
			}
		}
	}
}

func TestWindowsProcessRestartUsesAFreshGroup(t *testing.T) {
	if os.Getenv("BL33_WINDOWS_GROUP_CHILD") == "1" {
		fmt.Printf("BL33_GROUP=%s\n", processWindowsGroup())
		os.Exit(0)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestWindowsProcessRestartUsesAFreshGroup$")
	cmd.Env = append(os.Environ(), "BL33_WINDOWS_GROUP_CHILD=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("child process: %v (%s)", err, out)
	}
	match := regexp.MustCompile(`BL33_GROUP=(nusashell-[0-9a-f]{32})`).FindSubmatch(out)
	if match == nil {
		t.Fatalf("child Group missing from %q", out)
	}
	childGroup := string(match[1])
	if childGroup == processWindowsGroup() {
		t.Fatalf("new process reused Group %q", childGroup)
	}
}

func TestWindowsInvalidNotificationNeverStartsPowerShell(t *testing.T) {
	var calls int
	sender := newWindowsSender("powershell.exe", "NusaShell", "", func(context.Context, string, ...string) ([]byte, error) {
		calls++
		return nil, nil
	})
	_, err := sender.Notify(context.Background(), dservice.Notification{Category: enum.NotificationReplyReady, Key: ""})
	if !errors.Is(err, dservice.ErrInvalidNotification) || calls != 0 {
		t.Fatalf("invalid error/calls = %v / %d", err, calls)
	}
}

func TestWindowsBackendErrorIsReturnedWithoutRetry(t *testing.T) {
	var calls int
	sender := newWindowsSender("powershell.exe", "NusaShell", "", func(context.Context, string, ...string) ([]byte, error) {
		calls++
		return []byte("denied"), errors.New("exit status 1")
	})
	receipt, err := sender.Notify(context.Background(), dservice.Notification{
		Title: "title", Category: enum.NotificationBossUrgent, Key: "boss-urgent:epoch:1",
	})
	if err == nil || !strings.Contains(err.Error(), "denied") || calls != 1 || receipt.Replacement != dservice.ReplacementUnknown {
		t.Fatalf("receipt/error/calls = %+v / %v / %d", receipt, err, calls)
	}
}
