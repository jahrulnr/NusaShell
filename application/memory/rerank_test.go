package appmemory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// reranker records what a recall sends it and answers with answer.
type reranker struct {
	calls  int
	query  string
	docs   []string
	within time.Duration // time left on the call's context when it was asked
	answer func(docs []string) ([]float64, error)
}

func (r *reranker) Rerank(ctx context.Context, query string, docs []string) ([]float64, error) {
	r.calls++
	r.query, r.docs = query, docs
	if d, ok := ctx.Deadline(); ok {
		r.within = time.Until(d)
	}
	return r.answer(docs)
}

// scoreBy answers each document the score its memory's name maps to; a name
// not in the map scores zero.
func scoreBy(scores map[string]float64) func([]string) ([]float64, error) {
	return func(docs []string) ([]float64, error) {
		out := make([]float64, len(docs))
		for i, d := range docs {
			out[i] = scores[nameOf(d)]
		}
		return out, nil
	}
}

// nameOf reads a memory's name back from its document, which opens "name: ".
func nameOf(doc string) string {
	name, _, _ := strings.Cut(doc, ":")
	return name
}

// sentNames lists the memories a reranker was sent, sorted.
func sentNames(r *reranker) []string {
	out := make([]string, len(r.docs))
	for i, d := range r.docs {
		out[i] = nameOf(d)
	}
	slices.Sort(out)
	return out
}

// names lists a recall's memory names, in order.
func names(res RecallResult) []string {
	out := make([]string, len(res.Memories))
	for i, m := range res.Memories {
		out[i] = m.Name
	}
	return out
}

// ranked renders a recall's answer as name:score, in order.
func ranked(res RecallResult) []string {
	out := make([]string, len(res.Memories))
	for i, m := range res.Memories {
		out[i] = fmt.Sprintf("%s:%g", m.Name, m.Score)
	}
	return out
}

// withReranker is setup with rr wired in; nil leaves recall on the search order.
func withReranker(t *testing.T, rr Reranker) *App {
	t.Helper()
	app, _, _ := setup(t, nil)
	app.rerank = rr
	return app
}

// shortlistApp holds three project memories that all match "deploy" equally,
// saved an hour apart: the search breaks that tie by recency, so the search
// order is fixed rather than left to map iteration.
func shortlistApp(t *testing.T, rr Reranker) *App {
	t.Helper()
	app := withReranker(t, rr)
	base := app.now()
	for i, n := range []string{"alpha", "beta", "gamma"} {
		at := base.Add(time.Duration(i) * time.Hour)
		app.now = func() time.Time { return at }
		if _, err := app.Save(context.Background(), "c_web", SaveInput{Name: n, Type: "project", Description: "deploy notes", Body: "how we deploy " + n}); err != nil {
			t.Fatal(err)
		}
	}
	app.now = func() time.Time { return base }
	return app
}

// The reranker reorders the shortlist by its scores, and recall reports those
// scores. Equal scores keep the search order.
func TestRecallRerankOrdersTheShortlist(t *testing.T) {
	ctx := context.Background()
	want, err := shortlistApp(t, nil).Recall(ctx, "c_web", RecallInput{Query: "deploy"})
	if err != nil || len(want.Memories) != 3 {
		t.Fatalf("search order: %v %v", ranked(want), err)
	}

	rr := &reranker{answer: scoreBy(map[string]float64{"alpha": 0.2, "beta": 0.9, "gamma": 0.5})}
	got, err := shortlistApp(t, rr).Recall(ctx, "c_web", RecallInput{Query: "deploy"})
	if err != nil || rr.calls != 1 || !slices.Equal(ranked(got), []string{"beta:0.9", "gamma:0.5", "alpha:0.2"}) {
		t.Fatalf("reranked: %v %v, calls %d", ranked(got), err, rr.calls)
	}
	if rr.query != "deploy" || len(rr.docs) != 3 {
		t.Fatalf("sent %q with %d documents", rr.query, len(rr.docs))
	}

	tie := &reranker{answer: scoreBy(nil)}
	same, err := shortlistApp(t, tie).Recall(ctx, "c_web", RecallInput{Query: "deploy"})
	if err != nil || !slices.Equal(names(same), names(want)) {
		t.Fatalf("ties: %v, want the search order %v (%v)", names(same), names(want), err)
	}
}

// A type or stale filter drops a match before the reranker sees it, as it
// drops the match from the answer.
func TestRecallRerankSeesOnlyEligibleMemories(t *testing.T) {
	ctx := context.Background()
	rr := &reranker{answer: scoreBy(nil)}
	app := withReranker(t, rr)
	save := func(name, typ string) {
		t.Helper()
		if _, err := app.Save(ctx, "c_web", SaveInput{Name: name, Type: typ, Description: "deploy notes", Body: "deploy " + name}); err != nil {
			t.Fatal(err)
		}
	}
	save("keep-a", "project")
	save("keep-b", "project")
	save("stale-one", "project")
	save("feedback-one", "feedback")
	if _, err := app.Mark(ctx, "c_web", "stale-one", "", "", "stale", "replaced by keep-a"); err != nil {
		t.Fatal(err)
	}

	res, err := app.Recall(ctx, "c_web", RecallInput{Query: "deploy", Type: "project"})
	answered := names(res)
	slices.Sort(answered)
	if err != nil || !slices.Equal(sentNames(rr), []string{"keep-a", "keep-b"}) || !slices.Equal(answered, []string{"keep-a", "keep-b"}) {
		t.Fatalf("project recall sent %v and answered %v (%v)", sentNames(rr), answered, err)
	}

	rr.docs = nil
	res, err = app.Recall(ctx, "c_web", RecallInput{Query: "deploy", Type: "project", IncludeStale: true})
	if err != nil || !slices.Equal(sentNames(rr), []string{"keep-a", "keep-b", "stale-one"}) {
		t.Fatalf("include stale sent %v and answered %v (%v)", sentNames(rr), names(res), err)
	}
}

// Whenever the reranker fails or answers what cannot be applied, recall keeps
// the search order and its scores.
func TestRecallRerankFallsBackToTheSearchOrder(t *testing.T) {
	ctx := context.Background()
	want, err := shortlistApp(t, nil).Recall(ctx, "c_web", RecallInput{Query: "deploy"})
	if err != nil || len(want.Memories) != 3 {
		t.Fatalf("search order: %v %v", ranked(want), err)
	}
	for name, answer := range map[string]func([]string) ([]float64, error){
		"error": func([]string) ([]float64, error) { return nil, errors.New("upstream down") },
		"off":   func([]string) ([]float64, error) { return nil, nil },
		"short": func(docs []string) ([]float64, error) { return make([]float64, len(docs)-1), nil },
	} {
		t.Run(name, func(t *testing.T) {
			got, err := shortlistApp(t, &reranker{answer: answer}).Recall(ctx, "c_web", RecallInput{Query: "deploy"})
			if err != nil || !slices.Equal(ranked(got), ranked(want)) {
				t.Fatalf("got %v (%v), want the search order %v", ranked(got), err, ranked(want))
			}
		})
	}
}

// A finite score too large to scale to two places is reported as given, so the
// answer still encodes: an infinity would fail the whole recall.
func TestRecallRerankReportsHugeScoresAsGiven(t *testing.T) {
	rr := &reranker{answer: scoreBy(map[string]float64{"alpha": 1e308, "beta": 1, "gamma": 0.5})}
	res, err := shortlistApp(t, rr).Recall(context.Background(), "c_web", RecallInput{Query: "deploy"})
	if err != nil || !slices.Equal(ranked(res), []string{"alpha:1e+308", "beta:1", "gamma:0.5"}) {
		t.Fatalf("huge score: %v (%v)", ranked(res), err)
	}
	if _, err := json.Marshal(res); err != nil {
		t.Fatalf("answer does not encode: %v", err)
	}
}

// The rerank call is bounded: its context has a deadline no further off than
// rerankTimeout.
func TestRecallRerankIsBoundedInTime(t *testing.T) {
	rr := &reranker{answer: scoreBy(nil)}
	if _, err := shortlistApp(t, rr).Recall(context.Background(), "c_web", RecallInput{Query: "deploy"}); err != nil {
		t.Fatal(err)
	}
	if rr.calls != 1 || rr.within <= 0 || rr.within > rerankTimeout {
		t.Fatalf("calls %d, time left %v; want one call with at most %v", rr.calls, rr.within, rerankTimeout)
	}
}

// A memory deleted while a recall's rerank runs is not written back: the
// answer still carries the snapshot it read, but the row stays gone.
func TestRecallDoesNotResurrectADeletedMemory(t *testing.T) {
	ctx := context.Background()
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	rr := &reranker{answer: func(docs []string) ([]float64, error) {
		once.Do(func() { close(entered) })
		<-release
		return scoreBy(nil)(docs)
	}}
	app := shortlistApp(t, rr)
	m, err := app.repo.FindByName(ctx, valueobject.GlobalMemoryScope(), valueobject.LocalMemoryMachine(), "alpha")
	if err != nil {
		t.Fatal(err)
	}
	type outcome struct {
		res RecallResult
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		res, err := app.Recall(ctx, "c_web", RecallInput{Query: "deploy"})
		done <- outcome{res, err}
	}()
	<-entered
	if err := app.repo.Delete(ctx, m.ID()); err != nil {
		t.Fatal(err)
	}
	close(release)
	got := <-done
	if got.err != nil || !slices.Contains(names(got.res), "alpha") {
		t.Fatalf("recall = %v %v", names(got.res), got.err)
	}
	if _, err := app.repo.Get(ctx, m.ID()); code(err) != 404 {
		t.Fatalf("deleted memory resurrected: %v", err)
	}
}

// Only a query over several matches reranks: naming, the index, saving, and a
// query that leaves one match send nothing.
func TestOnlyAQueryReranks(t *testing.T) {
	ctx := context.Background()
	rr := &reranker{answer: scoreBy(nil)}
	app := shortlistApp(t, rr)
	if _, err := app.Recall(ctx, "c_web", RecallInput{Query: "deploy"}); err != nil || rr.calls != 1 {
		t.Fatalf("a query over several matches: calls %d, %v", rr.calls, err)
	}
	if _, err := app.Recall(ctx, "c_web", RecallInput{Names: []string{"alpha"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Recall(ctx, "c_web", RecallInput{}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Save(ctx, "c_web", SaveInput{Name: "delta", Type: "project", Description: "deploy notes", Body: "deploy delta"}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Recall(ctx, "c_web", RecallInput{Query: "alpha"}); err != nil {
		t.Fatal(err)
	}
	if rr.calls != 1 {
		t.Fatalf("calls = %d, want only the one query over several matches", rr.calls)
	}
}
