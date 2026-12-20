package appbrowser

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// nativeSecretsFixture wires an App whose secrets seam answers TOKEN and
// whose page scripts are the full set — the secret type/fill paths need
// every program the fixture carries.
func nativeSecretsFixture(t *testing.T) (*App, *connectorFake, *chromedpFake, *nativeFake) {
	t.Helper()
	conn, cf, clock := &connectorFake{}, &chromedpFake{}, newTestClock()
	app := New(cf, func(context.Context, string) (map[string]string, error) {
		return map[string]string{"TOKEN": "s3cr3t-sauce"}, nil
	}, nil, nil, nil)
	app.now = clock.Now
	app.UseNativeConnector(conn.connect)
	app.UseKeyEvents(testKeyEvents)
	app.UsePageScripts(testPageScripts())
	app.loginTick = time.Hour
	if err := app.RegisterNative(context.Background(), nativeTestEndpoint, nativeTestToken); err != nil {
		t.Fatal(err)
	}
	return app, conn, cf, conn.live(t)
}

// secretEval answers the secret-type programs: prep reports the given
// status, finish answers ok with the given field value. Anything else
// answers null.
func secretEval(prepStatus, finishValue string) func(string, bool, bool) (json.RawMessage, error) {
	finish, _ := json.Marshal(finishValue)
	return func(expr string, _, _ bool) (json.RawMessage, error) {
		switch {
		case strings.Contains(expr, "secret-prep"):
			return json.RawMessage(`{"status":"` + prepStatus + `","cur":"","ss":0,"se":0}`), nil
		case strings.Contains(expr, "secret-finish"):
			return json.RawMessage(`{"status":"ok","value":` + string(finish) + `}`), nil
		}
		return json.RawMessage("null"), nil
	}
}

// callNames lists the bridge calls in order — the sequence assertions.
func callNames(nb *nativeFake) []string {
	var out []string
	for _, c := range nb.calls {
		out = append(out, c.name)
	}
	return out
}

// evalExpressions returns every Evaluate expression the bridge saw.
func evalExpressions(nb *nativeFake) []string {
	var out []string
	for _, c := range nb.callsOf("Evaluate") {
		if s, ok := c.args.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// assertSecretNeverInEval fails when the secret text appears in any
// evaluate expression — the chapter's hard rule.
func assertSecretNeverInEval(t *testing.T, nb *nativeFake, secret string) {
	t.Helper()
	for _, expr := range evalExpressions(nb) {
		if strings.Contains(expr, secret) {
			t.Fatalf("secret reached an evaluate expression:\n%s", expr)
		}
	}
}

// TestNativeTypeSecretSequence pins the bridge call order of secret
// typing and proves the secret travels only through InsertText.
func TestNativeTypeSecretSequence(t *testing.T) {
	app, _, cf, nb := nativeSecretsFixture(t)
	ctx := context.Background()
	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	nb.reset()
	nb.evalFunc = secretEval("ok", "s3cr3t-sauce")

	if _, err := app.Type(ctx, "c1", TypeInput{Ref: "e1", Text: "[[env:TOKEN]]"}); err != nil {
		t.Fatalf("type: %v", err)
	}
	want := []string{"List", "Evaluate", "InsertText", "Evaluate", "State"}
	got := callNames(nb)
	if len(got) != len(want) {
		t.Fatalf("calls = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("calls = %v, want %v", got, want)
		}
	}
	exprs := evalExpressions(nb)
	if !strings.Contains(exprs[0], "secret-prep") || !strings.Contains(exprs[1], "secret-finish") {
		t.Fatalf("eval order = %q then %q", exprs[0][:60], exprs[1][:60])
	}
	// The secret reaches the page through InsertText alone.
	ins, ok := nb.argsOf("InsertText")
	if !ok || ins != "s3cr3t-sauce" {
		t.Fatalf("InsertText args = %v", ins)
	}
	assertSecretNeverInEval(t, nb, "s3cr3t-sauce")
	// And it is masked back to its tag in tool output.
	if got := app.Mask("c1", "typed s3cr3t-sauce now"); got != "typed [[env:TOKEN]] now" {
		t.Fatalf("mask = %q", got)
	}
	cf.assertQuiet(t)
}

// TestNativeTypeSecretSubmit presses Enter after the secret lands, like
// the chromedp path's s.Key("Enter").
func TestNativeTypeSecretSubmit(t *testing.T) {
	app, _, _, nb := nativeSecretsFixture(t)
	ctx := context.Background()
	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	nb.reset()
	nb.evalFunc = secretEval("ok", "s3cr3t-sauce")

	if _, err := app.Type(ctx, "c1", TypeInput{Text: "[[env:TOKEN]]", Submit: true}); err != nil {
		t.Fatalf("type+submit: %v", err)
	}
	var sawKey bool
	for _, c := range nb.callsOf("KeyEvent") {
		if ev, ok := c.args.(dservice.NativeKeyEvent); ok && ev.Key == "Enter" {
			sawKey = true
		}
	}
	if !sawKey {
		t.Fatalf("no Enter key_event after secret type: %v", callNames(nb))
	}
	assertSecretNeverInEval(t, nb, "s3cr3t-sauce")
}

// TestNativeTypeSecretErrors maps every prep/finish status to the same
// failure the chromedp TypeSecret reports.
func TestNativeTypeSecretErrors(t *testing.T) {
	for _, tc := range []struct {
		name       string
		prepStatus string
		finish     string
		ref        string
		want       string
		wantIs     error
	}{
		{"missing ref", "missing", `{"status":"ok","value":"s3cr3t-sauce"}`, "e1", "", dservice.ErrRefNotFound},
		{"missing focus", "missing", `{"status":"ok","value":"s3cr3t-sauce"}`, "", "no editable element has focus", nil},
		{"disabled", "disabled", `{"status":"ok","value":"s3cr3t-sauce"}`, "e1", "element is not actionable: target is not actionable", nil},
		{"focusmiss", "focusmiss", `{"status":"ok","value":"s3cr3t-sauce"}`, "e1", "element is not actionable: target is not actionable", nil},
		{"readonly", "readonly", `{"status":"ok","value":"s3cr3t-sauce"}`, "e1", "element is not actionable: target is read-only", nil},
		{"maxlength", "maxlength", `{"status":"ok","value":"s3cr3t-sauce"}`, "e1", "invalid action: value would exceed the field's maxlength", nil},
		{"noteditable", "noteditable", `{"status":"ok","value":"s3cr3t-sauce"}`, "e1", "invalid action: target is not a text-editable element", nil},
		{"finish gone", "ok", `{"status":"gone"}`, "e1", "invalid action: could not confirm the filled value", nil},
		{"finish mismatch", "ok", `{"status":"ok","value":"different"}`, "e1", "invalid action: the applied value did not match the intended text", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, _, _, nb := nativeSecretsFixture(t)
			ctx := context.Background()
			if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
				t.Fatal(err)
			}
			nb.reset()
			nb.evalFunc = func(expr string, _, _ bool) (json.RawMessage, error) {
				switch {
				case strings.Contains(expr, "secret-prep"):
					return json.RawMessage(`{"status":"` + tc.prepStatus + `","cur":"","ss":0,"se":0}`), nil
				case strings.Contains(expr, "secret-finish"):
					return json.RawMessage(tc.finish), nil
				}
				return json.RawMessage("null"), nil
			}
			_, err := app.Type(ctx, "c1", TypeInput{Ref: tc.ref, Text: "[[env:TOKEN]]"})
			if err == nil {
				t.Fatal("type succeeded, want failure")
			}
			if tc.wantIs != nil {
				if !errors.Is(err, tc.wantIs) {
					t.Fatalf("err = %v, want %v", err, tc.wantIs)
				}
				return
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %q, want containing %q", err.Error(), tc.want)
			}
			// A failed prep must not reach InsertText.
			if tc.prepStatus != "ok" && nb.called("InsertText") {
				t.Fatalf("prep %s still inserted text", tc.prepStatus)
			}
			assertSecretNeverInEval(t, nb, "s3cr3t-sauce")
		})
	}
}

// TestNativeFillSecretFields interleaves plain and secret fields in
// request order: plain batches through the Fill program, each secret
// field through the type sequence.
func TestNativeFillSecretFields(t *testing.T) {
	app, _, _, nb := nativeSecretsFixture(t)
	ctx := context.Background()
	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	nb.reset()
	var fillCalls atomic.Int32
	nb.evalFunc = func(expr string, _, _ bool) (json.RawMessage, error) {
		switch {
		case strings.Contains(expr, "secret-prep"):
			return json.RawMessage(`{"status":"ok","cur":"","ss":0,"se":0}`), nil
		case strings.Contains(expr, "secret-finish"):
			return json.RawMessage(`{"status":"ok","value":"s3cr3t-sauce"}`), nil
		case strings.Contains(expr, `"ref":"e1"`):
			fillCalls.Add(1)
			return json.RawMessage(`{"ok":true,"reason":"","detail":"e1: filled"}`), nil
		case strings.Contains(expr, `"ref":"e3"`):
			fillCalls.Add(1)
			return json.RawMessage(`{"ok":true,"reason":"","detail":"e3: filled"}`), nil
		}
		return json.RawMessage("null"), nil
	}

	res, err := app.Fill(ctx, "c1", []dservice.BrowserField{
		{Ref: "e1", Value: "plain", Type: "text"},
		{Ref: "e2", Value: "[[env:TOKEN]]", Type: "text"},
		{Ref: "e3", Value: "after", Type: "text"},
	})
	if err != nil {
		t.Fatalf("fill: %v", err)
	}
	if res.Text != "e1: filled; e2: filled; e3: filled" {
		t.Fatalf("detail = %q", res.Text)
	}
	// Order: Fill(e1) → prep → insert → finish → Fill(e3) → refresh.
	var kinds []string
	for _, c := range nb.calls {
		switch c.name {
		case "Evaluate":
			expr := c.args.(string)
			switch {
			case strings.Contains(expr, "secret-prep"):
				kinds = append(kinds, "prep")
			case strings.Contains(expr, "secret-finish"):
				kinds = append(kinds, "finish")
			case strings.Contains(expr, `"ref":"e1"`):
				kinds = append(kinds, "fill-e1")
			case strings.Contains(expr, `"ref":"e3"`):
				kinds = append(kinds, "fill-e3")
			default:
				kinds = append(kinds, "eval?")
			}
		case "InsertText":
			kinds = append(kinds, "insert")
		case "State":
			kinds = append(kinds, "state")
		}
	}
	want := []string{"fill-e1", "prep", "insert", "finish", "fill-e3", "state"}
	if strings.Join(kinds, ",") != strings.Join(want, ",") {
		t.Fatalf("sequence = %v, want %v", kinds, want)
	}
	assertSecretNeverInEval(t, nb, "s3cr3t-sauce")
	if fillCalls.Load() != 2 {
		t.Fatalf("fill batches = %d, want 2", fillCalls.Load())
	}
}

// TestNativeFillSecretRefError keeps the resolution errors ahead of any
// page work: an unknown env name refuses before the bridge is touched.
func TestNativeFillSecretRefError(t *testing.T) {
	app, _, _, nb := nativeSecretsFixture(t)
	ctx := context.Background()
	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	nb.reset()
	_, err := app.Fill(ctx, "c1", []dservice.BrowserField{{Ref: "e1", Value: "[[env:NOPE]]", Type: "text"}})
	ae := appErr(t, err)
	if ae.StatusCode() != http.StatusBadRequest {
		t.Fatalf("status = %d %q", ae.StatusCode(), ae.Error())
	}
	if nb.len() != 0 {
		t.Fatalf("resolution failure touched the bridge: %v", nb.calls)
	}
}
