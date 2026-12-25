// Package boardsearch keeps an embedding index over live board tickets so
// board search can match by meaning as well as by words. The indexer embeds
// each ticket's "title\nbody" text into the vector store; writes reach it
// through the board use case's BoardIndexer seam, Run sweeps every live
// ticket once at startup, a coalesced worker drains tickets marked dirty
// by writes, and a periodic re-sweep retries tickets whose embed failed.
package boardsearch

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	applocalmodel "github.com/jahrulnr/nusashell/application/localmodel"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// embedBatch is how many tickets one embedding call carries.
const embedBatch = 32

// reindexInterval is how often the indexer re-checks for live tickets that
// still have no vector for the current model — the retry path for embeds
// that failed after their write was consumed.
const reindexInterval = 10 * time.Minute

// Indexer embeds board tickets into the vector store. Ticket writes reach
// it through Reindex and Drop; Run sweeps every live ticket once at startup,
// a worker keeps draining tickets marked dirty until ctx ends, and a
// periodic re-sweep retries whatever the embedder could not index.
type Indexer struct {
	store drepo.BoardVectorStore
	embed dservice.Embedder
	log   *slog.Logger
	now   func() time.Time

	mu     sync.Mutex
	model  string
	dirty  map[string]struct{}
	wake   chan struct{}
	runCtx context.Context
	done   <-chan struct{}
	once   sync.Once
}

func New(store drepo.BoardVectorStore, embed dservice.Embedder, log *slog.Logger) *Indexer {
	if log == nil {
		log = slog.Default()
	}
	return &Indexer{
		store: store, embed: embed, log: log, now: time.Now,
		dirty: map[string]struct{}{}, wake: make(chan struct{}, 1),
	}
}

// Reindex marks one ticket for re-embedding on the worker. The write that
// called it has already committed; a failed embed keeps the ticket dirty —
// pending for the next write's drain or the periodic re-sweep.
func (x *Indexer) Reindex(_ context.Context, ticketID string) {
	x.mu.Lock()
	x.dirty[ticketID] = struct{}{}
	x.mu.Unlock()
	select {
	case x.wake <- struct{}{}:
	default:
	}
	x.once.Do(func() { go x.loop() })
}

// Drop removes one ticket's vector — the ticket was archived or deleted.
func (x *Indexer) Drop(ctx context.Context, ticketID string) {
	ctx = context.WithoutCancel(ctx)
	x.mu.Lock()
	delete(x.dirty, ticketID)
	x.mu.Unlock()
	if err := x.store.DeleteBoardTicketVector(ctx, ticketID); err != nil {
		x.log.Warn("boardsearch: could not delete a vector", "ticket", ticketID, "err", err)
	}
}

// Meaning embeds the query on the embedding role and returns every live
// ticket's cosine similarity to it. model is "" when no embedding model is
// set; an error means the embed or the store failed and the caller reports
// meaning search as unavailable. The threshold and ordering are the
// caller's domain decision (BoardMeaningFilter).
func (x *Indexer) Meaning(ctx context.Context, projectID, query string) (string, []dservice.BoardMeaningHit, error) {
	// The query is the searching thread's words; the board's project is
	// the content declaration the local-models-only gate reads.
	ctx = dservice.WithContentOf(ctx, projectID)
	vecs, model, err := x.embed.Embed(ctx, []string{query}, dservice.EmbedQuery)
	if err != nil {
		return "", nil, err
	}
	if model == "" || len(vecs) != 1 {
		return "", nil, nil
	}
	x.setModel(model)
	rows, err := x.store.BoardTicketVectors(ctx, model, projectID)
	if err != nil {
		return model, nil, err
	}
	hits := make([]dservice.BoardMeaningHit, 0, len(rows))
	for _, r := range rows {
		hits = append(hits, dservice.BoardMeaningHit{TicketID: r.TicketID, Score: dservice.Cosine(vecs[0], r.Vector)})
	}
	return model, hits, nil
}

// Run sweeps every live ticket once, then keeps draining tickets marked
// dirty until ctx ends, and starts the periodic re-sweep. The sweep and
// each batch drop vectors of other models once, after the walks that
// could have written them.
func (x *Indexer) Run(ctx context.Context) {
	x.mu.Lock()
	x.runCtx = ctx
	x.done = ctx.Done()
	x.mu.Unlock()

	x.sweep(ctx)
	if model := x.currentModel(); model != "" {
		x.deleteStale(ctx, model)
	}
	x.once.Do(func() { go x.loop() })
	go x.resweep(ctx)
}

// resweep re-runs the startup sweep on a fixed cadence until ctx ends, so
// a ticket whose embed failed — or that was written while the embedder
// was down — is indexed once the embedder recovers, without waiting for
// its next write or a restart.
func (x *Indexer) resweep(ctx context.Context) {
	ticker := time.NewTicker(reindexInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			x.retrySweep(ctx)
		}
	}
}

// retrySweep gates the re-sweep on one count query: the sweep runs only
// when a live ticket has no vector for the current model. With no known
// model the sweep itself decides — it probe-embeds to learn one.
func (x *Indexer) retrySweep(ctx context.Context) {
	if model := x.currentModel(); model != "" {
		missing, err := x.store.UnindexedBoardTicketCount(ctx, model)
		if err != nil {
			x.log.Warn("boardsearch: could not count unindexed tickets", "err", err)
			return
		}
		if missing == 0 {
			return
		}
	}
	x.sweep(ctx)
	if model := x.currentModel(); model != "" {
		x.deleteStale(ctx, model)
	}
}

// sweep indexes every live ticket that has no vector for the current
// model. The first embed learns the model when the process has not seen
// one yet; its vector is reused when that ticket still needs one.
func (x *Indexer) sweep(ctx context.Context) {
	live, err := x.store.LiveBoardTickets(ctx)
	if err != nil {
		x.log.Warn("boardsearch: could not list tickets", "err", err)
		return
	}
	if len(live) == 0 {
		return
	}
	model := x.currentModel()
	var probe *drepo.BoardTicketVector
	if model == "" {
		// The probe learns the embedding model on one ticket's text. It
		// must be a ticket the gate admits: a switched-on project's ticket
		// under a cloud embedder refuses, so each project's first ticket
		// is tried in turn until one goes through.
		seen := map[string]bool{}
		for _, t := range live {
			if seen[t.ProjectID] {
				continue
			}
			seen[t.ProjectID] = true
			pctx := contentCtx(ctx, t.ProjectID)
			vecs, m, err := x.embed.Embed(pctx, []string{vectorText(t)}, dservice.EmbedDocument)
			if err != nil {
				if errors.Is(err, applocalmodel.ErrRefused) {
					continue
				}
				x.log.Warn("boardsearch: could not embed", "err", err)
				return
			}
			if m == "" {
				return
			}
			model = m
			x.setModel(model)
			if len(vecs) == 1 {
				probe = &drepo.BoardTicketVector{TicketID: t.ID, Model: m, Vector: vecs[0], UpdatedAt: x.now()}
			}
			break
		}
		if model == "" {
			return // every live project's first ticket refused — nothing admissible
		}
	}
	rows, err := x.store.BoardTicketVectors(ctx, model, "")
	if err != nil {
		x.log.Warn("boardsearch: could not read vectors", "err", err)
		return
	}
	have := make(map[string]bool, len(rows))
	for _, r := range rows {
		have[r.TicketID] = true
	}
	var pending []drepo.BoardTicketRef
	for _, t := range live {
		if !have[t.ID] {
			pending = append(pending, t)
		}
	}
	var fresh []drepo.BoardTicketVector
	if probe != nil {
		for i, t := range pending {
			if t.ID == probe.TicketID {
				fresh = append(fresh, *probe)
				pending = append(pending[:i], pending[i+1:]...)
				break
			}
		}
	}
	x.embedRefs(ctx, pending, &fresh)
	if len(fresh) > 0 {
		if err := x.store.PutBoardTicketVectors(ctx, fresh); err != nil {
			x.log.Warn("boardsearch: could not store vectors", "err", err)
		}
	}
}

func (x *Indexer) loop() {
	for {
		x.mu.Lock()
		done := x.done
		x.mu.Unlock()

		// The worker sleeps on wake, not on an empty dirty set: tickets
		// whose embed failed stay dirty for the next write's drain or the
		// periodic re-sweep, and must not spin the loop.
		select {
		case <-x.wake:
		case <-done:
			return
		}

		x.mu.Lock()
		if len(x.dirty) == 0 {
			x.mu.Unlock()
			continue
		}
		batch := x.dirty
		x.dirty = map[string]struct{}{}
		ctx := x.runCtx
		x.mu.Unlock()
		if ctx == nil {
			ctx = context.Background()
		}
		pending := x.indexDirty(ctx, batch)
		if len(pending) > 0 {
			x.mu.Lock()
			for id := range pending {
				x.dirty[id] = struct{}{}
			}
			x.mu.Unlock()
		}
		if model := x.currentModel(); model != "" {
			x.deleteStale(ctx, model)
		}
	}
}

// indexDirty re-embeds the tickets a batch of writes marked and returns
// the ids still pending: reads that failed, embeds that failed, and —
// when the store write failed — every ticket the batch resolved. A ticket
// that is gone or archived loses its row instead.
func (x *Indexer) indexDirty(ctx context.Context, ids map[string]struct{}) map[string]struct{} {
	pending := map[string]struct{}{}
	var refs []drepo.BoardTicketRef
	for id := range ids {
		ref, ok, err := x.store.BoardTicket(ctx, id)
		if err != nil {
			x.log.Warn("boardsearch: could not read a ticket", "ticket", id, "err", err)
			pending[id] = struct{}{}
			continue
		}
		if !ok {
			if err := x.store.DeleteBoardTicketVector(ctx, id); err != nil {
				x.log.Warn("boardsearch: could not delete a vector", "ticket", id, "err", err)
			}
			continue
		}
		refs = append(refs, ref)
	}
	var fresh []drepo.BoardTicketVector
	failed := x.embedRefs(ctx, refs, &fresh)
	if len(fresh) > 0 {
		if err := x.store.PutBoardTicketVectors(ctx, fresh); err != nil {
			x.log.Warn("boardsearch: could not store vectors", "err", err)
			for _, t := range refs {
				pending[t.ID] = struct{}{}
			}
			return pending
		}
	}
	for _, t := range failed {
		pending[t.ID] = struct{}{}
	}
	return pending
}

// embedRefs embeds refs' texts in batches of embedBatch and appends the
// resulting rows to fresh. It returns the refs that got no vector: an
// embed error or an empty model stops the walk, and what was embedded so
// far is kept.
func (x *Indexer) embedRefs(ctx context.Context, refs []drepo.BoardTicketRef, fresh *[]drepo.BoardTicketVector) []drepo.BoardTicketRef {
	// A batch never mixes projects: each group declares its own content,
	// so a switched-on project's tickets refuse without dragging the
	// rest of the sweep down with them.
	var order []string
	groups := map[string][]drepo.BoardTicketRef{}
	for _, t := range refs {
		if _, ok := groups[t.ProjectID]; !ok {
			order = append(order, t.ProjectID)
		}
		groups[t.ProjectID] = append(groups[t.ProjectID], t)
	}
	var failed []drepo.BoardTicketRef
	for _, pid := range order {
		failed = append(failed, x.embedGroup(ctx, pid, groups[pid], fresh)...)
	}
	return failed
}

// embedGroup embeds one project's refs in batches; a refused group returns
// its refs unembedded and quiet — word search keeps working for it.
func (x *Indexer) embedGroup(ctx context.Context, projectID string, refs []drepo.BoardTicketRef, fresh *[]drepo.BoardTicketVector) []drepo.BoardTicketRef {
	ctx = contentCtx(ctx, projectID)
	var failed []drepo.BoardTicketRef
	for i := 0; i < len(refs); i += embedBatch {
		end := min(i+embedBatch, len(refs))
		batch := refs[i:end]
		texts := make([]string, len(batch))
		for j, t := range batch {
			texts[j] = vectorText(t)
		}
		vecs, model, err := x.embed.Embed(ctx, texts, dservice.EmbedDocument)
		if err != nil {
			if !errors.Is(err, applocalmodel.ErrRefused) {
				x.log.Warn("boardsearch: could not embed", "err", err)
			}
			return append(failed, refs[i:]...)
		}
		if model == "" {
			return append(failed, refs[i:]...)
		}
		x.setModel(model)
		for j, t := range batch {
			if j < len(vecs) {
				*fresh = append(*fresh, drepo.BoardTicketVector{TicketID: t.ID, Model: model, Vector: vecs[j], UpdatedAt: x.now()})
			} else {
				failed = append(failed, t)
			}
		}
	}
	return failed
}

func (x *Indexer) currentModel() string {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.model
}

func (x *Indexer) setModel(model string) {
	x.mu.Lock()
	x.model = model
	x.mu.Unlock()
}

func (x *Indexer) deleteStale(ctx context.Context, model string) {
	if err := x.store.DeleteStaleBoardTicketVectors(ctx, model); err != nil {
		x.log.Warn("boardsearch: could not delete stale vectors", "model", model, "err", err)
	}
}

// vectorText is the text an embedding sees: the ticket's title, a newline,
// then its description, cut to the contract's rune bound.
// contentCtx declares whose content an embed batch carries: the ticket's
// project, or explicitly none for project-less tickets.
func contentCtx(ctx context.Context, projectID string) context.Context {
	if projectID == "" {
		return dservice.WithoutProjectContent(ctx)
	}
	return dservice.WithContentOf(ctx, projectID)
}

func vectorText(t drepo.BoardTicketRef) string {
	r := []rune(t.Title + "\n" + t.Body)
	if len(r) > dservice.ThreadVectorRunes {
		r = r[:dservice.ThreadVectorRunes]
	}
	return string(r)
}
