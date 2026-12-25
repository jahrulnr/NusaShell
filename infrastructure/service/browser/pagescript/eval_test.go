package pagescript

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// SnapshotText is the one decode both snapshot paths share: the
// program's answer is a JSON string carrying the tree, byte for byte.
func TestSnapshotText(t *testing.T) {
	tree := "page \"Home\" https://a.test/\n  - e1 button \"Go\"\n    - e2 textbox \"Name\""
	raw, err := json.Marshal(tree)
	if err != nil {
		t.Fatal(err)
	}
	got, err := SnapshotText(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got != tree {
		t.Fatalf("snapshot text = %q, want %q", got, tree)
	}
	// A non-string answer is a decode failure, named like the session's.
	if _, err := SnapshotText(json.RawMessage(`123`)); err == nil || !strings.HasPrefix(err.Error(), "snapshot:") {
		t.Fatalf("numeric answer = %v", err)
	}
	// JSON null decodes to the empty tree without error.
	if got, err := SnapshotText(json.RawMessage(`null`)); err != nil || got != "" {
		t.Fatalf("null answer = %q %v", got, err)
	}
}

// The ref decoders share one contract: missing is ErrRefNotFound, ok
// carries the payload, anything else is the status's own message.
func TestActionPointDecode(t *testing.T) {
	x, y, err := ActionPointDecode("e1", json.RawMessage(`{"status":"ok","x":10.5,"y":20}`))
	if err != nil || x != 10.5 || y != 20 {
		t.Fatalf("ok = %v %v %v", x, y, err)
	}
	for _, raw := range []string{
		`{"status":"missing"}`,
		`null`,
		`42`,
		`{"status":"hidden"}`,
		`{"status":"outside-viewport"}`,
	} {
		if _, _, err := ActionPointDecode("e9", json.RawMessage(raw)); err == nil {
			t.Fatalf("%s must fail", raw)
		}
	}
	if _, _, err := ActionPointDecode("e9", json.RawMessage(`{"status":"missing"}`)); !errors.Is(err, dservice.ErrRefNotFound) {
		t.Fatalf("missing = %v, want ErrRefNotFound", err)
	}
	if _, _, err := ActionPointDecode("e9", json.RawMessage(`{"status":"covered","by":"div#modal"}`)); err == nil ||
		!strings.Contains(err.Error(), "e9 is covered by div#modal") {
		t.Fatalf("covered = %v", err)
	}
	if _, _, err := ActionPointDecode("e9", json.RawMessage(`{"status":"pointer-events-none"}`)); err == nil ||
		!strings.Contains(err.Error(), "e9 does not take pointer events") {
		t.Fatalf("pointer-events-none = %v", err)
	}
	if _, _, err := ActionPointDecode("e9", json.RawMessage(`{"status":"disabled"}`)); err == nil ||
		err.Error() != "e9 is disabled" {
		t.Fatalf("disabled = %v", err)
	}
}

func TestFocusDecode(t *testing.T) {
	focused, err := FocusDecode("e1", json.RawMessage(`{"status":"ok","focused":true}`))
	if err != nil || !focused {
		t.Fatalf("ok = %v %v", focused, err)
	}
	focused, err = FocusDecode("e1", json.RawMessage(`{"status":"ok","focused":false}`))
	if err != nil || focused {
		t.Fatalf("unfocused = %v %v", focused, err)
	}
	if _, err := FocusDecode("e9", json.RawMessage(`{"status":"missing"}`)); !errors.Is(err, dservice.ErrRefNotFound) {
		t.Fatalf("missing = %v", err)
	}
	if _, err := FocusDecode("e9", json.RawMessage(`{"status":"readonly"}`)); err == nil ||
		err.Error() != "e9 is readonly" {
		t.Fatalf("readonly = %v", err)
	}
}

func TestSelectDecode(t *testing.T) {
	detail, err := SelectDecode(json.RawMessage(`{"status":"ok","detail":"selected 1 of 1"}`))
	if err != nil || detail != "selected 1 of 1" {
		t.Fatalf("ok = %q %v", detail, err)
	}
	if _, err := SelectDecode(json.RawMessage(`{"status":"missing"}`)); !errors.Is(err, dservice.ErrRefNotFound) {
		t.Fatalf("missing = %v", err)
	}
	if _, err := SelectDecode(json.RawMessage(`{"status":"no-match","detail":"no matching option: z"}`)); err == nil ||
		err.Error() != "no matching option: z" {
		t.Fatalf("no-match = %v", err)
	}
}

func TestFillDecode(t *testing.T) {
	detail, err := FillDecode(json.RawMessage(`{"ok":true,"detail":"e1: filled"}`))
	if err != nil || detail != "e1: filled" {
		t.Fatalf("ok = %q %v", detail, err)
	}
	if _, err := FillDecode(json.RawMessage(`{"ok":false,"reason":"ref not found","detail":"e9: ref not found"}`)); !errors.Is(err, dservice.ErrRefNotFound) {
		t.Fatalf("ref not found = %v", err)
	}
	if _, err := FillDecode(json.RawMessage(`{"ok":false,"reason":"disabled","detail":"e1: disabled"}`)); err == nil ||
		err.Error() != "e1: disabled" {
		t.Fatalf("disabled = %v", err)
	}
}

// WaitTextDecode is the shared poll: a satisfying answer ends it, eval
// errors retry, abort can end it early, and the bound reports the same
// timeout the session's poll did.
func TestWaitTextDecode(t *testing.T) {
	ctx := context.Background()

	// Found on the first evaluation: one call.
	calls := 0
	err := WaitTextDecode(ctx, func(context.Context) (json.RawMessage, error) {
		calls++
		return json.RawMessage(`true`), nil
	}, "needle", false, nil, time.Millisecond, time.Second)
	if err != nil || calls != 1 {
		t.Fatalf("found = %v after %d calls", err, calls)
	}

	// Unsatisfying answers keep polling until one satisfies the wait.
	calls = 0
	err = WaitTextDecode(ctx, func(context.Context) (json.RawMessage, error) {
		calls++
		if calls < 3 {
			return json.RawMessage(`false`), nil
		}
		return json.RawMessage(`true`), nil
	}, "needle", false, nil, time.Millisecond, time.Second)
	if err != nil || calls != 3 {
		t.Fatalf("polled = %v after %d calls", err, calls)
	}

	// Eval errors retry like the session's: two failures then success.
	calls = 0
	err = WaitTextDecode(ctx, func(context.Context) (json.RawMessage, error) {
		calls++
		if calls < 3 {
			return nil, errors.New("eval failed")
		}
		return json.RawMessage(`true`), nil
	}, "needle", false, nil, time.Millisecond, time.Second)
	if err != nil || calls != 3 {
		t.Fatalf("retried = %v after %d calls", err, calls)
	}

	// abort ends the wait early with its own answer — the session's
	// dead-tab check.
	calls = 0
	sentinel := errors.New("session gone")
	err = WaitTextDecode(ctx, func(context.Context) (json.RawMessage, error) {
		calls++
		return nil, errors.New("eval failed")
	}, "needle", false, func(error) error { return sentinel }, time.Millisecond, time.Second)
	if !errors.Is(err, sentinel) || calls != 1 {
		t.Fatalf("abort = %v after %d calls", err, calls)
	}

	// The bound reports the wait's own timeout.
	err = WaitTextDecode(ctx, func(context.Context) (json.RawMessage, error) {
		return json.RawMessage(`false`), nil
	}, "needle", false, nil, time.Millisecond, 5*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), `timed out waiting for "needle" to appear`) {
		t.Fatalf("timeout = %v", err)
	}

	// The caller's context cancels the poll.
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	err = WaitTextDecode(cctx, func(context.Context) (json.RawMessage, error) {
		return json.RawMessage(`false`), nil
	}, "needle", false, nil, time.Millisecond, time.Second)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel = %v", err)
	}
}
