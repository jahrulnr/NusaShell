package apperror

import (
	"context"
	"errors"
	"log/slog"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/redact"
)

// LogHandler wraps next so an error attribute logs the cause chain an
// AppError keeps behind its public message. The frontend still sees only
// Message; the log sees why.
func LogHandler(next slog.Handler) slog.Handler {
	return logHandler{next: next}
}

type logHandler struct{ next slog.Handler }

func (h logHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

func (h logHandler) Handle(ctx context.Context, record slog.Record) error {
	out := slog.NewRecord(record.Time, record.Level, record.Message, record.PC)
	record.Attrs(func(a slog.Attr) bool {
		out.AddAttrs(withCause(a))
		return true
	})
	return h.next.Handle(ctx, out)
}

func (h logHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	mapped := make([]slog.Attr, len(attrs))
	for i, a := range attrs {
		mapped[i] = withCause(a)
	}
	return logHandler{next: h.next.WithAttrs(mapped)}
}

func (h logHandler) WithGroup(name string) slog.Handler {
	return logHandler{next: h.next.WithGroup(name)}
}

func withCause(a slog.Attr) slog.Attr {
	a.Value = a.Value.Resolve()
	switch a.Value.Kind() {
	case slog.KindGroup:
		group := a.Value.Group()
		mapped := make([]slog.Attr, len(group))
		for i, nested := range group {
			mapped[i] = withCause(nested)
		}
		a.Value = slog.GroupValue(mapped...)
	case slog.KindAny:
		if err, ok := a.Value.Any().(error); ok {
			return slog.String(a.Key, Chain(err))
		}
	}
	return a
}

// Chain renders err followed by every cause behind an AppError in its
// chain: "job failed ← panic: runtime error: index out of range". Cause
// text already rendered is not repeated — a %w wrapper repeats its inner
// text — and the walk stops after eight hops so a cyclic chain cannot
// write forever. The result is redacted because causes can carry provider
// bodies.
func Chain(err error) string {
	if err == nil {
		return ""
	}
	rendered := err.Error()
	current := err
	for range 8 {
		appErr, ok := errors.AsType[IAppError](current)
		if !ok || appErr.Unwrap() == nil {
			break
		}
		cause := appErr.Unwrap()
		text := cause.Error()
		if text != "" && !strings.Contains(rendered, text) {
			rendered += " ← " + text
		}
		current = cause
	}
	return redact.String(rendered)
}
