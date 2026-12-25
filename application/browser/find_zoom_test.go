package appbrowser

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/service/browser/pagescript"
)

// Zoom belongs to the device: it reaches the shell with it, a pane that
// changes size keeps it, and a preset or an exact viewport ends it.
func TestZoomBelongsToTheDevice(t *testing.T) {
	ctx := context.Background()
	native, conn, _, _ := nativeFixture(t)
	nb := conn.live(t)
	if err := native.Start(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	sent := func() dservice.NativeDevice {
		t.Helper()
		calls := nb.callsOf("Device")
		if len(calls) == 0 {
			t.Fatal("no Device call")
		}
		return calls[len(calls)-1].args.(dservice.NativeDevice)
	}
	if err := native.SetZoom(ctx, "c1", 150); err != nil || sent().Zoom != 150 || !sent().Responsive {
		t.Fatalf("SetZoom = %v, sent %+v", err, sent())
	}
	if st, _, err := native.Status(ctx, "c1"); err != nil || st.Device.Zoom != 150 {
		t.Errorf("status device = %+v, %v", st.Device, err)
	}
	if err := native.SetDevicePreset(ctx, "c1", "mobile"); err != nil || native.nativeRoomDevice("c1").Zoom != 0 {
		t.Errorf("a preset kept the zoom: %+v, %v", native.nativeRoomDevice("c1"), err)
	}

	s := &fitSession{device: dservice.BrowserDevice{Preset: "responsive", Width: 800, Height: 600, DPR: 1}}
	chrome := &App{browser: &fitBrowser{session: s}}
	if err := chrome.SetZoom(ctx, "c1", 200); err != nil || s.device.Zoom != 200 {
		t.Fatalf("chromedp SetZoom = %+v, %v", s.device, err)
	}
	if _, err := chrome.drive(ctx, "c1", s, "v1", Input{Type: "fit", Width: 500, Height: 400}); err != nil || s.device.Zoom != 200 || s.device.Width != 500 {
		t.Errorf("fit = %+v, %v; want the zoom kept", s.device, err)
	}
	width := 1024
	if err := applyDevicePatch(ctx, s, DevicePatch{Width: &width}); err != nil || s.device.Zoom != 0 {
		t.Errorf("an exact width = %+v, %v; want no zoom", s.device, err)
	}
	if err := chrome.SetZoom(ctx, "c1", 100); err != nil || s.device.Zoom != 0 {
		t.Errorf("100%% = %+v, %v", s.device, err)
	}
	for _, percent := range []int{0, 49, 201} {
		if err := chrome.SetZoom(ctx, "c1", percent); apperror.As(err).StatusCode() != 400 {
			t.Errorf("zoom %d = %v, want 400", percent, err)
		}
	}
}

func TestFindRunsOnBothEngines(t *testing.T) {
	ctx := context.Background()
	native, conn, _, _ := nativeFixture(t)
	nb := conn.live(t)
	if err := native.Start(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	answer := `{"matches":12,"active":3}`
	nb.evalFunc = func(expr string, _, live bool) (json.RawMessage, error) {
		if expr != pagescript.Find("x", -1) || !live {
			t.Errorf("evaluated live=%v %.40s", live, expr)
		}
		return json.RawMessage(answer), nil
	}
	if got, err := native.Find(ctx, "c1", "x", -1); err != nil || got != (dservice.BrowserFind{Matches: 12, Active: 3}) {
		t.Errorf("Find = %+v, %v", got, err)
	}
	// The page can replace what the script relies on; its answer is checked.
	for _, answer = range []string{`null3`, `{"matches":1001,"active":1}`, `{"matches":1,"active":2}`, `{"matches":-1}`} {
		if _, err := native.Find(ctx, "c1", "x", -1); apperror.As(err).StatusCode() != 502 {
			t.Errorf("answer %s = %v, want 502", answer, err)
		}
	}
	for _, tc := range []struct {
		query string
		step  int
	}{{strings.Repeat("é", 201), 0}, {"x", 2}} {
		if _, err := native.Find(ctx, "c1", tc.query, tc.step); apperror.As(err).StatusCode() != 400 {
			t.Errorf("find step %d = %v, want 400", tc.step, err)
		}
	}
}
