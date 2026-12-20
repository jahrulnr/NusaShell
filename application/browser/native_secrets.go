package appbrowser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf16"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// The native secret path is TypeSecret re-sequenced for the bridge's
// evaluate: where chromedp resolves the element once into an object
// handle and calls secretPrepJS/secretFinishJS against it, the native
// expressions re-resolve the ref inside each program. The secret itself
// travels only through InsertText — never inside an expression; the
// finish step answers the element's actual text and Go compares it
// against the intended result, which is why SecretFinish takes no
// secret argument.

// The error sentinels mirror service/browser's ErrInvalidAction and
// ErrNotActionable — same wrap texts, so failures read identically;
// the port's sentinels stay private to that package.
var (
	errSecretInvalid   = errors.New("invalid action")
	errSecretNotAction = errors.New("element is not actionable")
)

// utf16Len is the length secretPrepJS measures maxlength against —
// UTF-16 code units, like JavaScript's string length.
func utf16Len(s string) int { return len(utf16.Encode([]rune(s))) }

// secretExpected rebuilds secretFinishJS's expected value in Go: the
// prep metadata (cur, ss, se) are UTF-16 offsets into cur, so the splice
// works on encoded units. slice(0,ss) and slice(se) clamp each bound into
// [0, len] — prep only ever reports in-range offsets, so this is the same
// splice on every reachable input.
func secretExpected(text string, replace bool, cur string, ss, se int) string {
	if replace {
		return text
	}
	u := utf16.Encode([]rune(cur))
	at := func(i int) int {
		if i < 0 {
			return 0
		}
		if i > len(u) {
			return len(u)
		}
		return i
	}
	return string(utf16.Decode(u[:at(ss)])) + text + string(utf16.Decode(u[at(se):]))
}

// nativeTypeSecret is Session.TypeSecret on the native bridge: prep
// (which focuses and stages the replacement), InsertText carrying the
// secret, then finish — whose answer Go compares against the intended
// value. The step order and every failure text mirror TypeSecret.
func (a *App) nativeTypeSecret(ctx context.Context, convID, tabID, ref, text string, replace bool, nb dservice.NativeBrowser) error {
	s, err := a.scripts()
	if err != nil || s.SecretPrep == nil || s.SecretFinish == nil {
		return errors.New("the native page scripts are not wired")
	}
	raw, err := a.nativeEval(ctx, convID, tabID, s.SecretPrep(ref, replace, utf16Len(text)), nb)
	if err != nil {
		return err
	}
	var prep struct {
		Status string `json:"status"`
		Cur    string `json:"cur"`
		SS     int    `json:"ss"`
		SE     int    `json:"se"`
	}
	if json.Unmarshal(raw, &prep) != nil {
		return fmt.Errorf("%w: secret fill prepare failed", errSecretInvalid)
	}
	switch prep.Status {
	case "ok":
	case "missing":
		if ref != "" {
			return dservice.ErrRefNotFound
		}
		return fmt.Errorf("%w: no editable element has focus", errSecretInvalid)
	case "disabled", "focusmiss":
		return fmt.Errorf("%w: target is not actionable", errSecretNotAction)
	case "readonly":
		return fmt.Errorf("%w: target is read-only", errSecretNotAction)
	case "maxlength":
		return fmt.Errorf("%w: value would exceed the field's maxlength", errSecretInvalid)
	default:
		return fmt.Errorf("%w: target is not a text-editable element", errSecretInvalid)
	}

	if _, err := nb.InsertText(ctx, convID, tabID, text); err != nil {
		return a.nativeDo(convID, tabID, err)
	}

	raw, err = a.nativeEval(ctx, convID, tabID, s.SecretFinish(ref, replace), nb)
	if err != nil {
		return err
	}
	var fin struct {
		Status string `json:"status"`
		Value  string `json:"value"`
	}
	if json.Unmarshal(raw, &fin) != nil || fin.Status != "ok" {
		return fmt.Errorf("%w: could not confirm the filled value", errSecretInvalid)
	}
	if fin.Value != secretExpected(text, replace, prep.Cur, prep.SS, prep.SE) {
		return fmt.Errorf("%w: the applied value did not match the intended text", errSecretInvalid)
	}
	return nil
}

// nativeFillSecrets is fillSecrets' page-work half on the native bridge:
// plain runs through the shared Fill program, each secret field through
// nativeTypeSecret — request order preserved exactly. The resolution
// half is resolveFillFields, shared with the chromedp path, so a bad
// reference refuses before the bridge sees a call.
func (a *App) nativeFillSecrets(ctx context.Context, convID, tabID string, resolved []dservice.BrowserField, secret []bool, nb dservice.NativeBrowser) (string, error) {
	s, err := a.scripts()
	if err != nil {
		return "", err
	}
	var details []string
	var run []dservice.BrowserField
	flush := func() error {
		if len(run) == 0 {
			return nil
		}
		raw, err := a.nativeEval(ctx, convID, tabID, s.Fill(run), nb)
		out, derr := s.FillDecode(raw)
		run = nil
		if out != "" {
			details = append(details, out)
		}
		if err != nil {
			return err
		}
		return derr
	}
	for i, f := range resolved {
		if !secret[i] {
			run = append(run, f)
			continue
		}
		if err := flush(); err != nil {
			return "", err
		}
		if err := a.nativeTypeSecret(ctx, convID, tabID, f.Ref, f.Value, true, nb); err != nil {
			return "", err
		}
		details = append(details, f.Ref+": filled")
	}
	if err := flush(); err != nil {
		return "", err
	}
	return strings.Join(details, "; "), nil
}
