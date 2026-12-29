package appbrowser

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// UseAnnotations sets where marks made on the live page are kept: the
// screenshot as an upload, the mark as a pick a message can carry.
func (a *App) UseAnnotations(uploads drepo.Uploads, picks drepo.Picks) {
	a.uploads, a.picks = uploads, picks
}

// AnnotateInput is one mark the owner makes in the live view.
type AnnotateInput struct {
	Kind   string  `json:"kind"`
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
	Marker int     `json:"marker"`
}

// AnnotationPick is a mark ready for the composer.
type AnnotationPick struct {
	PickID     string                           `json:"pickId"`
	Marker     int                              `json:"marker"`
	Descriptor valueobject.AnnotationDescriptor `json:"descriptor"`
	Upload     string                           `json:"upload"`
}

// running is the thread's open session; marks never start one.
func (a *App) running(convID string) (dservice.BrowserSession, error) {
	s, ok := a.browser.Session(convID)
	if !ok {
		return nil, apperror.New(409, "the thread's browser is not open", nil)
	}
	return s, nil
}

// Annotate marks the live page and keeps the mark for the composer.
func (a *App) Annotate(ctx context.Context, convID string, in AnnotateInput) (AnnotationPick, error) {
	if a.uploads == nil || a.picks == nil {
		return AnnotationPick{}, apperror.New(503, "annotations unavailable", nil)
	}
	kind := enum.AnnotationElement
	if in.Kind != "" {
		k, ok := enum.ParseAnnotationKind(in.Kind)
		if !ok {
			return AnnotationPick{}, apperror.New(400, "unknown annotation kind "+in.Kind+"; try element, region, or page", nil)
		}
		kind = k
	}
	var d valueobject.AnnotationDescriptor
	var png []byte
	var err error
	if nb, ok := a.nativeLive(); ok {
		d, png, err = a.nativeAnnotate(ctx, convID, kind, in, nb)
	} else {
		var s dservice.BrowserSession
		s, err = a.running(convID)
		if err == nil {
			d, png, err = s.Annotate(ctx, dservice.BrowserMark{Kind: kind, X: in.X, Y: in.Y, Width: in.Width, Height: in.Height, Marker: max(in.Marker, 1)})
		}
	}
	if err != nil {
		return AnnotationPick{}, err
	}
	// The saved descriptor is an exit too: a document page's address and
	// title read as the file it shows, never the capability host.
	d.PageURL = a.PresentText(d.PageURL)
	d.Title = a.presentDocTitle(d.Title)
	marker := max(in.Marker, 1)
	upload, _, err := a.uploads.Save(ctx, kind.String()+"-"+strconv.Itoa(marker)+".png", "image/png", png)
	if err != nil {
		return AnnotationPick{}, err
	}
	p, err := a.picks.Save(ctx, valueobject.Pick{ConversationID: convID, Marker: marker, Descriptor: d, Upload: upload})
	if err != nil {
		return AnnotationPick{}, err
	}
	return AnnotationPick{PickID: p.ID, Marker: p.Marker, Descriptor: p.Descriptor, Upload: p.Upload}, nil
}

// Annotation resolves a mark by its pick id: the descriptor JSON and its
// marked screenshot. A pick made in another thread is a 404 like an
// unknown one; a lost screenshot degrades to a note, not a failure.
func (a *App) Annotation(ctx context.Context, convID, id string) (Result, error) {
	if a.picks == nil {
		return Result{}, apperror.New(503, "annotations unavailable", nil)
	}
	p, err := a.picks.Get(ctx, id)
	if apperror.As(err).StatusCode() == apperror.StatusNotFound || (err == nil && p.ConversationID != convID) {
		return Result{}, apperror.NewNotFoundError("annotation "+id, err)
	}
	if err != nil {
		return Result{}, err
	}
	out := Result{Text: jsonText(p.Descriptor)}
	var data []byte
	var mime string
	if a.uploads != nil {
		data, mime, _ = a.uploads.Read(ctx, p.Upload)
	}
	if data != nil {
		out.Image, out.ImageType = data, mime
	} else {
		out.Text += "\n\nscreenshot unavailable"
	}
	return out, nil
}

// PreviewAnnotate is the element under a hover point.
func (a *App) PreviewAnnotate(ctx context.Context, convID string, x, y float64) (dservice.BrowserMarkPreview, error) {
	if nb, ok := a.nativeLive(); ok {
		return a.nativeAnnotatePreview(ctx, convID, x, y, nb)
	}
	s, err := a.running(convID)
	if err != nil {
		return dservice.BrowserMarkPreview{}, err
	}
	return s.PreviewAnnotate(ctx, x, y)
}

// ClearAnnotate removes a badge left on the live page.
func (a *App) ClearAnnotate(ctx context.Context, convID string) {
	if nb, ok := a.nativeLive(); ok {
		a.nativeAnnotateClear(ctx, convID, nb)
		return
	}
	if s, ok := a.browser.Session(convID); ok {
		s.ClearAnnotate(ctx)
	}
}

// SetAnnotateMode arms or disarms the in-page pick listener on the
// room's current native tab — the mode the Desktop live view drives.
// Without a live lease the mode belongs to the chromedp view's own
// overlay, so the answer is a conflict; with a lease but no tab there
// is nowhere to install, the same 404 other tab calls answer. The
// route answers the status either way.
func (a *App) SetAnnotateMode(ctx context.Context, convID string, armed bool, theme string) (Result, error) {
	nb, ok := a.nativeLive()
	if !ok {
		return Result{}, apperror.New(http.StatusConflict,
			"annotate mode is driven by the live view outside Desktop", nil)
	}
	s, err := a.scripts()
	if err != nil {
		return Result{}, err
	}
	expr := s.Annotate.PickerOff
	if armed {
		if s.Annotate.Picker == nil {
			return Result{}, errors.New("the native annotate scripts are not wired")
		}
		expr = s.Annotate.Picker(theme)
	}
	if expr == "" {
		return Result{}, errors.New("the native annotate scripts are not wired")
	}
	_, cur, err := a.nativeTabs(ctx, convID, nb)
	if err != nil {
		return Result{}, err
	}
	if cur.ID == "" {
		return Result{}, errNativeNoTab
	}
	if _, err := a.nativeEval(ctx, convID, cur.ID, expr, nb); err != nil {
		return Result{}, err
	}
	a.mu.Lock()
	room := a.nativeRoomLocked(convID)
	room.annotateArmed = armed
	room.annotateTheme = theme
	a.mu.Unlock()
	return Result{Page: cur.Page}, nil
}

// nativeAnnotateWait bounds one native mark: describe, paint, and
// capture — the chromedp session's markWait, duplicated because the
// port exposes no constant.
const nativeAnnotateWait = 20 * time.Second

// nativeAnnotateScripts is the wired annotate program set, or the
// composition error when it was never injected.
func (a *App) nativeAnnotateScripts() (AnnotateScripts, error) {
	s, err := a.scripts()
	if err != nil {
		return AnnotateScripts{}, err
	}
	an := s.Annotate
	if an.DescribeAt == nil || an.PageInfo == "" || an.MarkerPaint == "" ||
		an.RegionPaint == "" || an.MarkerRemove == "" || an.PickerClear == "" ||
		an.ChromeHide == "" || an.ChromeShow == "" {
		return AnnotateScripts{}, errors.New("the native annotate scripts are not wired")
	}
	return an, nil
}

// nullJSON reports the evaluate answer "no value": the literal null the
// picker read, the merged describe, and the page info all use for
// absence.
func nullJSON(raw json.RawMessage) bool {
	return len(bytes.TrimSpace(raw)) == 0 || string(bytes.TrimSpace(raw)) == "null"
}

// annotateDescriptor decodes the merged describe's answer the way
// Session.describe does: null and {missed:true} are an absent element.
func annotateDescriptor(raw json.RawMessage) (valueobject.AnnotationDescriptor, bool, error) {
	var d valueobject.AnnotationDescriptor
	if nullJSON(raw) {
		return d, false, nil
	}
	var probe struct{ Missed bool }
	if err := json.Unmarshal(raw, &probe); err != nil || probe.Missed {
		return d, false, nil
	}
	if err := json.Unmarshal(raw, &d); err != nil {
		return d, false, err
	}
	return d, true, nil
}

// nativeAnnotate is Session.Annotate over the bridge, in its order:
// the room's mark guard, the hit-test describe (or page info), the
// picker's chrome hidden, the badge paint, a PNG capture, then the
// badge removed and the chrome shown again — the pick and image then
// store exactly like the chromedp path's.
func (a *App) nativeAnnotate(ctx context.Context, convID string, kind enum.AnnotationKind, in AnnotateInput, nb dservice.NativeBrowser) (valueobject.AnnotationDescriptor, []byte, error) {
	var d valueobject.AnnotationDescriptor
	if kind == enum.AnnotationRegion && (in.Width <= 0 || in.Height <= 0) {
		return d, nil, apperror.New(400, "a region needs a positive width and height", nil)
	}
	a.mu.Lock()
	room := a.nativeRoomLocked(convID)
	a.mu.Unlock()
	if !room.annotating.CompareAndSwap(false, true) {
		return d, nil, apperror.New(409, "another mark is still being made", nil)
	}
	defer room.annotating.Store(false)
	an, err := a.nativeAnnotateScripts()
	if err != nil {
		return d, nil, err
	}
	mctx, cancel := context.WithTimeout(ctx, nativeAnnotateWait)
	defer cancel()
	_, cur, err := a.nativeTabs(mctx, convID, nb)
	if err != nil {
		return d, nil, err
	}
	if cur.ID == "" {
		return d, nil, errNativeNoTab
	}
	marker := max(in.Marker, 1)
	var paint string
	switch kind {
	case enum.AnnotationElement:
		raw, err := a.nativeEval(mctx, convID, cur.ID, an.DescribeAt(in.X, in.Y), nb)
		if err != nil {
			return d, nil, err
		}
		dd, ok, derr := annotateDescriptor(raw)
		if derr != nil {
			return d, nil, fmt.Errorf("annotate: %w", derr)
		}
		if !ok {
			return d, nil, apperror.New(422, "no element at that point", nil)
		}
		d = dd
		d.Point = valueobject.AnnotationPoint{X: in.X, Y: in.Y}
		rect, _ := json.Marshal(d.Rect)
		paint = fmt.Sprintf("(%s)(%s,%d)", an.MarkerPaint, rect, marker)
	case enum.AnnotationRegion, enum.AnnotationPage:
		raw, err := a.nativeEval(mctx, convID, cur.ID, an.PageInfo, nb)
		if err != nil {
			return d, nil, err
		}
		if nullJSON(raw) {
			return d, nil, errors.New("annotate: the page info could not be read")
		}
		if err := json.Unmarshal(raw, &d); err != nil {
			return d, nil, fmt.Errorf("annotate: %w", err)
		}
		rect := []byte("null")
		if kind == enum.AnnotationRegion {
			// A region may sit a little outside the viewport; only
			// absurd magnitudes are clamped — the chromedp bound.
			const most = 16384
			d.Rect = valueobject.AnnotationRect{X: min(max(in.X, -most), most), Y: min(max(in.Y, -most), most),
				Width: min(in.Width, most), Height: min(in.Height, most)}
			rect, _ = json.Marshal(d.Rect)
		}
		paint = fmt.Sprintf("(%s)(%s,%d)", an.RegionPaint, rect, marker)
	default:
		return d, nil, apperror.New(400, "unknown annotation kind "+kind.String(), nil)
	}
	d.Kind = kind
	// The picker's card and outline are still open on the page. Unlike a
	// missing badge, a picture with them in it is wrong, so a failed hide
	// fails the mark.
	var img []byte
	_, err = a.nativeEval(mctx, convID, cur.ID, an.ChromeHide, nb)
	if err == nil {
		// The badge is cosmetic: a paint failure warns and the capture
		// still answers, as the chromedp path does.
		_, _ = a.nativeEval(mctx, convID, cur.ID, paint, nb)
		if img, _, err = nb.Screenshot(mctx, convID, cur.ID, "png"); err != nil {
			err = a.nativeDo(convID, cur.ID, err)
		}
	}
	// Its own budget: the capture may have spent mctx's, and the page gets
	// its card back even when the hide or the shot failed.
	rctx, rcancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer rcancel()
	_, _ = a.nativeEval(rctx, convID, cur.ID, an.MarkerRemove, nb)
	_, _ = a.nativeEval(rctx, convID, cur.ID, an.ChromeShow, nb)
	if err != nil {
		return d, nil, err
	}
	return d, img, nil
}

// nativeAnnotatePreview is Session.PreviewAnnotate over the bridge: the
// same merged describe, answered as the element under the point. A
// mark in flight skips the hover, never queues behind it.
func (a *App) nativeAnnotatePreview(ctx context.Context, convID string, x, y float64, nb dservice.NativeBrowser) (dservice.BrowserMarkPreview, error) {
	a.mu.Lock()
	busy := a.nativeRoomLocked(convID).annotating.Load()
	a.mu.Unlock()
	if busy {
		return dservice.BrowserMarkPreview{Skipped: true}, nil
	}
	an, err := a.nativeAnnotateScripts()
	if err != nil {
		return dservice.BrowserMarkPreview{}, err
	}
	pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, cur, err := a.nativeTabs(pctx, convID, nb)
	if err != nil {
		return dservice.BrowserMarkPreview{}, err
	}
	if cur.ID == "" {
		return dservice.BrowserMarkPreview{}, errNativeNoTab
	}
	raw, err := a.nativeEval(pctx, convID, cur.ID, an.DescribeAt(x, y), nb)
	if err != nil {
		return dservice.BrowserMarkPreview{}, err
	}
	d, ok, err := annotateDescriptor(raw)
	if err != nil {
		return dservice.BrowserMarkPreview{}, fmt.Errorf("annotate preview: %w", err)
	}
	if !ok {
		return dservice.BrowserMarkPreview{Missed: true}, nil
	}
	return dservice.BrowserMarkPreview{Rect: &d.Rect, TagName: d.TagName, Name: d.Label(), Selector: d.Selector}, nil
}

// nativeAnnotateClear is Session.ClearAnnotate over the bridge:
// best-effort, and a mark in flight owns its badge so a clear landing
// mid-mark is a no-op.
func (a *App) nativeAnnotateClear(ctx context.Context, convID string, nb dservice.NativeBrowser) {
	a.mu.Lock()
	room := a.nativeRoomLocked(convID)
	a.mu.Unlock()
	if !room.annotating.CompareAndSwap(false, true) {
		return
	}
	defer room.annotating.Store(false)
	an, err := a.nativeAnnotateScripts()
	if err != nil {
		return
	}
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, cur, err := a.nativeTabs(cctx, convID, nb)
	if err != nil || cur.ID == "" {
		return
	}
	// PickerClear consumes the recorded pick as well as the badge: a
	// pending comment's close and a disarm both land here, and either
	// way the picker's suppressed hover may draw again.
	_, _ = a.nativeEval(cctx, convID, cur.ID, an.PickerClear, nb)
}
