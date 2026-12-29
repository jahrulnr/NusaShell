package appbrowser

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// installerFake answers the install call with a scripted result.
type installerFake struct {
	dservice.BrowserInstaller
	err  error
	log  string
	path string
}

func (f installerFake) InstallOffer() dservice.BrowserInstallOffer {
	return dservice.BrowserInstallOffer{Platform: "linux/amd64"}
}

func (f installerFake) Install(_ context.Context, _ string, log io.Writer) (string, error) {
	if f.log != "" {
		_, _ = io.WriteString(log, f.log)
	}
	return f.path, f.err
}

// A method this host cannot run is refused with 409 browser_install_manual
// and the administrator's commands in the detail — not a failed-install
// result, which is a 200 with the log.
func TestInstallRefusesAMethodThatNeedsAnAdministrator(t *testing.T) {
	manual := &dservice.BrowserInstallManual{Commands: []string{"sudo apk add chromium"}}
	app := &App{}
	app.UseInstaller(installerFake{err: manual})
	_, err := app.Install(context.Background(), "pkg:apk")
	if err == nil {
		t.Fatal("a method needing an administrator must be refused")
	}
	ae := apperror.As(err)
	if ae.StatusCode() != 409 || ae.Code() != "browser_install_manual" {
		t.Fatalf("err = %v (status %d code %q), want 409 browser_install_manual", err, ae.StatusCode(), ae.Code())
	}
	if !strings.Contains(ae.Error(), "sudo apk add chromium") || !strings.Contains(ae.Error(), "needs an administrator") {
		t.Fatalf("detail = %q, want the commands named", ae.Error())
	}
}

// Any other failure stays a result: the UI shows the error beside the log.
func TestInstallFailureStaysAResult(t *testing.T) {
	app := &App{}
	app.UseInstaller(installerFake{err: errors.New("the install ran and failed"), log: "apt-get: no such package"})
	res, err := app.Install(context.Background(), "pkg:apt")
	if err != nil {
		t.Fatalf("a failed install is a result, not an error: %v", err)
	}
	if res.Error != "the install ran and failed" || !strings.Contains(res.Log, "no such package") {
		t.Fatalf("result = %+v", res)
	}
}
