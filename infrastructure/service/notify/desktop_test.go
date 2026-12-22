package notify

import (
	"context"
	"errors"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

type fakeNotifier struct {
	name     string
	calls    int
	receipt  dservice.NotificationReceipt
	err      error
	lastNote dservice.Notification
}

func (f *fakeNotifier) Name() string    { return f.name }
func (f *fakeNotifier) Available() bool { return true }
func (f *fakeNotifier) Reason() string  { return "" }
func (f *fakeNotifier) Notify(_ context.Context, n dservice.Notification) (dservice.NotificationReceipt, error) {
	f.calls++
	f.lastNote = n
	return f.receipt, f.err
}

func validNote() dservice.Notification {
	return dservice.Notification{Title: "T", Body: "B", Category: enum.NotificationReplyReady, Key: "k"}
}

func TestViaDesktopShownSkipsFallback(t *testing.T) {
	fallback := &fakeNotifier{name: "osascript"}
	s := ViaDesktop(fallback, func(context.Context, dservice.Notification) (bool, error) {
		return true, nil
	})
	if s.Name() != "desktop+osascript" || !s.Available() || s.Reason() != "" {
		t.Fatalf("name/available/reason = %q %v %q", s.Name(), s.Available(), s.Reason())
	}
	receipt, err := s.Notify(context.Background(), validNote())
	if err != nil {
		t.Fatalf("Notify = %v", err)
	}
	if receipt.Replacement != dservice.ReplacementUnsupported {
		t.Fatalf("replacement = %q", receipt.Replacement)
	}
	if fallback.calls != 0 {
		t.Fatalf("fallback called %d times", fallback.calls)
	}
}

func TestViaDesktopNoLeaseFallsBack(t *testing.T) {
	want := dservice.NotificationReceipt{Replacement: dservice.ReplacementFresh, OSID: 7}
	fallback := &fakeNotifier{name: "osascript", receipt: want}
	s := ViaDesktop(fallback, func(context.Context, dservice.Notification) (bool, error) {
		return false, nil
	})
	receipt, err := s.Notify(context.Background(), validNote())
	if err != nil || receipt != want {
		t.Fatalf("receipt/error = %+v / %v", receipt, err)
	}
	if fallback.calls != 1 || fallback.lastNote.Title != "T" {
		t.Fatalf("fallback calls = %d note = %+v", fallback.calls, fallback.lastNote)
	}
}

func TestViaDesktopErrorFallsBack(t *testing.T) {
	fallback := &fakeNotifier{name: "osascript"}
	s := ViaDesktop(fallback, func(context.Context, dservice.Notification) (bool, error) {
		return false, errors.New("x")
	})
	if _, err := s.Notify(context.Background(), validNote()); err != nil {
		t.Fatalf("Notify = %v", err)
	}
	if fallback.calls != 1 {
		t.Fatalf("fallback calls = %d", fallback.calls)
	}
}

func TestViaDesktopInvalidNeverCallsEither(t *testing.T) {
	fallback := &fakeNotifier{name: "osascript"}
	desktopCalls := 0
	s := ViaDesktop(fallback, func(context.Context, dservice.Notification) (bool, error) {
		desktopCalls++
		return true, nil
	})
	n := validNote()
	n.Category = "bogus"
	if _, err := s.Notify(context.Background(), n); !errors.Is(err, dservice.ErrInvalidNotification) {
		t.Fatalf("Notify = %v, want ErrInvalidNotification", err)
	}
	if fallback.calls != 0 || desktopCalls != 0 {
		t.Fatalf("fallback=%d desktop=%d calls on invalid note", fallback.calls, desktopCalls)
	}
}
