package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/chromedp/cdproto/page"
	cdpruntime "github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/service/browser/pagescript"
)

// markWait bounds one mark: hit test, descriptor, paint, and capture.
const markWait = 20 * time.Second

// pickObject hit-tests a viewport point; "" is a point with no element.
// The object may live in a frame's context; calls on its id run there.
func pickObject(c context.Context, x, y float64) (cdpruntime.RemoteObjectID, error) {
	res, err := chromedp.Call(c, cdpruntime.Evaluate, cdpruntime.EvaluateParams{
		Expression: fmt.Sprintf("(%s)(%g,%g)", pagescript.AnnotatePick, x, y)})
	if err != nil {
		return "", err
	}
	if res.ExceptionDetails != nil {
		return "", errors.New(res.ExceptionDetails.Text)
	}
	if res.Result == nil {
		return "", nil
	}
	return res.Result.ObjectID, nil
}

// describe runs the descriptor extractor on a picked element; nil raw is
// an element the extractor refused.
func describe(c context.Context, obj cdpruntime.RemoteObjectID) (json.RawMessage, error) {
	res, err := chromedp.Call(c, cdpruntime.CallFunctionOn, cdpruntime.CallFunctionOnParams{
		FunctionDeclaration: pagescript.AnnotateDescriptor, ObjectID: obj, ReturnByValue: new(true)})
	if err != nil {
		return nil, err
	}
	if res.ExceptionDetails != nil {
		return nil, errors.New(res.ExceptionDetails.Text)
	}
	if res.Result == nil {
		return nil, nil
	}
	var probe struct{ Missed bool }
	if json.Unmarshal(res.Result.Value, &probe) != nil || probe.Missed {
		return nil, nil
	}
	return res.Result.Value, nil
}

// PreviewAnnotate never queues behind a mark in flight.
func (s *Session) PreviewAnnotate(ctx context.Context, x, y float64) (dservice.BrowserMarkPreview, error) {
	if s.annotating.Load() {
		return dservice.BrowserMarkPreview{Skipped: true}, nil
	}
	c, cancel := s.call(ctx, 5*time.Second)
	defer cancel()
	obj, err := pickObject(c, x, y)
	if err != nil {
		return dservice.BrowserMarkPreview{}, s.fail(err)
	}
	if obj == "" {
		return dservice.BrowserMarkPreview{Missed: true}, nil
	}
	raw, err := describe(c, obj)
	if err != nil {
		return dservice.BrowserMarkPreview{}, s.fail(err)
	}
	if raw == nil {
		return dservice.BrowserMarkPreview{Missed: true}, nil
	}
	var d valueobject.AnnotationDescriptor
	if err := json.Unmarshal(raw, &d); err != nil {
		return dservice.BrowserMarkPreview{}, fmt.Errorf("annotate preview: %w", err)
	}
	return dservice.BrowserMarkPreview{Rect: &d.Rect, TagName: d.TagName, Name: d.Label(), Selector: d.Selector}, nil
}

// Annotate is hit test (elements) or page info (regions, pages), then the
// badge, a full-viewport capture — a clipped capture resizes the visual
// viewport for a moment and leaks a wrongly sized frame into the live
// view — and the badge removed again.
func (s *Session) Annotate(ctx context.Context, m dservice.BrowserMark) (valueobject.AnnotationDescriptor, []byte, error) {
	var d valueobject.AnnotationDescriptor
	if m.Kind == enum.AnnotationRegion && (m.Width <= 0 || m.Height <= 0) {
		return d, nil, apperror.New(400, "a region needs a positive width and height", nil)
	}
	if !s.annotating.CompareAndSwap(false, true) {
		return d, nil, apperror.New(409, "another mark is still being made", nil)
	}
	defer s.annotating.Store(false)
	c, cancel := s.call(ctx, markWait)
	defer cancel()
	marker := max(m.Marker, 1)
	var paint string
	switch m.Kind {
	case enum.AnnotationElement:
		obj, err := pickObject(c, m.X, m.Y)
		if err != nil {
			return d, nil, s.fail(err)
		}
		var raw json.RawMessage
		if obj != "" {
			if raw, err = describe(c, obj); err != nil {
				return d, nil, s.fail(err)
			}
		}
		if raw == nil {
			return d, nil, apperror.New(422, "no element at that point", nil)
		}
		if err := json.Unmarshal(raw, &d); err != nil {
			return d, nil, fmt.Errorf("annotate: %w", err)
		}
		d.Point = valueobject.AnnotationPoint{X: m.X, Y: m.Y}
		rect, _ := json.Marshal(d.Rect)
		paint = fmt.Sprintf("(%s)(%s,%d)", pagescript.AnnotateMarkerPaint, rect, marker)
	case enum.AnnotationRegion, enum.AnnotationPage:
		res, err := chromedp.Call(c, cdpruntime.Evaluate, cdpruntime.EvaluateParams{Expression: pagescript.AnnotatePageInfo, ReturnByValue: new(true)})
		if err != nil {
			return d, nil, s.fail(err)
		}
		if res.ExceptionDetails != nil || res.Result == nil {
			return d, nil, errors.New("annotate: the page info could not be read")
		}
		if err := json.Unmarshal(res.Result.Value, &d); err != nil {
			return d, nil, fmt.Errorf("annotate: %w", err)
		}
		rect := []byte("null")
		if m.Kind == enum.AnnotationRegion {
			// A region may sit a little outside the viewport; only absurd
			// magnitudes are clamped.
			const most = 16384
			d.Rect = valueobject.AnnotationRect{X: min(max(m.X, -most), most), Y: min(max(m.Y, -most), most),
				Width: min(m.Width, most), Height: min(m.Height, most)}
			rect, _ = json.Marshal(d.Rect)
		}
		paint = fmt.Sprintf("(%s)(%s,%d)", pagescript.AnnotateRegionPaint, rect, marker)
	default:
		return d, nil, apperror.New(400, "unknown annotation kind "+m.Kind.String(), nil)
	}
	d.Kind = m.Kind
	if _, err := chromedp.Call(c, cdpruntime.Evaluate, cdpruntime.EvaluateParams{Expression: paint, AwaitPromise: new(true)}); err != nil {
		s.log.Warn("annotation badge not painted; the screenshot is unmarked", "error", err)
	}
	shot, err := chromedp.Call(c, page.CaptureScreenshot, page.CaptureScreenshotParams{Format: page.CaptureScreenshotFormatPng})
	// Its own budget: the capture may have spent c's.
	s.removeBadge(context.WithoutCancel(ctx))
	if err != nil {
		return d, nil, s.fail(err)
	}
	return d, shot.Data, nil
}

// ClearAnnotate is best-effort. A mark in flight owns its badge, so a
// clear landing mid-mark is a no-op rather than stripping the badge
// between paint and capture.
func (s *Session) ClearAnnotate(ctx context.Context) {
	if !s.annotating.CompareAndSwap(false, true) {
		return
	}
	defer s.annotating.Store(false)
	s.removeBadge(ctx)
}

func (s *Session) removeBadge(ctx context.Context) {
	c, cancel := s.call(ctx, 5*time.Second)
	defer cancel()
	_, _ = chromedp.Call(c, cdpruntime.Evaluate, cdpruntime.EvaluateParams{Expression: pagescript.AnnotateMarkerRemove})
}
