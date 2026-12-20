package pagescript

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// SnapshotText decodes Snapshot's answer: the tree is a JSON string, not
// a structured value.
func SnapshotText(raw json.RawMessage) (string, error) {
	var tree string
	if err := json.Unmarshal(raw, &tree); err != nil {
		return "", fmt.Errorf("snapshot: %w", err)
	}
	return tree, nil
}

// ActionPointDecode decodes ActionPoint's answer into the element's
// viewport point, or the reason it cannot be acted on; ref names the
// element in the failure text.
func ActionPointDecode(ref string, raw json.RawMessage) (float64, float64, error) {
	var p *struct {
		Status string  `json:"status"`
		X      float64 `json:"x"`
		Y      float64 `json:"y"`
		By     string  `json:"by"`
	}
	if json.Unmarshal(raw, &p) != nil || p == nil {
		return 0, 0, dservice.ErrRefNotFound
	}
	switch p.Status {
	case "ok":
		return p.X, p.Y, nil
	case "missing":
		return 0, 0, dservice.ErrRefNotFound
	case "covered":
		by := p.By
		if by == "" {
			by = "another element"
		}
		return 0, 0, fmt.Errorf("%s is covered by %s", ref, by)
	case "pointer-events-none":
		return 0, 0, fmt.Errorf("%s does not take pointer events", ref)
	}
	return 0, 0, fmt.Errorf("%s is %s", ref, strings.ReplaceAll(p.Status, "-", " "))
}

// FocusDecode decodes Focus's answer: whether focus landed on the ref'd
// element.
func FocusDecode(ref string, raw json.RawMessage) (bool, error) {
	var res *struct {
		Status  string `json:"status"`
		Focused bool   `json:"focused"`
	}
	if json.Unmarshal(raw, &res) != nil || res == nil || res.Status == "missing" {
		return false, dservice.ErrRefNotFound
	}
	if res.Status != "ok" {
		return false, fmt.Errorf("%s is %s", ref, res.Status)
	}
	return res.Focused, nil
}

// SelectDecode decodes Select's answer into the detail text.
func SelectDecode(raw json.RawMessage) (string, error) {
	var res *struct {
		Status string `json:"status"`
		Detail string `json:"detail"`
	}
	if json.Unmarshal(raw, &res) != nil || res == nil || res.Status == "missing" {
		return "", dservice.ErrRefNotFound
	}
	if res.Status != "ok" {
		return "", errors.New(res.Detail)
	}
	return res.Detail, nil
}

// FillDecode decodes Fill's answer into the detail text.
func FillDecode(raw json.RawMessage) (string, error) {
	var res struct {
		OK     bool   `json:"ok"`
		Reason string `json:"reason"`
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return "", fmt.Errorf("fill: %w", err)
	}
	if !res.OK {
		if res.Reason == "ref not found" {
			return "", fmt.Errorf("%w: %s", dservice.ErrRefNotFound, res.Detail)
		}
		return "", errors.New(res.Detail)
	}
	return res.Detail, nil
}

// WaitTextDecode polls eval — the WaitText probe — until the page's text
// satisfies the wait or the bound passes. Evaluate errors are retried;
// abort, when non-nil, ends the wait early with its own answer (a dead
// session or tab). poll and bound are the caller's sequencing: each
// browser path keeps its own cadence.
func WaitTextDecode(ctx context.Context, eval func(context.Context) (json.RawMessage, error), text string, gone bool, abort func(error) error, poll, bound time.Duration) error {
	deadline := time.Now().Add(bound)
	for {
		raw, err := eval(ctx)
		if err != nil && abort != nil {
			if ae := abort(err); ae != nil {
				return ae
			}
		}
		var found bool
		if err == nil && json.Unmarshal(raw, &found) == nil && found != gone {
			return nil
		}
		if time.Now().After(deadline) {
			want := "appear"
			if gone {
				want = "disappear"
			}
			return fmt.Errorf("timed out waiting for %q to %s", text, want)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(poll):
		}
	}
}
