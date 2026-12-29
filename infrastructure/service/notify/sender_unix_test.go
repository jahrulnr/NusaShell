//go:build !windows && !darwin

package notify

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

const testIcon = "/data/nusashell.png"

func routine(key string) dservice.Notification {
	category := enum.NotificationReplyReady
	switch key {
	case "automation":
		category = enum.NotificationAutomation
	case "update":
		category = enum.NotificationUpdate
	case "boss-report":
		category = enum.NotificationBossReport
	}
	return dservice.Notification{
		Title: "Routine", Body: key, Urgency: dservice.UrgencyNormal,
		Category: category, Key: key,
	}
}

func standalone(category enum.NotificationCategory, key string) dservice.Notification {
	return dservice.Notification{
		Title: string(category), Body: "body", Urgency: dservice.UrgencyNormal,
		Category: category, Key: key,
	}
}

func notificationTestKey(category enum.NotificationCategory) string {
	switch category {
	case enum.NotificationReplyReady:
		return "reply-ready"
	case enum.NotificationAutomation:
		return "automation"
	case enum.NotificationUpdate:
		return "update"
	case enum.NotificationBossReport:
		return "boss-report"
	default:
		return string(category) + ":epoch:1"
	}
}

func TestNotifySendCarriesTheAppIcon(t *testing.T) {
	s := newUnixSender("notify-send", "", "notify-send", "NusaShell", testIcon, true)
	n := standalone(enum.NotificationTurnFailed, "turn-failed:c_1:epoch:1")
	args := s.notifySendArgs(n, "Turn failed", s.icon, 0)
	if !slices.Contains(args, "--icon="+testIcon) {
		t.Fatalf("no app icon in %v", args)
	}
	for _, a := range args {
		if a == "--icon=dialog-error" || a == "--icon=dialog-information" || a == "--icon=dialog-question" {
			t.Fatalf("stock system icon %q in %v", a, args)
		}
	}
	if args[len(args)-3] != "--" || args[len(args)-2] != "Turn failed" || args[len(args)-1] != "body" {
		t.Fatalf("title and body must follow --: %v", args)
	}
}

func TestNotificationIconOverridesTheAppIcon(t *testing.T) {
	s := newUnixSender("notify-send", "", "notify-send", "NusaShell", testIcon, true)
	n := standalone(enum.NotificationUpdate, "update")
	args := s.notifySendArgs(n, "Update available", "system-software-update", 0)
	if !slices.Contains(args, "--icon=system-software-update") {
		t.Fatalf("per-notification icon missing from %v", args)
	}
	if slices.Contains(args, "--icon="+testIcon) {
		t.Fatalf("app icon overrode the notification icon: %v", args)
	}
}

func TestNotifySendWithoutAnIconLeavesItToTheSystem(t *testing.T) {
	s := newUnixSender("notify-send", "", "notify-send", "NusaShell", "", true)
	n := standalone(enum.NotificationApproval, "approval:apr_1:epoch:1")
	for _, a := range s.notifySendArgs(n, "t", s.icon, 0) {
		if len(a) >= 6 && a[:6] == "--icon" {
			t.Fatalf("unexpected %q with no icon configured", a)
		}
	}
}

func TestGdbusCarriesTheAppIconAsAppIcon(t *testing.T) {
	s := newUnixSender("gdbus", "gdbus", "gdbus", "NusaShell", testIcon, true)
	n := standalone(enum.NotificationApproval, "approval:apr_1:epoch:1")
	n.Urgency = dservice.UrgencyCritical
	args := s.gdbusArgs(n, "Approval needed", s.icon, 0)
	i := slices.Index(args, "--")
	if i < 0 {
		t.Fatalf("no -- before the Notify arguments: %v", args)
	}
	// Notify(app_name, replaces_id, app_icon, summary, body, actions, hints, expire)
	want := []string{"NusaShell", "0", testIcon, "Approval needed", "body", "[]", "{'urgency': <byte 2>}", "0"}
	if got := args[i+1:]; !slices.Equal(got, want) {
		t.Fatalf("Notify arguments = %v, want %v", got, want)
	}
}

func TestGdbusNotificationIconOverridesTheAppIcon(t *testing.T) {
	s := newUnixSender("gdbus", "gdbus", "gdbus", "NusaShell", testIcon, true)
	n := standalone(enum.NotificationUpdate, "update")
	n.Urgency = dservice.UrgencyLow
	args := s.gdbusArgs(n, "Update available", "system-software-update", 0)
	i := slices.Index(args, "--")
	if i < 0 {
		t.Fatalf("no -- before the Notify arguments: %v", args)
	}
	want := []string{"NusaShell", "0", "system-software-update", "Update available", "body", "[]", "{'urgency': <byte 0>}", "5000"}
	if got := args[i+1:]; !slices.Equal(got, want) {
		t.Fatalf("Notify arguments = %v, want %v", got, want)
	}
}

func TestInvalidNotificationNeverCallsTheBackend(t *testing.T) {
	var calls atomic.Int32
	s := newUnixSender("gdbus", "gdbus", "gdbus", "NusaShell", "", true, func(context.Context, string, ...string) ([]byte, error) {
		calls.Add(1)
		return nil, errors.New("must not run")
	})
	for _, n := range []dservice.Notification{
		{Category: "unknown", Key: "key"},
		{Category: enum.NotificationReplyReady, Key: ""},
		{Category: enum.NotificationApproval, Key: " \t"},
	} {
		if _, err := s.Notify(context.Background(), n); !errors.Is(err, dservice.ErrInvalidNotification) {
			t.Errorf("Notify(%+v) error = %v", n, err)
		}
	}
	if calls.Load() != 0 {
		t.Fatalf("invalid notifications made %d backend calls", calls.Load())
	}
}

func TestGdbusUsesReturnedIDOnlyForTheObservedOwner(t *testing.T) {
	var mu sync.Mutex
	owners := []string{":1.40", ":1.40", ":1.41", ":1.41"}
	ids := []uint32{7, 7, 8, 8}
	var replaces []uint32
	var ownerCalls, notifyCalls int
	s := newUnixSender("gdbus", "gdbus", "gdbus", "NusaShell", "", true, func(_ context.Context, _ string, args ...string) ([]byte, error) {
		mu.Lock()
		defer mu.Unlock()
		if slices.Contains(args, "org.freedesktop.DBus.GetNameOwner") {
			owner := owners[ownerCalls]
			ownerCalls++
			return []byte(fmt.Sprintf("('%s',)", owner)), nil
		}
		replaces = append(replaces, notifyReplacesID(args))
		id := ids[notifyCalls]
		notifyCalls++
		return []byte(fmt.Sprintf("(uint32 %d,)", id)), nil
	})
	wantOutcomes := []dservice.ReplacementOutcome{
		dservice.ReplacementFresh, dservice.ReplacementReplaced,
		dservice.ReplacementFresh, dservice.ReplacementReplaced,
	}
	for i, outcome := range wantOutcomes {
		receipt, err := s.Notify(context.Background(), routine("reply-ready"))
		if err != nil {
			t.Fatal(err)
		}
		if receipt.OSID != ids[i] || receipt.Replacement != outcome {
			t.Fatalf("send %d receipt = %+v, want ID %d / %s", i, receipt, ids[i], outcome)
		}
	}
	if !slices.Equal(replaces, []uint32{0, 7, 0, 8}) {
		t.Fatalf("replaces_id sequence = %v, want [0 7 0 8]", replaces)
	}
	if ownerCalls != 4 || notifyCalls != 4 {
		t.Fatalf("owner/notify calls = %d/%d", ownerCalls, notifyCalls)
	}
}

func TestEveryRoutineCategoryUsesTheReplacementCache(t *testing.T) {
	for _, key := range []string{"reply-ready", "automation", "update", "boss-report"} {
		t.Run(key, func(t *testing.T) {
			var replaces []uint32
			s := newUnixSender("gdbus", "gdbus", "gdbus", "NusaShell", "", true, func(_ context.Context, _ string, args ...string) ([]byte, error) {
				if slices.Contains(args, "org.freedesktop.DBus.GetNameOwner") {
					return []byte("(':1.40',)"), nil
				}
				replaces = append(replaces, notifyReplacesID(args))
				return []byte("(uint32 42,)"), nil
			})
			for range 2 {
				if _, err := s.Notify(context.Background(), routine(key)); err != nil {
					t.Fatal(err)
				}
			}
			if !slices.Equal(replaces, []uint32{0, 42}) {
				t.Fatalf("%s replacement sequence = %v, want [0 42]", key, replaces)
			}
		})
	}
}

func TestGdbusDifferentReturnedIDIsFresh(t *testing.T) {
	var calls int
	s := newUnixSender("gdbus", "gdbus", "gdbus", "NusaShell", "", true, func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if slices.Contains(args, "org.freedesktop.DBus.GetNameOwner") {
			return []byte("(':1.40',)"), nil
		}
		calls++
		return []byte(fmt.Sprintf("(uint32 %d,)", calls+10)), nil
	})
	first, err := s.Notify(context.Background(), routine("reply-ready"))
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.Notify(context.Background(), routine("reply-ready"))
	if err != nil {
		t.Fatal(err)
	}
	if first.OSID != 11 || second.OSID != 12 || second.Replacement != dservice.ReplacementFresh {
		t.Fatalf("receipts = %+v, %+v", first, second)
	}
}

func TestUnknownDaemonOwnerNeverReusesAnID(t *testing.T) {
	var replaces []uint32
	s := newUnixSender("gdbus", "gdbus", "gdbus", "NusaShell", "", true, func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if slices.Contains(args, "org.freedesktop.DBus.GetNameOwner") {
			return nil, errors.New("daemon disappeared")
		}
		replaces = append(replaces, notifyReplacesID(args))
		return []byte("(uint32 21,)"), nil
	})
	for range 2 {
		receipt, err := s.Notify(context.Background(), routine("reply-ready"))
		if err != nil || receipt.OSID != 21 || receipt.Replacement != dservice.ReplacementFresh {
			t.Fatalf("unknown-owner receipt/error = %+v / %v", receipt, err)
		}
	}
	if !slices.Equal(replaces, []uint32{0, 0}) {
		t.Fatalf("unknown owner reused an ID: %v", replaces)
	}
}

func TestRoutineFailureClearsCachedIdentity(t *testing.T) {
	var replaces []uint32
	var notifyCalls int
	s := newUnixSender("gdbus", "gdbus", "gdbus", "NusaShell", "", true, func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if slices.Contains(args, "org.freedesktop.DBus.GetNameOwner") {
			return []byte("(':1.40',)"), nil
		}
		replaces = append(replaces, notifyReplacesID(args))
		notifyCalls++
		if notifyCalls == 2 {
			return nil, errors.New("daemon rejected")
		}
		return []byte("(uint32 31,)"), nil
	})
	if _, err := s.Notify(context.Background(), routine("reply-ready")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Notify(context.Background(), routine("reply-ready")); err == nil {
		t.Fatal("replacement failure was hidden")
	}
	receipt, err := s.Notify(context.Background(), routine("reply-ready"))
	if err != nil || receipt.Replacement != dservice.ReplacementFresh {
		t.Fatalf("post-error receipt/error = %+v / %v", receipt, err)
	}
	if !slices.Equal(replaces, []uint32{0, 31, 0}) {
		t.Fatalf("failure did not clear identity: %v", replaces)
	}
}

func TestMalformedOrZeroLinuxIDIsAnErrorAndClearsIdentity(t *testing.T) {
	for _, malformed := range []string{"(uint32 0,)", "not-an-id", "(uint32 42)", "(uint32 42,)\n(uint32 43,)"} {
		t.Run(malformed, func(t *testing.T) {
			var replaces []uint32
			var notifyCalls int
			s := newUnixSender("gdbus", "gdbus", "gdbus", "NusaShell", "", true, func(_ context.Context, _ string, args ...string) ([]byte, error) {
				if slices.Contains(args, "org.freedesktop.DBus.GetNameOwner") {
					return []byte("(':1.40',)"), nil
				}
				replaces = append(replaces, notifyReplacesID(args))
				notifyCalls++
				if notifyCalls == 2 {
					return []byte(malformed), nil
				}
				return []byte("(uint32 41,)"), nil
			})
			if _, err := s.Notify(context.Background(), routine("reply-ready")); err != nil {
				t.Fatal(err)
			}
			if _, err := s.Notify(context.Background(), routine("reply-ready")); err == nil {
				t.Fatalf("malformed ID %q was accepted", malformed)
			}
			if _, err := s.Notify(context.Background(), routine("reply-ready")); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(replaces, []uint32{0, 41, 0}) {
				t.Fatalf("malformed ID left cached identity: %v", replaces)
			}
		})
	}
}

func TestNotifySendReplacementRequiresOwnerProbe(t *testing.T) {
	var mu sync.Mutex
	var replaces []uint32
	var ownerCalls, notifyCalls int
	s := newUnixSender("notify-send", "gdbus", "notify-send", "NusaShell", "", true, func(_ context.Context, _ string, args ...string) ([]byte, error) {
		mu.Lock()
		defer mu.Unlock()
		if slices.Contains(args, "org.freedesktop.DBus.GetNameOwner") {
			ownerCalls++
			return []byte("(':1.40',)"), nil
		}
		replaces = append(replaces, notifyReplacesID(args))
		if !slices.Contains(args, "--print-id") {
			t.Error("notify-send replacement path omitted --print-id")
		}
		notifyCalls++
		return []byte(strconv.Itoa(50 + notifyCalls)), nil
	})
	first, err := s.Notify(context.Background(), routine("reply-ready"))
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.Notify(context.Background(), routine("reply-ready"))
	if err != nil {
		t.Fatal(err)
	}
	if first.OSID != 51 || second.OSID != 52 || second.Replacement != dservice.ReplacementFresh {
		t.Fatalf("notify-send receipts = %+v, %+v", first, second)
	}
	if !slices.Equal(replaces, []uint32{0, 51}) || ownerCalls != 2 {
		t.Fatalf("notify-send replaces/owner calls = %v/%d", replaces, ownerCalls)
	}
}

func TestNotifySendWithoutProbeStaysStandalone(t *testing.T) {
	var replaces []uint32
	var ownerCalls int
	s := newUnixSender("notify-send", "", "notify-send", "NusaShell", "", true, func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if slices.Contains(args, "org.freedesktop.DBus.GetNameOwner") {
			ownerCalls++
		}
		replaces = append(replaces, notifyReplacesID(args))
		return []byte("61\n"), nil
	})
	for range 2 {
		receipt, err := s.Notify(context.Background(), routine("reply-ready"))
		if err != nil || receipt.OSID != 0 || receipt.Replacement != dservice.ReplacementUnsupported {
			t.Fatalf("unsupported receipt/error = %+v / %v", receipt, err)
		}
	}
	if ownerCalls != 0 || !slices.Equal(replaces, []uint32{0, 0}) {
		t.Fatalf("owner calls/replaces = %d/%v", ownerCalls, replaces)
	}
}

func TestProtectedUnixNotificationsBypassRoutineCache(t *testing.T) {
	var mu sync.Mutex
	var replaces []uint32
	var expires []string
	var ownerCalls int
	s := newUnixSender("gdbus", "gdbus", "gdbus", "NusaShell", "", true, func(_ context.Context, _ string, args ...string) ([]byte, error) {
		mu.Lock()
		defer mu.Unlock()
		if slices.Contains(args, "org.freedesktop.DBus.GetNameOwner") {
			ownerCalls++
			return []byte("(':1.40',)"), nil
		}
		replaces = append(replaces, notifyReplacesID(args))
		expires = append(expires, args[len(args)-1])
		return []byte(fmt.Sprintf("(uint32 %d,)", 70+len(replaces))), nil
	})
	if _, err := s.Notify(context.Background(), routine("reply-ready")); err != nil {
		t.Fatal(err)
	}
	approval := standalone(enum.NotificationApproval, "approval:apr_1:epoch:1")
	approval.Urgency = dservice.UrgencyCritical
	if _, err := s.Notify(context.Background(), approval); err != nil {
		t.Fatal(err)
	}
	testNotification := standalone(enum.NotificationTest, "test:epoch:2")
	if _, err := s.Notify(context.Background(), testNotification); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Notify(context.Background(), routine("reply-ready")); err != nil {
		t.Fatal(err)
	}
	if ownerCalls != 2 {
		t.Fatalf("standalone categories probed or changed routine cache: %d owner calls", ownerCalls)
	}
	if !slices.Equal(replaces, []uint32{0, 0, 0, 71}) {
		t.Fatalf("replaces sequence = %v", replaces)
	}
	if !slices.Equal(expires, []string{"5000", "0", "5000", "5000"}) {
		t.Fatalf("expire sequence = %v", expires)
	}
}

func TestNewSenderDoesNotReusePriorProcessIdentity(t *testing.T) {
	var replaces []uint32
	runner := func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if slices.Contains(args, "org.freedesktop.DBus.GetNameOwner") {
			return []byte("(':1.40',)"), nil
		}
		replaces = append(replaces, notifyReplacesID(args))
		return []byte("(uint32 80,)"), nil
	}
	first := newUnixSender("gdbus", "gdbus", "gdbus", "NusaShell", "", true, runner)
	if _, err := first.Notify(context.Background(), routine("reply-ready")); err != nil {
		t.Fatal(err)
	}
	second := newUnixSender("gdbus", "gdbus", "gdbus", "NusaShell", "", true, runner)
	if _, err := second.Notify(context.Background(), routine("reply-ready")); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(replaces, []uint32{0, 0}) {
		t.Fatalf("new sender reused old process identity: %v", replaces)
	}
}

func TestUnixAdapterSerializesSameKeyButNotDifferentKeys(t *testing.T) {
	var oneActive, oneMax atomic.Int32
	var first atomic.Bool
	started := make(chan struct{})
	release := make(chan struct{})
	runner := func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if slices.Contains(args, "org.freedesktop.DBus.GetNameOwner") {
			return []byte("(':1.40',)"), nil
		}
		title := args[slices.Index(args, "--")+4]
		if title == "one" {
			n := oneActive.Add(1)
			for old := oneMax.Load(); n > old && !oneMax.CompareAndSwap(old, n); old = oneMax.Load() {
			}
			defer oneActive.Add(-1)
			if first.CompareAndSwap(false, true) {
				close(started)
				<-release
			}
		}
		return []byte("(uint32 90,)"), nil
	}
	s := newUnixSender("gdbus", "gdbus", "gdbus", "NusaShell", "", true, runner)
	one := routine("reply-ready")
	one.Title = "one"
	done := make(chan error, 1)
	go func() {
		_, err := s.Notify(context.Background(), one)
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("same-key send did not start")
	}

	secondDone := make(chan error, 1)
	go func() {
		_, err := s.Notify(context.Background(), one)
		secondDone <- err
	}()
	time.Sleep(20 * time.Millisecond)
	select {
	case err := <-secondDone:
		t.Fatalf("same-key send was not serialized: %v", err)
	default:
	}

	two := routine("automation")
	two.Title = "two"
	otherDone := make(chan error, 1)
	go func() {
		_, err := s.Notify(context.Background(), two)
		otherDone <- err
	}()
	select {
	case err := <-otherDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("different key waited behind blocked key")
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := <-secondDone; err != nil {
		t.Fatal(err)
	}
	if oneMax.Load() != 1 {
		t.Fatalf("same-key backend concurrency = %d", oneMax.Load())
	}
}

func TestUnixSenderParsesStdoutWithoutStderr(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "gdbus")
	body := "#!/bin/sh\ncase \"$*\" in\n  *GetNameOwner*) printf \"(':1.40',)\\n\" ;;\n  *) printf \"(uint32 99,)\\n\"; printf \"diagnostic on stderr\\n\" >&2 ;;\nesac\n"
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	s := newUnixSender(script, script, "gdbus", "NusaShell", "", true)
	receipt, err := s.Notify(context.Background(), routine("reply-ready"))
	if err != nil || receipt.OSID != 99 {
		t.Fatalf("stdout/stderr parsing receipt/error = %+v / %v", receipt, err)
	}
}

// fakeBinary writes an executable stand-in for a notification binary.
func fakeBinary(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body), 0o700); err != nil {
		t.Fatal(err)
	}
}

// fakeNotifySend writes a notify-send whose --help prints help and whose
// sends print id. It uses shell builtins only, so it runs with PATH pointing
// at nothing but the temp directory.
func fakeNotifySend(t *testing.T, dir, help, id string) {
	t.Helper()
	var b strings.Builder
	b.WriteString("if [ \"$1\" = \"--help\" ]; then\n:\n")
	for line := range strings.SplitSeq(strings.TrimSuffix(help, "\n"), "\n") {
		if line != "" {
			b.WriteString("echo '" + line + "'\n")
		}
	}
	b.WriteString("else\necho " + id + "\nfi\n")
	fakeBinary(t, dir, "notify-send", b.String())
}

// fakeOldNotifySend mimics libnotify 0.7.9: --help lists no ID flags, and a
// send that carries one is rejected the way the real binary rejects it.
func fakeOldNotifySend(t *testing.T, dir string) {
	t.Helper()
	fakeBinary(t, dir, "notify-send",
		"case \"$*\" in\n"+
			"  *--print-id*|*--replace-id*) echo 'Unknown option' >&2; exit 1 ;;\n"+
			"esac\n"+
			"if [ \"$1\" = \"--help\" ]; then\n:\n"+
			"echo 'Usage:'\n"+
			"echo '  notify-send [OPTION…] <SUMMARY> [BODY]'\n"+
			"echo '  -u, --urgency=LEVEL  Specifies the urgency level.'\n"+
			"else\necho 77\nfi\n")
}

// What each libnotify generation prints for --help. 0.8 added --print-id and
// --replace-id; 0.7.x (Ubuntu 22.04, Debian 12) has neither.
const (
	oldNotifySendHelp = "Usage:\n  notify-send [OPTION…] <SUMMARY> [BODY]\n\nApplication Options:\n  -u, --urgency=LEVEL  Specifies the urgency level.\n  -t, --expire-time=TIME  Specifies the timeout.\n"
	newNotifySendHelp = "Usage:\n  notify-send [OPTION…] <SUMMARY> [BODY]\n\nApplication Options:\n  -u, --urgency=LEVEL  Specifies the urgency level.\n  -p, --print-id  Print the notification ID.\n  -r, --replace-id=REPLACE_ID  The ID of the notification to replace.\n"
)

func TestNotifySendProbeReadsTheHelpText(t *testing.T) {
	for _, tc := range []struct {
		name string
		help string
		want bool
	}{
		{"libnotify 0.7", oldNotifySendHelp, false},
		{"libnotify 0.8", newNotifySendHelp, true},
		{"print-id only", "  -p, --print-id  Print the notification ID.\n", false},
		{"replace-id only", "  -r, --replace-id=REPLACE_ID  The ID to replace.\n", false},
		{"no help at all", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			fakeNotifySend(t, dir, tc.help, "77")
			if got := notifySendPrintsID(filepath.Join(dir, "notify-send")); got != tc.want {
				t.Fatalf("probe = %v, want %v", got, tc.want)
			}
		})
	}
	if notifySendPrintsID(filepath.Join(t.TempDir(), "missing")) {
		t.Fatal("a missing binary reported ID support")
	}
}

// useProcessLookPath isolates detection fixtures from desktop tools installed
// on the host's login PATH. Production lookup is system.LookPath; these tests
// exercise backend selection, not host discovery.
func useProcessLookPath(t *testing.T) {
	t.Helper()
	old := lookPath
	lookPath = exec.LookPath
	t.Cleanup(func() { lookPath = old })
}

func TestDetectUsesProductionPlatformWiring(t *testing.T) {
	useProcessLookPath(t)
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/fake/session-bus")
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	fakeNotifySend(t, dir, newNotifySendHelp, "77")
	fakeBinary(t, dir, "gdbus", "exit 0\n")
	if got := Detect("NusaShell", testIcon).Name(); got != "notify-send" {
		t.Fatalf("Detect with both binaries = %q", got)
	}
	if err := os.Remove(filepath.Join(dir, "notify-send")); err != nil {
		t.Fatal(err)
	}
	if got := Detect("NusaShell", testIcon).Name(); got != "gdbus" {
		t.Fatalf("Detect with gdbus = %q", got)
	}
	if err := os.Remove(filepath.Join(dir, "gdbus")); err != nil {
		t.Fatal(err)
	}
	if got := Detect("NusaShell", testIcon).Name(); got != "none" {
		t.Fatalf("Detect without binaries = %q", got)
	}
}

func TestDetectPrefersGdbusWhenNotifySendCannotPrintIDs(t *testing.T) {
	useProcessLookPath(t)
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/fake/session-bus")
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	fakeOldNotifySend(t, dir)
	fakeBinary(t, dir, "gdbus", "exit 0\n")
	if got := Detect("NusaShell", testIcon).Name(); got != "gdbus" {
		t.Fatalf("Detect with an old notify-send and gdbus = %q", got)
	}
}

func TestDetectKeepsAnOldNotifySendSendingWithoutIDs(t *testing.T) {
	useProcessLookPath(t)
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/fake/session-bus")
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	fakeOldNotifySend(t, dir)
	notifier := Detect("NusaShell", testIcon)
	if notifier.Name() != "notify-send" {
		t.Fatalf("Detect with only an old notify-send = %q", notifier.Name())
	}
	receipt, err := notifier.Notify(context.Background(), routine("reply-ready"))
	if err != nil {
		t.Fatalf("an old notify-send could not send: %v", err)
	}
	if receipt.OSID != 0 || receipt.Replacement != dservice.ReplacementUnsupported {
		t.Fatalf("old notify-send receipt = %+v", receipt)
	}
}

func TestNotifySendWithoutIDSupportOmitsTheFlags(t *testing.T) {
	s := newUnixSender("notify-send", "", "notify-send", "NusaShell", testIcon, false)
	n := standalone(enum.NotificationTurnFailed, "turn-failed:c_1:epoch:1")
	args := s.notifySendArgs(n, "Turn failed", s.icon, 0)
	for _, a := range args {
		if a == "--print-id" || strings.HasPrefix(a, "--replace-id=") {
			t.Fatalf("old notify-send was given %q: %v", a, args)
		}
	}
	if !slices.Contains(args, "--icon="+testIcon) {
		t.Fatalf("no app icon in %v", args)
	}
}

func TestNotifySendWithoutIDSupportIgnoresStdout(t *testing.T) {
	var calls int
	s := newUnixSender("notify-send", "", "notify-send", "NusaShell", "", false, func(_ context.Context, _ string, args ...string) ([]byte, error) {
		calls++
		if slices.Contains(args, "--print-id") {
			t.Error("old notify-send was given --print-id")
		}
		return []byte("not an id"), nil
	})
	receipt, err := s.Notify(context.Background(), routine("reply-ready"))
	if err != nil || receipt.OSID != 0 || receipt.Replacement != dservice.ReplacementUnsupported {
		t.Fatalf("receipt/error = %+v / %v", receipt, err)
	}
	if calls != 1 {
		t.Fatalf("backend calls = %d", calls)
	}
}

func TestNotifySendWithoutIDSupportSkipsTheOwnerProbe(t *testing.T) {
	var ownerCalls, sends int
	s := newUnixSender("notify-send", "gdbus", "notify-send", "NusaShell", "", false, func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if slices.Contains(args, "org.freedesktop.DBus.GetNameOwner") {
			ownerCalls++
			return []byte("(':1.40',)"), nil
		}
		sends++
		return nil, nil
	})
	for range 2 {
		receipt, err := s.Notify(context.Background(), routine("reply-ready"))
		if err != nil || receipt.Replacement != dservice.ReplacementUnsupported {
			t.Fatalf("receipt/error = %+v / %v", receipt, err)
		}
	}
	if ownerCalls != 0 || sends != 2 {
		t.Fatalf("owner/send calls = %d/%d", ownerCalls, sends)
	}
}

func TestNotifySendSameOwnerAndIDIsReplaced(t *testing.T) {
	var replaces []uint32
	s := newUnixSender("notify-send", "gdbus", "notify-send", "NusaShell", "", true, func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if slices.Contains(args, "org.freedesktop.DBus.GetNameOwner") {
			return []byte("(':1.40',)"), nil
		}
		replaces = append(replaces, notifyReplacesID(args))
		return []byte("55"), nil
	})
	first, err := s.Notify(context.Background(), routine("reply-ready"))
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.Notify(context.Background(), routine("reply-ready"))
	if err != nil {
		t.Fatal(err)
	}
	if first.Replacement != dservice.ReplacementFresh || second.Replacement != dservice.ReplacementReplaced ||
		first.OSID != 55 || second.OSID != 55 || !slices.Equal(replaces, []uint32{0, 55}) {
		t.Fatalf("receipts/replaces = %+v / %+v / %v", first, second, replaces)
	}
}

func TestNotifySendFailedOwnerProbeDoesNotCacheID(t *testing.T) {
	var replaces []uint32
	s := newUnixSender("notify-send", "gdbus", "notify-send", "NusaShell", "", true, func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if slices.Contains(args, "org.freedesktop.DBus.GetNameOwner") {
			return nil, errors.New("owner unavailable")
		}
		replaces = append(replaces, notifyReplacesID(args))
		return []byte("56"), nil
	})
	for range 2 {
		receipt, err := s.Notify(context.Background(), routine("reply-ready"))
		if err != nil || receipt.OSID != 0 || receipt.Replacement != dservice.ReplacementUnsupported {
			t.Fatalf("failed-probe receipt/error = %+v / %v", receipt, err)
		}
	}
	if !slices.Equal(replaces, []uint32{0, 0}) {
		t.Fatalf("failed owner probe cached an ID: %v", replaces)
	}
}

func TestProtectedCategoryAloneRequestsZeroUnixTimeout(t *testing.T) {
	for _, kind := range []string{"gdbus", "notify-send"} {
		t.Run(kind, func(t *testing.T) {
			var expires [][]string
			s := newUnixSender(kind, kind, kind, "NusaShell", "", true, func(_ context.Context, _ string, args ...string) ([]byte, error) {
				if slices.Contains(args, "org.freedesktop.DBus.GetNameOwner") {
					return []byte("(':1.40',)"), nil
				}
				expires = append(expires, args)
				if kind == "gdbus" {
					return []byte("(uint32 57,)"), nil
				}
				return []byte("57"), nil
			})
			for _, category := range []enum.NotificationCategory{
				enum.NotificationApproval, enum.NotificationTurnFailed, enum.NotificationBossUrgent,
				enum.NotificationAutomation, enum.NotificationBossReport,
			} {
				n := standalone(category, notificationTestKey(category))
				n.Urgency = dservice.UrgencyNormal
				if _, err := s.Notify(context.Background(), n); err != nil {
					t.Fatal(err)
				}
			}
			if len(expires) != 5 {
				t.Fatalf("backend calls = %d", len(expires))
			}
			for i, category := range []enum.NotificationCategory{
				enum.NotificationApproval, enum.NotificationTurnFailed, enum.NotificationBossUrgent,
				enum.NotificationAutomation, enum.NotificationBossReport,
			} {
				zero := category.Protected()
				if kind == "gdbus" {
					if got := expires[i][len(expires[i])-1] == "0"; got != zero {
						t.Errorf("%s gdbus zero timeout = %v, want %v", category, got, zero)
					}
				} else {
					got := slices.Contains(expires[i], "--expire-time=0")
					if got != zero {
						t.Errorf("%s notify-send zero timeout = %v, want %v", category, got, zero)
					}
				}
			}
		})
	}
}

func TestNotifySendMalformedOrZeroIDIsAnError(t *testing.T) {
	for _, output := range []string{"0", "malformed", "58\n59"} {
		t.Run(output, func(t *testing.T) {
			s := newUnixSender("notify-send", "", "notify-send", "NusaShell", "", true, func(context.Context, string, ...string) ([]byte, error) {
				return []byte(output), nil
			})
			if _, err := s.Notify(context.Background(), routine("reply-ready")); err == nil {
				t.Fatalf("notify-send ID %q was accepted", output)
			}
		})
	}
}

func notifyReplacesID(args []string) uint32 {
	for _, arg := range args {
		if after, ok := strings.CutPrefix(arg, "--replace-id="); ok {
			id, _ := strconv.ParseUint(after, 10, 32)
			return uint32(id)
		}
	}
	i := slices.Index(args, "--")
	if i < 0 || i+2 >= len(args) {
		return 0
	}
	id, _ := strconv.ParseUint(args[i+2], 10, 32)
	return uint32(id)
}

func TestUnixFailureTripsAvailabilityBreaker(t *testing.T) {
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/fake/session-bus")
	s := newUnixSender("gdbus", "gdbus", "gdbus", "NusaShell", "", true, func(context.Context, string, ...string) ([]byte, error) {
		return nil, errors.New("no daemon")
	})
	if _, err := s.Notify(context.Background(), routine("reply-ready")); err == nil {
		t.Fatal("send failure was hidden")
	}
	if s.Available() || !strings.Contains(s.Reason(), "no daemon") {
		t.Fatalf("breaker availability/reason = %v / %q", s.Available(), s.Reason())
	}
}
