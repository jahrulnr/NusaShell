// Package threadsearch keeps an embedding index over thread messages so
// the conversation search tool can match by meaning as well as by words.
// The indexer embeds owner and assistant text into the vector store; the
// same type answers meaning queries for the search use case.
package threadsearch

import (
	"context"
	"errors"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	applocalmodel "github.com/jahrulnr/nusashell/application/localmodel"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// embedBatch is how many messages one embedding call carries.
const embedBatch = 32

// allRows asks the store for a conversation's whole vector set — the
// window parameter exists to bound search scans, not indexer reads.
const allRows = 1 << 20

// backfillPoll is how often the worker checks whether search.backfill
// flipped on, so pre-role messages index without a restart or new writes.
const backfillPoll = 30 * time.Second

// Scored is one meaning-search candidate: an indexed message whose vector
// cleared the cosine threshold, with the score it earned.
type Scored struct {
	ConversationID string
	Seq            int
	Score          float64
}

// Indexer embeds thread messages into the vector store. Writes reach it
// through the Conversation decorator Watch returns; Run sweeps every
// conversation once at startup, and a coalesced worker re-walks rooms that
// saw writes since the last pass.
type Indexer struct {
	convs    drepo.Conversation
	vectors  drepo.ThreadVectorStore
	embed    dservice.Embedder
	backfill func() bool
	poll     time.Duration
	log      *slog.Logger

	mu         sync.Mutex
	model      string
	floors     map[string]int64
	dirty      map[string]map[string]struct{}
	backfillOn bool
	wake       chan struct{}
	runCtx     context.Context
	done       <-chan struct{}
	once       sync.Once
}

func New(convs drepo.Conversation, vectors drepo.ThreadVectorStore, embed dservice.Embedder, backfill func() bool, log *slog.Logger) *Indexer {
	if log == nil {
		log = slog.Default()
	}
	return &Indexer{
		convs: convs, vectors: vectors, embed: embed, backfill: backfill, poll: backfillPoll, log: log,
		floors: map[string]int64{}, dirty: map[string]map[string]struct{}{}, wake: make(chan struct{}, 1),
	}
}

// Watch returns the conversation port with indexing hooks: every persisted
// owner or assistant message queues its embedding, and the history surgery
// verbs keep the index honest.
func (x *Indexer) Watch() drepo.Conversation { return &watching{Conversation: x.convs, x: x} }

// Run sweeps every conversation once, then keeps draining rooms marked
// dirty until ctx ends. The sweep and each batch drop vectors of other
// models once, after the walks that could have written them.
func (x *Indexer) Run(ctx context.Context) {
	x.mu.Lock()
	x.runCtx = ctx
	x.done = ctx.Done()
	x.mu.Unlock()

	if list, err := x.convs.List(ctx); err == nil {
		backfill := x.backfill()
		for _, info := range list {
			if ctx.Err() != nil {
				return
			}
			x.walk(ctx, info.ID, nil, backfill)
		}
		if model := x.currentModel(); model != "" {
			x.deleteStale(ctx, model)
		}
	}
	// The sweep is the backfill baseline: rooms it just walked must not
	// be re-marked by the first poll tick.
	on := x.backfill()
	x.mu.Lock()
	x.backfillOn = on
	x.mu.Unlock()
	x.once.Do(func() { go x.loop() })
}

// Meaning embeds the query on the embedding role and returns the indexed
// messages whose vectors clear the cosine threshold, best first. model is
// "" when no embedding model is set; an error means the embed or the store
// failed and the caller reports meaning search as unavailable.
func (x *Indexer) Meaning(ctx context.Context, query string, conversationIDs []string) (string, []Scored, error) {
	vecs, model, err := x.embed.Embed(ctx, []string{query}, dservice.EmbedQuery)
	if err != nil {
		return "", nil, err
	}
	if model == "" || len(vecs) != 1 {
		return "", nil, nil
	}
	x.setModel(model)
	rows, err := x.vectors.ThreadVectors(ctx, model, conversationIDs, dservice.ThreadSearchWindow)
	if err != nil {
		return model, nil, err
	}
	var hits []Scored
	for _, r := range rows {
		if score := dservice.Cosine(vecs[0], r.Vector); score >= dservice.ThreadMeaningMinScore {
			hits = append(hits, Scored{ConversationID: r.ConversationID, Seq: r.Seq, Score: score})
		}
	}
	sort.Slice(hits, func(i, j int) bool { return hits[i].Score > hits[j].Score })
	return model, hits, nil
}

// watching is the drepo.Conversation decorator that reports writes.
type watching struct {
	drepo.Conversation
	x *Indexer
}

func (w *watching) AppendMessage(ctx context.Context, convID string, msg entity.Message) (bool, error) {
	persisted, err := w.Conversation.AppendMessage(ctx, convID, msg)
	if persisted {
		w.x.noteMessage(ctx, convID, msg)
	}
	return persisted, err
}

// PersistStreamMessage indexes the canonical reply a stream journal
// commits — the same live hook AppendMessage fires, gated on the line
// actually landing (inserted) so an idempotent retry never re-indexes.
func (w *watching) PersistStreamMessage(ctx context.Context, convID string, msg entity.Message) (bool, error) {
	inserted, err := w.Conversation.PersistStreamMessage(ctx, convID, msg)
	if inserted {
		w.x.noteMessage(ctx, convID, msg)
	}
	return inserted, err
}

func (w *watching) Clear(ctx context.Context, conv *aggregate.Conversation) error {
	if err := w.Conversation.Clear(ctx, conv); err != nil {
		return err
	}
	w.x.drop(ctx, conv.ID())
	return nil
}

func (w *watching) Delete(ctx context.Context, convID string) error {
	if err := w.Conversation.Delete(ctx, convID); err != nil {
		return err
	}
	w.x.drop(ctx, convID)
	return nil
}

func (w *watching) RewriteFrom(ctx context.Context, convID, msgID string, in valueobject.UserInput) error {
	if err := w.Conversation.RewriteFrom(ctx, convID, msgID, in); err != nil {
		return err
	}
	// The rewritten line keeps its position and timestamp, so stored
	// vectors cannot tell it changed; the room's index starts over.
	w.x.drop(ctx, convID)
	return nil
}

func (w *watching) Compact(ctx context.Context, convID string, summary entity.Message, dropBefore int, retained []entity.Message) error {
	if err := w.Conversation.Compact(ctx, convID, summary, dropBefore, retained); err != nil {
		return err
	}
	// The summary shifts retained messages' positions; the walk's
	// created-at check re-embeds whatever moved.
	w.x.noteConversation(convID, nil)
	return nil
}

// ImportLive publishes an imported room, then marks it for the indexing
// walk — a whole room's worth of lines no per-message hook ever saw.
func (w *watching) ImportLive(ctx context.Context, room drepo.ImportedRoom, expected *drepo.RoomImportVersion) error {
	imp, ok := w.Conversation.(drepo.ConversationImporter)
	if !ok {
		return errors.New("conversation store cannot publish imports")
	}
	if err := imp.ImportLive(ctx, room, expected); err != nil {
		return err
	}
	w.x.noteConversation(room.ID, nil)
	return nil
}

// noteMessage embeds one just-persisted message directly — the live hook
// never waits on the floor — and marks its room for the reconciliation
// walk that heals drift, orphans, and earlier embed failures.
func (x *Indexer) noteMessage(ctx context.Context, convID string, msg entity.Message) {
	if !indexable(msg) {
		return
	}
	ctx = context.WithoutCancel(ctx)
	// The room's project rides the context: indexing embeds the room's own
	// words, so a switched-on project gates the embed like a turn would.
	ctx = dservice.WithConversationID(ctx, convID)
	// The appended line is the history's tail, so its position is the
	// room's message count minus one; a concurrent append can skew it,
	// and the walk's created-at check repairs the row later.
	info, err := x.convs.Info(ctx, convID)
	if err != nil {
		return
	}
	seq := info.MessageCount - 1
	if seq < 0 {
		return
	}
	x.noteConversation(convID, map[string]struct{}{msg.ID(): {}})
	go x.embedOne(ctx, convID, seq, msg)
}

func (x *Indexer) embedOne(ctx context.Context, convID string, seq int, msg entity.Message) {
	vecs, model, err := x.embed.Embed(ctx, []string{vectorText(msg.Content())}, dservice.EmbedDocument)
	if err != nil {
		if !errors.Is(err, applocalmodel.ErrRefused) {
			x.log.Warn("threadsearch: could not embed a message", "conversation", convID, "err", err)
		}
		return
	}
	if model == "" || len(vecs) != 1 {
		return
	}
	x.setModel(model)
	x.floorFor(ctx, model)
	if err := x.vectors.PutThreadVectors(ctx, []drepo.ThreadVector{{
		ConversationID: convID, Seq: seq, Model: model, Vector: vecs[0], CreatedAt: msg.CreatedAt(),
	}}); err != nil {
		x.log.Warn("threadsearch: could not store a vector", "conversation", convID, "err", err)
	}
}

// noteConversation marks a room for the next worker pass. exempt names
// messages the floor must not gate — the lines a live write just landed.
func (x *Indexer) noteConversation(convID string, exempt map[string]struct{}) {
	x.mu.Lock()
	if x.dirty[convID] == nil {
		x.dirty[convID] = map[string]struct{}{}
	}
	for id := range exempt {
		x.dirty[convID][id] = struct{}{}
	}
	x.mu.Unlock()
	select {
	case x.wake <- struct{}{}:
	default:
	}
	x.once.Do(func() { go x.loop() })
}

// drop removes a room's vectors — the room was cleared, deleted, or
// rewritten — and forgets any pending walk for it.
func (x *Indexer) drop(ctx context.Context, convID string) {
	ctx = context.WithoutCancel(ctx)
	x.mu.Lock()
	delete(x.dirty, convID)
	x.mu.Unlock()
	if err := x.vectors.DeleteThreadVectors(ctx, convID); err != nil {
		x.log.Warn("threadsearch: could not delete vectors", "conversation", convID, "err", err)
	}
}

func (x *Indexer) loop() {
	var tick <-chan time.Time
	if x.poll > 0 {
		t := time.NewTicker(x.poll)
		defer t.Stop()
		tick = t.C
	}
	for {
		x.mu.Lock()
		done := x.done
		ctx := x.runCtx
		for len(x.dirty) == 0 {
			x.mu.Unlock()
			select {
			case <-x.wake:
			case <-tick:
				x.backfillTick(ctx)
			case <-done:
				return
			}
			x.mu.Lock()
			done = x.done
			ctx = x.runCtx
		}
		batch := x.dirty
		x.dirty = map[string]map[string]struct{}{}
		x.mu.Unlock()
		if ctx == nil {
			ctx = context.Background()
		}
		backfill := x.backfill()
		for convID, exempt := range batch {
			x.walk(ctx, convID, exempt, backfill)
		}
		if model := x.currentModel(); model != "" {
			x.deleteStale(ctx, model)
		}
	}
}

// backfillTick polls the backfill flag on the worker's idle beat. The
// off→on edge marks every room dirty so the normal walk embeds what
// predates the embedding role; the on→off edge only resets the baseline.
// A tick is not a sweep: it holds no lock across the flag read, List, or
// the dirty marks.
func (x *Indexer) backfillTick(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	now := x.backfill()
	x.mu.Lock()
	if now == x.backfillOn {
		x.mu.Unlock()
		return
	}
	x.backfillOn = now
	x.mu.Unlock()
	if !now {
		return
	}
	list, err := x.convs.List(ctx)
	if err != nil {
		x.log.Warn("threadsearch: could not list conversations for backfill", "err", err)
		return
	}
	for _, info := range list {
		x.noteConversation(info.ID, nil)
	}
}

// walk re-indexes one conversation: it embeds every eligible message that
// has no valid vector for the current model and removes rows whose
// position or timestamp no longer matches the message there. It returns
// the embedding model it used, or "" when the room has nothing to index
// or no embedding model is set.
func (x *Indexer) walk(ctx context.Context, convID string, exempt map[string]struct{}, backfill bool) string {
	// Every embed below carries this room's words; the room's project is
	// the content declaration the local-models-only gate reads.
	ctx = dservice.WithConversationID(ctx, convID)
	info, err := x.convs.Info(ctx, convID)
	if err != nil || info.MessageCount == 0 {
		return ""
	}
	hist, err := x.convs.LoadAt(ctx, convID, 0, info.MessageCount)
	if err != nil {
		x.log.Warn("threadsearch: could not read history", "conversation", convID, "err", err)
		return ""
	}
	type candidate struct {
		seq       int
		createdMs int64
		id        string
		text      string
	}
	var cands []candidate
	for i := range hist {
		m := hist[i]
		if indexable(m) {
			cands = append(cands, candidate{i, m.CreatedAt().UnixMilli(), m.ID(), vectorText(m.Content())})
		}
	}
	if len(cands) == 0 {
		return ""
	}

	model := x.currentModel()
	var probe *drepo.ThreadVector
	if model == "" {
		// First run under whatever model the role resolves to: embed the
		// newest candidate once — it learns the model and its vector is
		// reused below when that candidate still needs one.
		vecs, m, err := x.embed.Embed(ctx, []string{cands[len(cands)-1].text}, dservice.EmbedDocument)
		if err != nil {
			if !errors.Is(err, applocalmodel.ErrRefused) {
				x.log.Warn("threadsearch: could not embed", "conversation", convID, "err", err)
			}
			return ""
		}
		if m == "" {
			return ""
		}
		model = m
		x.setModel(model)
		x.floorFor(ctx, model)
		if len(vecs) == 1 {
			c := cands[len(cands)-1]
			probe = &drepo.ThreadVector{ConversationID: convID, Seq: c.seq, Model: model, Vector: vecs[0], CreatedAt: time.UnixMilli(c.createdMs)}
		}
	}

	rows, err := x.vectors.ThreadVectors(ctx, model, []string{convID}, allRows)
	if err != nil {
		x.log.Warn("threadsearch: could not read vectors", "conversation", convID, "err", err)
		return model
	}
	bySeq := make(map[int]drepo.ThreadVector, len(rows))
	for _, r := range rows {
		bySeq[r.Seq] = r
	}
	// A stored vector is valid only while its created_at still names the
	// message at that position; anything else is stale.
	valid := make(map[int]drepo.ThreadVector, len(rows))
	var stale []int
	for seq, r := range bySeq {
		if seq >= 0 && seq < len(hist) {
			if m := hist[seq]; indexable(m) && r.CreatedAt.UnixMilli() == m.CreatedAt().UnixMilli() {
				valid[seq] = r
				continue
			}
		}
		stale = append(stale, seq)
	}

	floor := int64(0)
	if !backfill {
		floor = x.floorFor(ctx, model)
	}
	var pending []candidate
	for _, c := range cands {
		if _, ok := valid[c.seq]; ok {
			continue
		}
		if floor > 0 && c.createdMs < floor {
			if _, ok := exempt[c.id]; !ok {
				continue
			}
		}
		pending = append(pending, c)
	}

	var fresh []drepo.ThreadVector
	if probe != nil {
		for i, c := range pending {
			if c.seq == probe.Seq {
				fresh = append(fresh, *probe)
				pending = append(pending[:i], pending[i+1:]...)
				break
			}
		}
	}
	for i := 0; i < len(pending); i += embedBatch {
		end := min(i+embedBatch, len(pending))
		batch := pending[i:end]
		texts := make([]string, len(batch))
		for j, c := range batch {
			texts[j] = c.text
		}
		vecs, m, err := x.embed.Embed(ctx, texts, dservice.EmbedDocument)
		if err != nil {
			if !errors.Is(err, applocalmodel.ErrRefused) {
				x.log.Warn("threadsearch: could not embed", "conversation", convID, "err", err)
			}
			break
		}
		if m == "" {
			break
		}
		x.setModel(m)
		for j, c := range batch {
			if j < len(vecs) {
				fresh = append(fresh, drepo.ThreadVector{ConversationID: convID, Seq: c.seq, Model: m, Vector: vecs[j], CreatedAt: time.UnixMilli(c.createdMs)})
			}
		}
	}
	if len(fresh) > 0 {
		if err := x.vectors.PutThreadVectors(ctx, fresh); err != nil {
			x.log.Warn("threadsearch: could not store vectors", "conversation", convID, "err", err)
			return model
		}
	}

	// Rows the puts above cannot fix are deleted: positions past the
	// history's end, or messages whose created_at moved without a fresh
	// vector to take their place.
	covered := make(map[int]bool, len(valid)+len(fresh))
	for seq := range valid {
		covered[seq] = true
	}
	for _, r := range fresh {
		covered[r.Seq] = true
	}
	var orphans int
	for _, seq := range stale {
		if !covered[seq] {
			orphans++
		}
	}
	if orphans == 0 {
		return model
	}
	keep := make([]drepo.ThreadVector, 0, len(valid)+len(fresh))
	for _, r := range valid {
		keep = append(keep, r)
	}
	keep = append(keep, fresh...)
	if err := x.vectors.DeleteThreadVectors(ctx, convID); err != nil {
		x.log.Warn("threadsearch: could not delete vectors", "conversation", convID, "err", err)
		return model
	}
	if err := x.vectors.PutThreadVectors(ctx, keep); err != nil {
		x.log.Warn("threadsearch: could not restore vectors", "conversation", convID, "err", err)
	}
	return model
}

// floorFor is the created-at floor meaning indexing respects while
// search.backfill is off: the moment the indexer first ran under model,
// kept as the sentinel row so it survives restarts.
func (x *Indexer) floorFor(ctx context.Context, model string) int64 {
	x.mu.Lock()
	if f, ok := x.floors[model]; ok {
		x.mu.Unlock()
		return f
	}
	x.mu.Unlock()
	floor, ok, err := x.vectors.ThreadVectorFloor(ctx, model)
	if err != nil {
		// A store hiccup must not widen the floor into a backfill; the
		// next walk asks again.
		return time.Now().UnixMilli()
	}
	if !ok {
		floor = time.Now()
		if err := x.vectors.PutThreadVectors(ctx, []drepo.ThreadVector{{
			ConversationID: "", Seq: -1, Model: model,
			Vector: []float32{}, CreatedAt: floor,
		}}); err != nil {
			x.log.Warn("threadsearch: could not write the floor sentinel", "model", model, "err", err)
		}
	}
	ms := floor.UnixMilli()
	x.mu.Lock()
	x.floors[model] = ms
	x.mu.Unlock()
	return ms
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
	if err := x.vectors.DeleteStaleThreadVectors(ctx, model); err != nil {
		x.log.Warn("threadsearch: could not delete stale vectors", "model", model, "err", err)
	}
}

// indexable reports whether a message's text belongs in the index: owner
// and assistant text only — tool calls and output never are.
func indexable(m entity.Message) bool {
	return (m.Role() == enum.RoleUser || m.Role() == enum.RoleAssistant) && strings.TrimSpace(m.Content()) != ""
}

// vectorText is the text an embedding sees: the message cut to the
// contract's rune bound.
func vectorText(content string) string {
	r := []rune(content)
	if len(r) > dservice.ThreadVectorRunes {
		r = r[:dservice.ThreadVectorRunes]
	}
	return string(r)
}
