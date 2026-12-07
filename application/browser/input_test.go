package appbrowser

import (
	"context"
	"errors"
	"testing"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

type inputSession struct {
	fitSession
	reloads int
	stops   int
	pasted  []dservice.PastedFile
}

func (s *inputSession) Reload(context.Context) error { s.reloads++; return nil }
func (s *inputSession) StopLoading(context.Context) error {
	s.stops++
	return nil
}
func (s *inputSession) PasteFiles(_ context.Context, files []dservice.PastedFile) error {
	s.pasted = append(s.pasted, files...)
	return nil
}

// Reload, stop, and file paste are viewer inputs like back/forward: the
// driver reaches the session, everyone else gets the same refusal.
func TestDriveReloadStopAndPasteFilesNeedTheLease(t *testing.T) {
	s := &inputSession{fitSession: fitSession{lease: dservice.BrowserLease{Controller: "v1"}}}
	app := &App{}
	files := []dservice.PastedFile{{Name: "a.png", Mime: "image/png", Data: []byte{1}}}
	for _, in := range []Input{{Type: "reload"}, {Type: "stop"}, {Type: "paste_files", Files: files}} {
		if _, err := app.drive(context.Background(), "c1", s, "v1", in); err != nil {
			t.Fatalf("%s: %v", in.Type, err)
		}
	}
	if s.reloads != 1 || s.stops != 1 || len(s.pasted) != 1 {
		t.Fatalf("reloads %d stops %d pasted %d", s.reloads, s.stops, len(s.pasted))
	}
	for _, in := range []Input{{Type: "reload"}, {Type: "stop"}, {Type: "paste_files", Files: files}} {
		_, err := app.drive(context.Background(), "c1", s, "v2", in)
		if !errors.Is(err, ErrNotDriving) {
			t.Fatalf("%s without the lease: %v", in.Type, err)
		}
	}
	if s.reloads != 1 || s.stops != 1 || len(s.pasted) != 1 {
		t.Fatalf("a non-driver reached the session: reloads %d stops %d pasted %d", s.reloads, s.stops, len(s.pasted))
	}
}
