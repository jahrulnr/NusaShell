// Package telemetry is the transport for the owner's telemetry pages:
// usage aggregations and the per-call listing over GET /api/telemetry.
// It parses and validates query params, calls the application, and
// renders camelCase JSON — every field present, empty lists as [],
// costUsd null when no call in the set was priced.
package telemetry

import (
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	apptelemetry "github.com/jahrulnr/nusashell/application/telemetry"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/system/serverlog"
)

// Service is the telemetry read the transport calls. *apptelemetry.App
// satisfies it.
type Service interface {
	Usage(ctx context.Context, rangeName string, f drepo.ModelCallFilter) (apptelemetry.UsageView, error)
	ModelsPage(ctx context.Context, rangeName, q string, offset, limit int) (apptelemetry.ModelsPageView, error)
	Calls(ctx context.Context, rangeName string, before int64, limit int, f drepo.ModelCallFilter) (apptelemetry.CallsView, error)
	ServerLog(ctx context.Context, q serverlog.Query) (apptelemetry.ServerLogView, error)
	Diagnostics(ctx context.Context, q drepo.LogQuery) (apptelemetry.DiagnosticsView, error)
	System(ctx context.Context) (apptelemetry.SystemView, error)
}

// Register mounts the telemetry routes under /api. A nil service
// registers nothing.
func Register(api *gin.RouterGroup, svc Service) {
	if svc == nil {
		return
	}
	api.GET("/telemetry/usage", func(c *gin.Context) {
		f, ok := filter(c, false)
		if !ok {
			return
		}
		view, err := svc.Usage(c.Request.Context(), c.Query("range"), f)
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		c.JSON(http.StatusOK, usageJSON(view))
	})
	api.GET("/telemetry/usage/models", func(c *gin.Context) {
		offset, limit, ok := modelsPageParams(c)
		if !ok {
			return
		}
		view, err := svc.ModelsPage(c.Request.Context(), c.Query("range"), c.Query("q"), offset, limit)
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		c.JSON(http.StatusOK, modelsPageJSON(view))
	})
	api.GET("/telemetry/calls", func(c *gin.Context) {
		f, ok := filter(c, true)
		if !ok {
			return
		}
		before, limit, ok := paging(c)
		if !ok {
			return
		}
		view, err := svc.Calls(c.Request.Context(), c.Query("range"), before, limit, f)
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		c.JSON(http.StatusOK, callsJSON(view))
	})
	api.GET("/telemetry/server-log", func(c *gin.Context) {
		q, ok := serverLogQuery(c)
		if !ok {
			return
		}
		view, err := svc.ServerLog(c.Request.Context(), q)
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		c.JSON(http.StatusOK, serverLogJSON(view))
	})
	api.GET("/telemetry/diagnostics", func(c *gin.Context) {
		q, ok := diagnosticsQuery(c)
		if !ok {
			return
		}
		view, err := svc.Diagnostics(c.Request.Context(), q)
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		c.JSON(http.StatusOK, diagnosticsJSON(view))
	})
	api.GET("/telemetry/system", func(c *gin.Context) {
		view, err := svc.System(c.Request.Context())
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		c.JSON(http.StatusOK, systemJSON(view))
	})
}

// serverLogQuery reads and validates the server-log params. The level
// default is debug (everything the ring holds); before is a Seq cursor.
func serverLogQuery(c *gin.Context) (serverlog.Query, bool) {
	q := serverlog.Query{MinLevel: slog.LevelDebug, Text: c.Query("q")}
	switch strings.ToLower(c.Query("level")) {
	case "", "debug":
	case "info":
		q.MinLevel = slog.LevelInfo
	case "warn":
		q.MinLevel = slog.LevelWarn
	case "error":
		q.MinLevel = slog.LevelError
	default:
		transport.RespondError(c, apperror.New(400, "level must be debug, info, warn or error", nil))
		return q, false
	}
	if raw := c.Query("before"); raw != "" {
		v, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			transport.RespondError(c, apperror.New(400, "before must be a non-negative integer", nil))
			return q, false
		}
		q.Before = v
	}
	if raw := c.Query("limit"); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 1 {
			transport.RespondError(c, apperror.New(400, "limit must be a positive integer", nil))
			return q, false
		}
		q.Limit = v
	}
	return q, true
}

// diagnosticsQuery reads and validates the diagnostics params. before
// is an RFC3339Nano timestamp cursor (RFC3339 accepted too).
func diagnosticsQuery(c *gin.Context) (drepo.LogQuery, bool) {
	q := drepo.LogQuery{Kind: c.Query("kind"), Text: c.Query("q")}
	if raw := c.Query("before"); raw != "" {
		before, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			before, err = time.Parse(time.RFC3339, raw)
		}
		if err != nil {
			transport.RespondError(c, apperror.New(400, "before must be an RFC3339 timestamp", nil))
			return q, false
		}
		q.Before = before
	}
	if raw := c.Query("limit"); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 1 {
			transport.RespondError(c, apperror.New(400, "limit must be a positive integer", nil))
			return q, false
		}
		q.Limit = v
	}
	return q, true
}

func serverLogJSON(view apptelemetry.ServerLogView) map[string]any {
	entries := make([]map[string]any, 0, len(view.Entries))
	for _, e := range view.Entries {
		attrs := make([]map[string]any, 0, len(e.Attrs))
		for _, a := range e.Attrs {
			attrs = append(attrs, map[string]any{"key": a.Key, "value": a.Value})
		}
		entries = append(entries, map[string]any{
			"seq":     e.Seq,
			"at":      e.At.Format(time.RFC3339Nano),
			"level":   e.Level.String(),
			"message": e.Message,
			"attrs":   attrs,
		})
	}
	var next any
	if view.Next != nil {
		next = *view.Next
	}
	var started any
	if !view.StartedAt.IsZero() {
		started = view.StartedAt.Format(time.RFC3339Nano)
	}
	return map[string]any{
		"entries":   entries,
		"next":      next,
		"startedAt": started,
		"capacity":  view.Capacity,
		"counts": map[string]any{
			"debug": view.Counts.Debug,
			"info":  view.Counts.Info,
			"warn":  view.Counts.Warn,
			"error": view.Counts.Error,
		},
	}
}

func diagnosticsJSON(view apptelemetry.DiagnosticsView) map[string]any {
	entries := make([]map[string]any, 0, len(view.Entries))
	for _, e := range view.Entries {
		data := e.Data
		if len(data) == 0 {
			data = json.RawMessage("null")
		}
		entries = append(entries, map[string]any{
			"at":   e.At.Format(time.RFC3339Nano),
			"kind": e.Kind,
			"data": data,
		})
	}
	kinds := make([]map[string]any, 0, len(view.Kinds))
	for _, k := range view.Kinds {
		kinds = append(kinds, map[string]any{"kind": k.Kind, "count": k.Count})
	}
	var next any
	if view.Next != nil {
		next = view.Next.Format(time.RFC3339Nano)
	}
	return map[string]any{
		"entries": entries,
		"next":    next,
		"kinds":   kinds,
	}
}

func systemJSON(view apptelemetry.SystemView) map[string]any {
	storage := make([]map[string]any, 0, len(view.Storage))
	for _, p := range view.Storage {
		storage = append(storage, map[string]any{
			"name": p.Name, "bytes": p.Bytes, "files": p.Files,
		})
	}
	var lastGC any
	if view.NumGC > 0 {
		lastGC = view.LastGC.Format(time.RFC3339)
	}
	uptime := int64(0)
	if !view.StartedAt.IsZero() {
		uptime = max(int64(view.MeasuredAt.Sub(view.StartedAt).Seconds()), 0)
	}
	return map[string]any{
		"version":      view.Version,
		"goVersion":    view.GoVersion,
		"os":           view.OS,
		"arch":         view.Arch,
		"pid":          view.PID,
		"startedAt":    view.StartedAt.Format(time.RFC3339),
		"uptimeSec":    uptime,
		"goroutines":   view.Goroutines,
		"heapAlloc":    view.HeapAlloc,
		"heapInuse":    view.HeapInuse,
		"sys":          view.Sys,
		"numGc":        view.NumGC,
		"lastGc":       lastGC,
		"pauseTotalMs": view.PauseTotal.Milliseconds(),
		"storageDir":   view.StorageDir,
		"storageTotal": view.StorageTotal,
		"storage":      storage,
		"measuredAt":   view.MeasuredAt.Format(time.RFC3339),
	}
}

// filter reads and validates the shared filter params. On a bad value it
// writes the 400 and answers ok=false.
func filter(c *gin.Context, withStatus bool) (drepo.ModelCallFilter, bool) {
	f := drepo.ModelCallFilter{
		RuntimeID:      c.Query("runtimeId"),
		Model:          c.Query("model"),
		ConversationID: c.Query("conversation"),
	}
	if raw := c.Query("runtime"); raw != "" {
		switch enum.Runtime(raw) {
		case enum.RuntimeHarness, enum.RuntimeAgent:
			f.Runtime = enum.Runtime(raw)
		default:
			transport.RespondError(c, apperror.New(400, "runtime must be harness or agent", nil))
			return f, false
		}
	}
	if raw := c.Query("purpose"); raw != "" {
		p, valid := enum.ParseCallPurpose(raw)
		if !valid {
			transport.RespondError(c, apperror.New(400, "purpose must be turn, compact, keepalive, title, hello, commit_message, enhance, memory, agent_search, guard, utility, image, video, speech, transcription, music, embedding, rerank or search", nil))
			return f, false
		}
		f.Purpose = p
	}
	if raw := c.Query("service"); raw != "" {
		s, valid := enum.ParseProviderService(raw)
		if !valid {
			transport.RespondError(c, apperror.New(400, "service must be unknown, openai_api, chatgpt_plan or other", nil))
			return f, false
		}
		f.Service = s
	}
	switch status := c.Query("status"); {
	case !withStatus || status == "":
	case status == "ok":
		ok := false
		f.Failed = &ok
	case status == "error":
		failed := true
		f.Failed = &failed
	default:
		transport.RespondError(c, apperror.New(400, "status must be ok or error", nil))
		return f, false
	}
	return f, true
}

// paging reads the calls page params: before (a call id cursor, 0 for
// the first page) and limit. Bad values are a 400.
func paging(c *gin.Context) (before int64, limit int, ok bool) {
	if raw := c.Query("before"); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v < 0 {
			transport.RespondError(c, apperror.New(400, "before must be a non-negative integer", nil))
			return 0, 0, false
		}
		before = v
	}
	if raw := c.Query("limit"); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 1 {
			transport.RespondError(c, apperror.New(400, "limit must be a positive integer", nil))
			return 0, 0, false
		}
		limit = v
	}
	return before, limit, true
}

// totalsJSON renders one UsageTotals as the shared T object: costUsd is
// null when no call in the set carried a price, durations are averages
// (0 when there is nothing to average).
func totalsJSON(t valueobject.UsageTotals) map[string]any {
	out := map[string]any{
		"requests":          t.Requests,
		"failed":            t.Failed,
		"input":             t.Input,
		"cacheRead":         t.CacheRead,
		"cacheWrite":        t.CacheWrite,
		"output":            t.Output,
		"pricedRequests":    t.Priced,
		"estimatedRequests": t.Estimated,
		"estimatedCostUsd":  t.EstimatedCostUSD,
		"images":            t.Images,
		"characters":        t.Characters,
		"seconds":           t.Seconds,
		"searches":          t.Searches,
		"avgDurationMs":     int64(0),
		"avgTtftMs":         int64(0),
	}
	if t.Priced > 0 {
		out["costUsd"] = t.CostUSD
	} else {
		out["costUsd"] = nil
	}
	if t.Requests > 0 {
		out["avgDurationMs"] = t.DurationMS / t.Requests
	}
	if t.TTFTCount > 0 {
		out["avgTtftMs"] = t.TTFTMS / t.TTFTCount
	}
	return out
}

func withTotals(base map[string]any, t valueobject.UsageTotals) map[string]any {
	maps.Copy(base, totalsJSON(t))
	return base
}

func usageJSON(view apptelemetry.UsageView) map[string]any {
	buckets := make([]string, 0, len(view.Buckets))
	for _, b := range view.Buckets {
		buckets = append(buckets, b.Format(time.RFC3339))
	}
	series := make([]map[string]any, 0, len(view.Series))
	for _, s := range view.Series {
		series = append(series, withTotals(map[string]any{
			"at":        s.Start.Format(time.RFC3339),
			"runtime":   string(s.Runtime),
			"runtimeId": s.RuntimeID,
			"model":     s.Model,
			"service":   s.Service.String(),
		}, s.UsageTotals))
	}
	models := make([]map[string]any, 0, len(view.Models))
	for _, m := range view.Models {
		models = append(models, withTotals(map[string]any{
			"runtime":   string(m.Runtime),
			"runtimeId": m.RuntimeID,
			"model":     m.Model,
			"service":   m.Service.String(),
		}, m.UsageTotals))
	}
	purposes := make([]map[string]any, 0, len(view.Purposes))
	for _, p := range view.Purposes {
		purposes = append(purposes, withTotals(map[string]any{
			"purpose": string(p.Purpose),
		}, p.UsageTotals))
	}
	threads := make([]map[string]any, 0, len(view.Threads))
	for _, t := range view.Threads {
		threads = append(threads, withTotals(map[string]any{
			"conversationId": t.ConversationID,
			"title":          t.Title,
			"deleted":        t.Deleted,
		}, t.UsageTotals))
	}
	bucketName := "day"
	if view.Bucket == time.Hour {
		bucketName = "hour"
	}
	out := map[string]any{
		"range":    view.Range,
		"from":     view.From.Format(time.RFC3339),
		"to":       view.To.Format(time.RFC3339),
		"bucket":   bucketName,
		"zone":     view.Zone,
		"buckets":  buckets,
		"totals":   totalsJSON(view.Totals),
		"previous": totalsJSON(view.Previous),
		"series":   series,
		"models":   models,
		"purposes": purposes,
		"threads":  threads,
	}
	if view.ModelsOther != nil {
		out["modelsOther"] = withTotals(map[string]any{
			"count": view.ModelsOther.Count,
		}, view.ModelsOther.UsageTotals)
	}
	return out
}

// modelsPageParams reads the models page's paging params: offset is a
// non-negative integer (default 0); limit defaults to the application's
// page bound and clamps above it — only a non-integer or a value below 1
// is a 400, unlike ParsePageParams which rejects over-max limits.
func modelsPageParams(c *gin.Context) (offset, limit int, ok bool) {
	if raw := c.Query("offset"); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 0 {
			transport.WriteProblem(c, 400, "invalid_argument", "offset must be a non-negative integer")
			return 0, 0, false
		}
		offset = v
	}
	if raw := c.Query("limit"); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 1 {
			transport.WriteProblem(c, 400, "invalid_argument", "limit must be a positive integer")
			return 0, 0, false
		}
		limit = v
	}
	return offset, limit, true
}

func modelsPageJSON(view apptelemetry.ModelsPageView) map[string]any {
	models := make([]map[string]any, 0, len(view.Models))
	for _, m := range view.Models {
		models = append(models, withTotals(map[string]any{
			"runtime":   string(m.Runtime),
			"runtimeId": m.RuntimeID,
			"model":     m.Model,
			"service":   m.Service.String(),
		}, m.UsageTotals))
	}
	return map[string]any{
		"data":   models,
		"total":  view.Total,
		"offset": view.Offset,
		"limit":  view.Limit,
	}
}

func callJSON(c apptelemetry.CallView) map[string]any {
	m := c.ModelCall
	var cost any
	if m.CostUSD != nil {
		cost = *m.CostUSD
	}
	return map[string]any{
		"id":              m.ID,
		"at":              m.At.Format(time.RFC3339),
		"conversationId":  m.ConversationID,
		"title":           c.Title,
		"deleted":         c.Deleted,
		"runtime":         string(m.Runtime),
		"runtimeId":       m.RuntimeID,
		"model":           m.Model,
		"service":         m.Service.String(),
		"purpose":         string(m.Purpose),
		"stream":          m.Stream,
		"failed":          m.Failed,
		"statusCode":      m.StatusCode,
		"errorKind":       m.ErrorKind,
		"error":           m.Error,
		"finishReason":    m.FinishReason,
		"input":           m.Input,
		"cacheRead":       m.CacheRead,
		"cacheWrite":      m.CacheWrite,
		"output":          m.Output,
		"mediaInput":      m.MediaInput,
		"images":          m.Units.Images,
		"characters":      m.Units.Characters,
		"seconds":         m.Units.Seconds,
		"searches":        m.Units.Searches,
		"resolution":      m.Resolution,
		"rawUsage":        m.RawUsage,
		"outputEstimated": m.OutputEstimated,
		"costUsd":         cost,
		"costEstimated":   m.CostEstimated,
		"durationMs":      m.DurationMS,
		"ttftMs":          m.TTFTMS,
		"modelMs":         m.ModelMS,
		"requestBytes":    m.RequestBytes,
		"messages":        m.Messages,
		"tools":           m.Tools,
		"toolSchemaBytes": m.ToolSchemaBytes,
	}
}

func callsJSON(view apptelemetry.CallsView) map[string]any {
	calls := make([]map[string]any, 0, len(view.Calls))
	for _, c := range view.Calls {
		calls = append(calls, callJSON(c))
	}
	var next any
	if view.Next != nil {
		next = *view.Next
	}
	return map[string]any{
		"calls": calls,
		"next":  next,
	}
}
