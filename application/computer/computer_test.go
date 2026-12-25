package appcomputer

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

type fakeInstaller struct {
	supported bool
	version   string
	command   string
	install   func(ctx context.Context, report func(dservice.ComputerInstallProgress)) error
	removed   bool
}

func (f *fakeInstaller) Supported() bool { return f.supported }
func (f *fakeInstaller) InstalledVersion() string {
	if f.version == "" {
		return ""
	}
	return f.version
}
func (f *fakeInstaller) CommandPath() string {
	if f.command == "" {
		return ""
	}
	return "/data/computer/optimus/" + f.version + "/" + f.command
}
func (f *fakeInstaller) Install(ctx context.Context, report func(dservice.ComputerInstallProgress)) error {
	if f.install != nil {
		return f.install(ctx, report)
	}
	return nil
}
func (f *fakeInstaller) Remove(_ context.Context) error { f.removed = true; f.version = ""; return nil }

func newApp(t *testing.T, in *fakeInstaller, settings *Settings, runtime *RuntimeStatus, callTool func(context.Context, string, map[string]any) (string, error)) (*App, *bool, *[]InstallEvent, *bool) {
	t.Helper()
	reloaded := false
	reload := func(context.Context) { reloaded = true }
	_ = reload
	var events []InstallEvent
	enabled := settings != nil && settings.Enabled
	setEnabled := func(on bool) error { enabled = on; settings.Enabled = on; return nil }
	spawn := func(f func()) { go f() }
	a := New(Deps{
		Installer: in,
		Settings: func() Settings {
			if settings == nil {
				return Settings{Pace: "natural", Overlay: true}
			}
			return *settings
		},
		SetEnabled: setEnabled,
		Runtime: func() RuntimeStatus {
			if runtime == nil {
				return RuntimeStatus{}
			}
			return *runtime
		},
		CallTool: callTool,
		Emit:     func(ev InstallEvent) { events = append(events, ev) },
		Spawn:    spawn,
	})
	return a, &reloaded, &events, &enabled
}

func TestInstallRunsAndEmitsDone(t *testing.T) {
	var in *fakeInstaller
	in = &fakeInstaller{supported: true, version: "", install: func(ctx context.Context, report func(dservice.ComputerInstallProgress)) error {
		report(dservice.ComputerInstallProgress{Phase: dservice.ComputerPhaseDownload, BytesFetched: 10, BytesTotal: 20})
		in.version = "0.5.2"
		return nil
	}}
	settings := &Settings{Pace: "natural", Overlay: true}
	a, _, events, _ := newApp(t, in, settings, nil, nil)
	if err := a.Install(context.Background()); err != nil {
		t.Fatalf("Install: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(*events) > 0 && (*events)[len(*events)-1].Phase == dservice.ComputerPhaseDone {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	last := (*events)[len(*events)-1]
	if last.Phase != dservice.ComputerPhaseDone {
		t.Fatalf("last event = %+v, want done", last)
	}
	if (*events)[0].Phase != dservice.ComputerPhaseDownload || (*events)[0].BytesFetched != 10 {
		t.Fatalf("first event = %+v", (*events)[0])
	}
}

// The terminal computer.install frame must land after the install is
// marked inactive and, on success, after the runtime reload — the web
// re-reads GET /api/computer the moment the frame arrives.
func TestInstallTerminalEventSeesFinishedStatus(t *testing.T) {
	cases := []struct {
		name       string
		installErr error
		wantPhase  string
		wantReload bool
	}{
		{"success", nil, dservice.ComputerPhaseDone, true},
		{"failure", errors.New("boom"), dservice.ComputerPhaseFailed, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var a *App
			var in *fakeInstaller
			order := make(chan string, 16)
			terminal := make(chan bool, 1)
			in = &fakeInstaller{supported: true, install: func(ctx context.Context, report func(dservice.ComputerInstallProgress)) error {
				report(dservice.ComputerInstallProgress{Phase: dservice.ComputerPhaseDownload, BytesFetched: 1, BytesTotal: 2})
				if tc.installErr != nil {
					return tc.installErr
				}
				in.version = "0.5.2"
				return nil
			}}
			a = New(Deps{
				Installer: in,
				Settings:  func() Settings { return Settings{Pace: "natural", Overlay: true} },
				Runtime:   func() RuntimeStatus { return RuntimeStatus{} },
				Reload:    func(context.Context) { order <- "reload" },
				Emit: func(ev InstallEvent) {
					order <- ev.Phase
					if ev.Phase == dservice.ComputerPhaseDone || ev.Phase == dservice.ComputerPhaseFailed {
						st, err := a.Status(context.Background())
						if err != nil {
							t.Errorf("Status from emit: %v", err)
						}
						terminal <- st.Installing
					}
				},
				Spawn: func(f func()) { go f() },
			})
			if err := a.Install(context.Background()); err != nil {
				t.Fatalf("Install: %v", err)
			}
			var seq []string
			var installing bool
			deadline := time.After(2 * time.Second)
		wait:
			for {
				select {
				case s := <-order:
					seq = append(seq, s)
				case installing = <-terminal:
					// The terminal phase was queued before Status ran;
					// drain whatever else is already buffered.
					for {
						select {
						case s := <-order:
							seq = append(seq, s)
						default:
							break wait
						}
					}
				case <-deadline:
					t.Fatal("install never emitted a terminal event")
				}
			}
			if installing {
				t.Fatal("Status inside the terminal emit still reports installing")
			}
			if seq[len(seq)-1] != tc.wantPhase {
				t.Fatalf("terminal phase = %q, want %q (seq %v)", seq[len(seq)-1], tc.wantPhase, seq)
			}
			reloadIdx := -1
			for i, s := range seq {
				if s == "reload" {
					reloadIdx = i
				}
			}
			if tc.wantReload {
				if reloadIdx != len(seq)-2 {
					t.Fatalf("reload did not run right before done: seq %v", seq)
				}
			} else if reloadIdx >= 0 {
				t.Fatalf("reload ran on a failed install: seq %v", seq)
			}
		})
	}
}

func TestInstallWhileInstallingIs409(t *testing.T) {
	release := make(chan struct{})
	in := &fakeInstaller{supported: true, install: func(ctx context.Context, report func(dservice.ComputerInstallProgress)) error {
		<-release
		return nil
	}}
	a, _, _, _ := newApp(t, in, &Settings{Pace: "natural"}, nil, nil)
	if err := a.Install(context.Background()); err != nil {
		t.Fatalf("first Install: %v", err)
	}
	// Give the spawned goroutine a moment to claim the slot.
	time.Sleep(20 * time.Millisecond)
	if err := a.Install(context.Background()); err == nil {
		t.Fatal("second Install succeeded while one runs")
	} else if !strings.Contains(err.Error(), "already running") {
		t.Fatalf("second Install error = %v", err)
	}
	close(release)
}

func TestInstallUnsupportedPlatformIs400(t *testing.T) {
	in := &fakeInstaller{supported: false}
	a, _, _, _ := newApp(t, in, &Settings{Pace: "natural"}, nil, nil)
	err := a.Install(context.Background())
	if err == nil {
		t.Fatal("Install succeeded on unsupported platform")
	}
	var ae interface{ StatusCode() int }
	_ = ae
	if !strings.Contains(err.Error(), "not available") {
		t.Fatalf("error = %v", err)
	}
}

func TestRemoveWhileInstallingIs409(t *testing.T) {
	release := make(chan struct{})
	in := &fakeInstaller{supported: true, install: func(ctx context.Context, report func(dservice.ComputerInstallProgress)) error {
		<-release
		return nil
	}}
	a, _, _, _ := newApp(t, in, &Settings{Enabled: true, Pace: "natural"}, nil, nil)
	if err := a.Install(context.Background()); err != nil {
		t.Fatalf("Install: %v", err)
	}
	time.Sleep(20 * time.Millisecond)
	if err := a.Remove(context.Background()); err == nil {
		t.Fatal("Remove succeeded while install runs")
	}
	close(release)
}

func TestRemoveClearsEnabled(t *testing.T) {
	in := &fakeInstaller{supported: true, version: "0.5.2", command: "bin/mercury-optimus"}
	settings := &Settings{Enabled: true, Pace: "natural", Overlay: true}
	a, _, _, enabled := newApp(t, in, settings, nil, nil)
	if err := a.Remove(context.Background()); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if !in.removed {
		t.Fatal("installer.Remove not called")
	}
	if *enabled {
		t.Fatal("computer.enabled still true after Remove")
	}
}

func TestContributedOnlyWhenInstalledAndEnabled(t *testing.T) {
	in := &fakeInstaller{supported: true, version: "", command: "bin/mercury-optimus"}
	settings := &Settings{Enabled: true, Pace: "fast", Overlay: false}
	a, _, _, _ := newApp(t, in, settings, nil, nil)
	got, err := a.Contributed(context.Background())
	if err != nil {
		t.Fatalf("Contributed: %v", err)
	}
	if len(got) != 0 {
		t.Fatal("Contributed returned a server with nothing installed")
	}
	in.version = "0.5.2"
	settings.Enabled = false
	got, err = a.Contributed(context.Background())
	if err != nil {
		t.Fatalf("Contributed: %v", err)
	}
	if len(got) != 0 {
		t.Fatal("Contributed returned a server while disabled")
	}
	settings.Enabled = true
	got, err = a.Contributed(context.Background())
	if err != nil {
		t.Fatalf("Contributed: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("Contributed returned %d servers, want 1", len(got))
	}
	s := got[0]
	if s.Name() != "computer" {
		t.Fatalf("server name = %q", s.Name())
	}
	if !s.Enabled() {
		t.Fatal("contributed server not enabled")
	}
	wantCommand := "/data/computer/optimus/0.5.2/bin/mercury-optimus"
	if s.Command() != wantCommand {
		t.Fatalf("command = %q, want %q", s.Command(), wantCommand)
	}
	env := s.Env()
	var settingsJSON map[string]any
	if err := json.Unmarshal([]byte(env["MERCURY_PLUGIN_SETTINGS"]), &settingsJSON); err != nil {
		t.Fatalf("MERCURY_PLUGIN_SETTINGS not JSON: %v", err)
	}
	if settingsJSON["allowControl"] != true || settingsJSON["mode"] != "chat" || settingsJSON["pace"] != "fast" || settingsJSON["showOverlay"] != false {
		t.Fatalf("MERCURY_PLUGIN_SETTINGS = %v", settingsJSON)
	}
}

func TestStatusFields(t *testing.T) {
	in := &fakeInstaller{supported: true}
	a, _, _, _ := newApp(t, in, &Settings{Pace: "natural", Overlay: true}, nil, nil)
	st, err := a.Status(context.Background())
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if st.InstalledVersion != "" || st.UpdateAvailable || st.Runtime.Connected || st.Readiness != (Readiness{}) {
		t.Fatalf("not-installed status wrong: %+v", st)
	}
	if st.PinnedVersion != "0.5.2" || st.Pace != "natural" || !st.Overlay || st.Licence.Name != "MIT" {
		t.Fatalf("status fields wrong: %+v", st)
	}

	in.version = "0.4.0"
	in.command = "bin/mercury-optimus"
	rt := &RuntimeStatus{Connected: true, Tools: 6}
	a2, _, _, _ := newApp(t, in, &Settings{Enabled: true, Pace: "natural", Overlay: true}, rt, func(ctx context.Context, tool string, args map[string]any) (string, error) {
		return "Linux (X11): ready", nil
	})
	st2, err := a2.Status(context.Background())
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if !st2.UpdateAvailable || st2.InstalledVersion != "0.4.0" || !st2.Runtime.Connected || st2.Runtime.Tools != 6 {
		t.Fatalf("installed status wrong: %+v", st2)
	}
	if !st2.Readiness.Checked || !st2.Readiness.Ready || st2.Readiness.Text != "Linux (X11): ready" {
		t.Fatalf("readiness wrong: %+v", st2.Readiness)
	}
}

func TestReadinessProbe(t *testing.T) {
	in := &fakeInstaller{supported: true, version: "0.5.2", command: "bin/mercury-optimus"}
	rt := &RuntimeStatus{Connected: true, Tools: 6}

	t.Run("look FAILED marks not ready and skips permissions", func(t *testing.T) {
		var calls []string
		a, _, _, _ := newApp(t, in, &Settings{Enabled: true}, rt, func(ctx context.Context, tool string, args map[string]any) (string, error) {
			calls = append(calls, tool)
			if tool == "look" {
				return "FAILED: can't take a screenshot: Connection closed, error during parsing display string", nil
			}
			return "should not be called", nil
		})
		st, err := a.Status(context.Background())
		if err != nil {
			t.Fatalf("Status: %v", err)
		}
		want := "FAILED: can't take a screenshot: Connection closed, error during parsing display string"
		if !st.Readiness.Checked || st.Readiness.Ready || st.Readiness.Text != want {
			t.Fatalf("readiness = %+v, want checked not-ready %q", st.Readiness, want)
		}
		if len(calls) != 1 || calls[0] != "look" {
			t.Fatalf("tool calls = %v, want only look", calls)
		}
	})

	t.Run("look error marks not ready", func(t *testing.T) {
		a, _, _, _ := newApp(t, in, &Settings{Enabled: true}, rt, func(ctx context.Context, tool string, args map[string]any) (string, error) {
			return "", context.DeadlineExceeded
		})
		st, err := a.Status(context.Background())
		if err != nil {
			t.Fatalf("Status: %v", err)
		}
		if !st.Readiness.Checked || st.Readiness.Ready || st.Readiness.Text == "" {
			t.Fatalf("readiness = %+v, want checked not-ready with the error", st.Readiness)
		}
	})

	t.Run("look ok then permissions ok marks ready", func(t *testing.T) {
		var calls []string
		var lookArgs, permArgs map[string]any
		a, _, _, _ := newApp(t, in, &Settings{Enabled: true}, rt, func(ctx context.Context, tool string, args map[string]any) (string, error) {
			calls = append(calls, tool)
			if tool == "look" {
				lookArgs = args
				return "Display 1 of 1, screenshot skipped.", nil
			}
			permArgs = args
			return "Linux (X11): ready", nil
		})
		st, err := a.Status(context.Background())
		if err != nil {
			t.Fatalf("Status: %v", err)
		}
		if !st.Readiness.Checked || !st.Readiness.Ready || st.Readiness.Text != "Linux (X11): ready" {
			t.Fatalf("readiness = %+v", st.Readiness)
		}
		if len(calls) != 2 || calls[0] != "look" || calls[1] != "permissions" {
			t.Fatalf("tool calls = %v, want look then permissions", calls)
		}
		wantLook := map[string]any{"mercury_screenshot": map[string]any{"include": false}}
		lj, _ := json.Marshal(lookArgs)
		wj, _ := json.Marshal(wantLook)
		if string(lj) != string(wj) {
			t.Fatalf("look args = %s, want %s", lj, wj)
		}
		if len(permArgs) != 0 {
			t.Fatalf("permissions args = %v, want {}", permArgs)
		}
	})
}

func TestRequestPermissions(t *testing.T) {
	in := &fakeInstaller{supported: true, version: "0.5.2", command: "bin/mercury-optimus"}
	var calls []string
	var gotArgs map[string]any
	a, _, _, _ := newApp(t, in, &Settings{Enabled: true, Pace: "natural"}, &RuntimeStatus{Connected: true}, func(ctx context.Context, tool string, args map[string]any) (string, error) {
		calls = append(calls, tool)
		if tool == "permissions" {
			gotArgs = args
		}
		return "asked", nil
	})
	r, err := a.RequestPermissions(context.Background())
	if err != nil {
		t.Fatalf("RequestPermissions: %v", err)
	}
	if r.Text != "asked" || !r.Ready || gotArgs["request"] != true {
		t.Fatalf("permissions call wrong: %+v args=%v", r, gotArgs)
	}
	if len(calls) != 2 || calls[0] != "look" || calls[1] != "permissions" {
		t.Fatalf("tool calls = %v, want the screen probe then permissions", calls)
	}

	a2, _, _, _ := newApp(t, in, &Settings{Enabled: true}, &RuntimeStatus{Connected: false}, nil)
	if _, err := a2.RequestPermissions(context.Background()); err == nil {
		t.Fatal("RequestPermissions succeeded while disconnected")
	}
}
