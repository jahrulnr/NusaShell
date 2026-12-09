package apptelemetry

import (
	"context"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/system/serverlog"
)

// ServerLogView is one server-log page with the ring's envelope facts.
type ServerLogView struct {
	Entries   []serverlog.Entry
	Next      *uint64
	StartedAt time.Time
	Capacity  int
	Counts    serverlog.Counts
}

// ServerLog reads the retained server log through the ring.
func (a *App) ServerLog(_ context.Context, q serverlog.Query) (ServerLogView, error) {
	if a.ring == nil {
		return ServerLogView{}, apperror.New(503, "server log is unavailable", nil)
	}
	entries, next := a.ring.Entries(q)
	for i := range entries {
		entries[i].At = entries[i].At.In(a.zone)
		if entries[i].Attrs == nil {
			entries[i].Attrs = []serverlog.Attr{}
		}
	}
	return ServerLogView{
		Entries:   entries,
		Next:      next,
		StartedAt: a.ring.Started().In(a.zone),
		Capacity:  a.ring.Capacity(),
		Counts:    a.ring.Counts(),
	}, nil
}

// DiagnosticsView is one diagnostic-log page. Kinds carries the
// retained-kind counts only on the first page (no Before cursor);
// later pages leave it empty.
type DiagnosticsView struct {
	Entries []drepo.LogRecord
	Next    *time.Time
	Kinds   []drepo.LogKindCount
}

// Diagnostics reads the diagnostic log through the LogReader port.
func (a *App) Diagnostics(ctx context.Context, q drepo.LogQuery) (DiagnosticsView, error) {
	if a.logs == nil {
		return DiagnosticsView{}, apperror.New(503, "diagnostic log is unavailable", nil)
	}
	rows, err := a.logs.Read(ctx, q)
	if err != nil {
		return DiagnosticsView{}, err
	}
	view := DiagnosticsView{Entries: rows, Kinds: []drepo.LogKindCount{}}
	limit := q.Limit
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	if len(rows) == limit && len(rows) > 0 {
		next := rows[len(rows)-1].At
		view.Next = &next
	}
	if q.Before.IsZero() {
		kinds, err := a.logs.Kinds(ctx)
		if err != nil {
			return DiagnosticsView{}, err
		}
		if kinds == nil {
			kinds = []drepo.LogKindCount{}
		}
		view.Kinds = kinds
	}
	if view.Entries == nil {
		view.Entries = []drepo.LogRecord{}
	}
	return view, nil
}
