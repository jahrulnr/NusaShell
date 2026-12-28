package threadsearch

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// fakeConvs is the slice of drepo.Conversation the indexer reads and the
// writes the decorator reports; the rest of the port is never reached.
type fakeConvs struct {
	drepo.Conversation
	mu        sync.Mutex
	infos     map[string]drepo.ConversationInfo
	msgs      map[string][]entity.Message
	lists     int
	listErrs  int
	rewritten []string
	cleared   []string
	deleted   []string
}

func newFakeConvs() *fakeConvs {
	return &fakeConvs{infos: map[string]drepo.ConversationInfo{}, msgs: map[string][]entity.Message{}}
}

func (f *fakeConvs) put(id string, msgs ...entity.Message) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.msgs[id] = append([]entity.Message(nil), msgs...)
	f.infos[id] = drepo.ConversationInfo{ID: id, MessageCount: len(msgs)}
}

func (f *fakeConvs) Info(_ context.Context, id string) (drepo.ConversationInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	info, ok := f.infos[id]
	if !ok {
		return drepo.ConversationInfo{}, errors.New("no such conversation")
	}
	info.MessageCount = len(f.msgs[id])
	return info, nil
}

func (f *fakeConvs) List(context.Context) ([]drepo.ConversationInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lists++
	if f.listErrs > 0 {
		f.listErrs--
		return nil, errors.New("list failed")
	}
	out := make([]drepo.ConversationInfo, 0, len(f.infos))
	for _, info := range f.infos {
		info.MessageCount = len(f.msgs[info.ID])
		out = append(out, info)
	}
	return out, nil
}

func (f *fakeConvs) LoadAt(_ context.Context, id string, start, end int) ([]entity.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	msgs := f.msgs[id]
	if start < 0 {
		start = 0
	}
	if end > len(msgs) || end <= 0 {
		end = len(msgs)
	}
	if start > end {
		start = end
	}
	return append([]entity.Message(nil), msgs[start:end]...), nil
}

func (f *fakeConvs) AppendMessage(_ context.Context, id string, msg entity.Message) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.msgs[id] = append(f.msgs[id], msg)
	f.infos[id] = drepo.ConversationInfo{ID: id, MessageCount: len(f.msgs[id])}
	return true, nil
}

// PersistStreamMessage mirrors the repository's idempotent commit: the
// message lands only when no stored message already carries its id.
func (f *fakeConvs) PersistStreamMessage(_ context.Context, id string, msg entity.Message) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, m := range f.msgs[id] {
		if m.ID() == msg.ID() {
			return false, nil
		}
	}
	f.msgs[id] = append(f.msgs[id], msg)
	f.infos[id] = drepo.ConversationInfo{ID: id, MessageCount: len(f.msgs[id])}
	return true, nil
}

func (f *fakeConvs) Clear(_ context.Context, conv *aggregate.Conversation) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cleared = append(f.cleared, conv.ID())
	f.msgs[conv.ID()] = nil
	return nil
}

func (f *fakeConvs) Delete(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleted = append(f.deleted, id)
	delete(f.msgs, id)
	delete(f.infos, id)
	return nil
}

func (f *fakeConvs) RewriteFrom(_ context.Context, convID, msgID string, _ valueobject.UserInput) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rewritten = append(f.rewritten, convID)
	for i, m := range f.msgs[convID] {
		if m.ID() == msgID {
			f.msgs[convID] = f.msgs[convID][:i+1]
			return nil
		}
	}
	return errors.New("no such message")
}

func (f *fakeConvs) listCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lists
}

func (f *fakeConvs) Compact(_ context.Context, convID string, _ entity.Message, _ int, _ []entity.Message) error {
	return nil
}

// fakeVectors is an in-memory drepo.ThreadVectorStore with the same
// semantics the SQLite adapter keeps: upsert by (conversation, seq),
// created_at-desc window, and the sentinel row only through
// ThreadVectorFloor, never in scans.
type fakeVectors struct {
	mu      sync.Mutex
	rows    []drepo.ThreadVector
	puts    int
	deletes []string
}

func (f *fakeVectors) PutThreadVectors(_ context.Context, rows []drepo.ThreadVector) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.puts++
	for _, row := range rows {
		replaced := false
		for i, old := range f.rows {
			if old.ConversationID == row.ConversationID && old.Seq == row.Seq {
				f.rows[i] = row
				replaced = true
				break
			}
		}
		if !replaced {
			f.rows = append(f.rows, row)
		}
	}
	return nil
}

func (f *fakeVectors) ThreadVectors(_ context.Context, model string, conversationIDs []string, window int) ([]drepo.ThreadVector, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []drepo.ThreadVector
	for _, row := range f.rows {
		if row.Model != model || row.ConversationID == "" {
			continue
		}
		if len(conversationIDs) > 0 {
			found := slices.Contains(conversationIDs, row.ConversationID)
			if !found {
				continue
			}
		}
		out = append(out, row)
	}
	for i := 0; i < len(out); i++ {
		for j := i + 1; j < len(out); j++ {
			if out[j].CreatedAt.After(out[i].CreatedAt) {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	if window > 0 && len(out) > window {
		out = out[:window]
	}
	return out, nil
}

func (f *fakeVectors) ThreadVectorFloor(_ context.Context, model string) (time.Time, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, row := range f.rows {
		if row.ConversationID == "" && row.Seq == -1 && row.Model == model {
			return row.CreatedAt, true, nil
		}
	}
	return time.Time{}, false, nil
}

func (f *fakeVectors) DeleteThreadVectors(_ context.Context, convID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deletes = append(f.deletes, convID)
	kept := f.rows[:0]
	for _, row := range f.rows {
		if row.ConversationID != convID {
			kept = append(kept, row)
		}
	}
	f.rows = kept
	return nil
}

func (f *fakeVectors) DeleteStaleThreadVectors(_ context.Context, model string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	kept := f.rows[:0]
	for _, row := range f.rows {
		if row.Model == model || row.ConversationID == "" {
			kept = append(kept, row)
		}
	}
	f.rows = kept
	return nil
}

func (f *fakeVectors) count(convID string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, row := range f.rows {
		if row.ConversationID == convID {
			n++
		}
	}
	return n
}

// fakeEmbed records calls and answers a fixed model, or fails. modelErr
// fails the role lookup only, the way a broken settings read does while
// embeds still answer.
type fakeEmbed struct {
	mu        sync.Mutex
	model     string
	err       error
	lookupErr error
	calls     int
	texts     [][]string
}

func (f *fakeEmbed) Embed(_ context.Context, texts []string, _ dservice.EmbedPurpose) ([][]float32, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.texts = append(f.texts, append([]string(nil), texts...))
	if f.err != nil {
		return nil, "", f.err
	}
	vecs := make([][]float32, len(texts))
	for i := range vecs {
		vecs[i] = []float32{1, 0}
	}
	return vecs, f.model, nil
}

// EmbeddingModel answers the role lookup the way media.App does: the
// configured model, "" when unset, and lookupErr when the read breaks.
func (f *fakeEmbed) EmbeddingModel(context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.lookupErr != nil {
		return "", f.lookupErr
	}
	return f.model, nil
}

func (f *fakeEmbed) setModel(model string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.model = model
}

func (f *fakeEmbed) setLookupErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lookupErr = err
}

func (f *fakeEmbed) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// embedded reports whether any recorded call carried text.
func (f *fakeEmbed) embedded(text string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, batch := range f.texts {
		for _, tx := range batch {
			if tx == text {
				return true
			}
		}
	}
	return false
}

// reset clears the call record so a test can prove what a later model
// embedded without the earlier model's calls in the way.
func (f *fakeEmbed) reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = 0
	f.texts = nil
}

func msg(t *testing.T, role enum.Role, text string, at time.Time) entity.Message {
	t.Helper()
	m, err := entity.NewMessage(role, text)
	if err != nil {
		t.Fatal(err)
	}
	m.SetCreatedAt(at)
	return m
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestHookIndexesMessageOnce(t *testing.T) {
	convs, vecs, emb := newFakeConvs(), &fakeVectors{}, &fakeEmbed{model: "prov/m1"}
	x := New(convs, vecs, emb, func() bool { return true }, nil)
	watch := x.Watch()
	at := time.Now()
	convs.put("c1", msg(t, enum.RoleUser, "hello there", at))
	x.Run(t.Context())

	m := msg(t, enum.RoleAssistant, "hi back", at.Add(time.Second))
	persisted, err := watch.AppendMessage(context.Background(), "c1", m)
	if err != nil || !persisted {
		t.Fatalf("append = %v, %v", persisted, err)
	}
	waitFor(t, "the new message's vector", func() bool { return vecs.count("c1") == 2 })
	// Let the worker's reconciliation walk finish before counting calls.
	time.Sleep(50 * time.Millisecond)

	// A walk over the settled room embeds nothing new: the live hook's
	// row is valid, and the cached model skips the probe.
	before := emb.callCount()
	x.walk(context.Background(), "c1", "prov/m1", nil, true)
	x.walk(context.Background(), "c1", "prov/m1", nil, true)
	if got := emb.callCount(); got != before {
		t.Fatalf("steady-state walks made %d embed calls, want 0", got-before)
	}
	if vecs.count("c1") != 2 {
		t.Fatalf("vectors = %d, want 2", vecs.count("c1"))
	}
}

func TestPersistStreamMessageIndexesOnce(t *testing.T) {
	convs, vecs, emb := newFakeConvs(), &fakeVectors{}, &fakeEmbed{model: "prov/m1"}
	x := New(convs, vecs, emb, func() bool { return true }, nil)
	watch := x.Watch()
	at := time.Now()
	convs.put("c1", msg(t, enum.RoleUser, "hello there", at))
	x.Run(t.Context())

	m := msg(t, enum.RoleAssistant, "streamed reply", at.Add(time.Second))
	inserted, err := watch.PersistStreamMessage(context.Background(), "c1", m)
	if err != nil || !inserted {
		t.Fatalf("persist = %v, %v", inserted, err)
	}
	waitFor(t, "the committed reply's vector", func() bool { return vecs.count("c1") == 2 })

	// An idempotent retry reports inserted=false and must not re-index.
	again := msg(t, enum.RoleAssistant, "streamed reply", at.Add(time.Second))
	again.SetID(m.ID())
	inserted, err = watch.PersistStreamMessage(context.Background(), "c1", again)
	if err != nil || inserted {
		t.Fatalf("retry persist = %v, %v; want inserted=false", inserted, err)
	}
	time.Sleep(50 * time.Millisecond)
	if n := vecs.count("c1"); n != 2 {
		t.Fatalf("vectors = %d, want 2: a duplicate retry re-indexed", n)
	}
}

func TestFailingEmbedderLeavesMessageUnindexed(t *testing.T) {
	convs, vecs, emb := newFakeConvs(), &fakeVectors{}, &fakeEmbed{model: "prov/m1", err: errors.New("provider down")}
	x := New(convs, vecs, emb, func() bool { return true }, nil)
	watch := x.Watch()
	convs.put("c1")
	x.Run(t.Context())

	m := msg(t, enum.RoleUser, "hello", time.Now())
	persisted, err := watch.AppendMessage(context.Background(), "c1", m)
	if err != nil || !persisted {
		t.Fatalf("append = %v, %v; the write must not fail on embed errors", persisted, err)
	}
	// Give the background embed and the worker walk a moment, then check.
	time.Sleep(100 * time.Millisecond)
	if n := vecs.count("c1"); n != 0 {
		t.Fatalf("vectors = %d, want 0 while the embedder fails", n)
	}
	x.walk(context.Background(), "c1", "prov/m1", nil, true)
	if n := vecs.count("c1"); n != 0 {
		t.Fatalf("vectors after failed walk = %d, want 0", n)
	}
}

func TestBackfillOffFloorsOldMessages(t *testing.T) {
	convs, vecs, emb := newFakeConvs(), &fakeVectors{}, &fakeEmbed{model: "prov/m1"}
	x := New(convs, vecs, emb, func() bool { return false }, nil)
	old := msg(t, enum.RoleUser, "written before the role", time.Now().Add(-24*time.Hour))
	convs.put("c1", old)

	x.walk(context.Background(), "c1", "prov/m1", nil, false)
	if n := vecs.count("c1"); n != 0 {
		t.Fatalf("vectors = %d, want 0: the message predates the floor", n)
	}
	// The sentinel row records the floor and stays out of message scans.
	floor, ok, err := vecs.ThreadVectorFloor(context.Background(), "prov/m1")
	if err != nil || !ok || !floor.After(old.CreatedAt()) {
		t.Fatalf("floor = %v, %v, %v; want a recorded floor after the old message", floor, ok, err)
	}
	scan, err := vecs.ThreadVectors(context.Background(), "prov/m1", nil, 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range scan {
		if row.ConversationID == "" {
			t.Fatal("the sentinel leaked into an all-conversations scan")
		}
	}

	// With backfill on the same walk indexes the old message.
	x2 := New(convs, vecs, emb, func() bool { return true }, nil)
	x2.walk(context.Background(), "c1", "prov/m1", nil, true)
	if n := vecs.count("c1"); n != 1 {
		t.Fatalf("vectors with backfill = %d, want 1", n)
	}
}

func TestRewriteDeletesTheRoomsVectors(t *testing.T) {
	convs, vecs, emb := newFakeConvs(), &fakeVectors{}, &fakeEmbed{model: "prov/m1"}
	x := New(convs, vecs, emb, func() bool { return true }, nil)
	watch := x.Watch()
	at := time.Now()
	first := msg(t, enum.RoleUser, "first", at)
	convs.put("c1", first, msg(t, enum.RoleAssistant, "second", at.Add(time.Second)))
	x.walk(context.Background(), "c1", "prov/m1", nil, true)
	if vecs.count("c1") != 2 {
		t.Fatalf("vectors = %d, want 2", vecs.count("c1"))
	}

	if err := watch.RewriteFrom(context.Background(), "c1", first.ID(), valueobject.UserInput{Text: "first, edited"}); err != nil {
		t.Fatal(err)
	}
	if n := vecs.count("c1"); n != 0 {
		t.Fatalf("vectors after rewrite = %d, want 0", n)
	}
	if len(vecs.deletes) != 1 || vecs.deletes[0] != "c1" {
		t.Fatalf("deletes = %v, want [c1]", vecs.deletes)
	}
}

func TestCompactedPositionsReembed(t *testing.T) {
	convs, vecs, emb := newFakeConvs(), &fakeVectors{}, &fakeEmbed{model: "prov/m1"}
	x := New(convs, vecs, emb, func() bool { return true }, nil)
	at := time.Now()
	// Two messages; after "compaction" the second shifts one position
	// later, so its stored vector's created_at no longer matches.
	m0 := msg(t, enum.RoleUser, "first", at)
	m1 := msg(t, enum.RoleAssistant, "second", at.Add(time.Second))
	summary := msg(t, enum.RoleAssistant, "summary", at.Add(500*time.Millisecond))
	convs.put("c1", m0, m1)
	x.walk(context.Background(), "c1", "prov/m1", nil, true)
	if vecs.count("c1") != 2 {
		t.Fatalf("vectors = %d, want 2", vecs.count("c1"))
	}

	// Simulate the post-compact history: summary inserted, tail shifted.
	convs.put("c1", m0, summary, m1)
	before := emb.callCount()
	x.walk(context.Background(), "c1", "prov/m1", nil, true)
	rows, err := vecs.ThreadVectors(context.Background(), "prov/m1", []string{"c1"}, 10)
	if err != nil {
		t.Fatal(err)
	}
	// m1 now sits at seq 2 and must carry a fresh vector there; the stale
	// seq-2 row (which described m1's old position... actually seq 2 held
	// nothing) — assert every row's created_at matches the message at its
	// seq in the new history.
	hist, _ := convs.LoadAt(context.Background(), "c1", 0, 3)
	for _, row := range rows {
		if row.Seq < 0 || row.Seq >= len(hist) {
			t.Fatalf("orphan row at seq %d survived", row.Seq)
		}
		if row.CreatedAt.UnixMilli() != hist[row.Seq].CreatedAt().UnixMilli() {
			t.Fatalf("row seq %d created_at does not match its message", row.Seq)
		}
	}
	if emb.callCount() == before {
		t.Fatal("the shifted message was not re-embedded")
	}
}

func TestMeaningReturnsScoredHits(t *testing.T) {
	convs, vecs, emb := newFakeConvs(), &fakeVectors{}, &fakeEmbed{model: "prov/m1"}
	x := New(convs, vecs, emb, func() bool { return true }, nil)
	at := time.Now()
	convs.put("c1", msg(t, enum.RoleUser, "hello", at))
	x.walk(context.Background(), "c1", "prov/m1", nil, true)

	model, hits, err := x.Meaning(context.Background(), "hi", []string{"c1"})
	if err != nil || model != "prov/m1" {
		t.Fatalf("meaning = %q, %v", model, err)
	}
	if len(hits) != 1 || hits[0].ConversationID != "c1" || hits[0].Seq != 0 || hits[0].Score != 1 {
		t.Fatalf("hits = %+v", hits)
	}

	// No embedding model set: model "" and no hits, no error.
	off := &fakeEmbed{model: ""}
	x2 := New(convs, vecs, off, func() bool { return true }, nil)
	model, hits, err = x2.Meaning(context.Background(), "hi", []string{"c1"})
	if err != nil || model != "" || len(hits) != 0 {
		t.Fatalf("role-off meaning = %q, %+v, %v", model, hits, err)
	}
}

func TestBackfillFlipIndexesOldMessages(t *testing.T) {
	convs, vecs, emb := newFakeConvs(), &fakeVectors{}, &fakeEmbed{model: "prov/m1"}
	var on atomic.Bool
	x := New(convs, vecs, emb, on.Load, nil)
	x.poll = 5 * time.Millisecond
	old := msg(t, enum.RoleUser, "written before the role", time.Now().Add(-24*time.Hour))
	convs.put("c1", old)

	ctx := t.Context()
	x.Run(ctx)
	if n := vecs.count("c1"); n != 0 {
		t.Fatalf("vectors after sweep = %d, want 0: the message predates the floor", n)
	}

	// The off→on edge must mark the clean room dirty on its own: the
	// poll tick walks it with backfill on and the old message embeds.
	on.Store(true)
	waitFor(t, "the backfilled vector", func() bool { return vecs.count("c1") == 1 })
}

func TestBackfillOffNeverRelists(t *testing.T) {
	convs, vecs, emb := newFakeConvs(), &fakeVectors{}, &fakeEmbed{model: "prov/m1"}
	x := New(convs, vecs, emb, func() bool { return false }, nil)
	x.poll = 5 * time.Millisecond
	convs.put("c1", msg(t, enum.RoleUser, "hello", time.Now()))

	ctx := t.Context()
	x.Run(ctx)
	lists := convs.listCalls()
	// Dozens of ticks pass; an unchanged flag must not reach List.
	time.Sleep(100 * time.Millisecond)
	if got := convs.listCalls(); got != lists {
		t.Fatalf("List calls = %d, want %d: ticks must not sweep while backfill stays off", got, lists)
	}
}

func TestBackfillOnAtStartupDoesNotRelist(t *testing.T) {
	convs, vecs, emb := newFakeConvs(), &fakeVectors{}, &fakeEmbed{model: "prov/m1"}
	x := New(convs, vecs, emb, func() bool { return true }, nil)
	x.poll = 5 * time.Millisecond
	convs.put("c1", msg(t, enum.RoleUser, "hello", time.Now()))

	ctx := t.Context()
	x.Run(ctx)
	lists := convs.listCalls()
	// The sweep already ran under backfill on, so the first ticks are
	// the baseline — no edge, no List.
	time.Sleep(100 * time.Millisecond)
	if got := convs.listCalls(); got != lists {
		t.Fatalf("List calls = %d, want %d: ticks must not re-sweep rooms the startup sweep covered", got, lists)
	}
}

func TestModelSwitchSweepsHistoryUnderNewModel(t *testing.T) {
	convs, vecs, emb := newFakeConvs(), &fakeVectors{}, &fakeEmbed{model: "prov/m1"}
	x := New(convs, vecs, emb, func() bool { return true }, nil)
	x.poll = 5 * time.Millisecond
	old := msg(t, enum.RoleUser, "written before the switch", time.Now().Add(-24*time.Hour))
	reply := msg(t, enum.RoleAssistant, "an older reply", time.Now().Add(-23*time.Hour))
	convs.put("c1", old, reply)

	ctx := t.Context()
	x.Run(ctx)
	waitFor(t, "the startup sweep", func() bool { return vecs.count("c1") == 2 })
	lists := convs.listCalls()
	emb.reset()

	// A query on the new model must not suppress the coming sweep: the
	// backfill baseline lives apart from what Meaning embeds.
	emb.setModel("prov/m2")
	if model, _, err := x.Meaning(ctx, "anything", []string{"c1"}); err != nil || model != "prov/m2" {
		t.Fatalf("early meaning = %q, %v; want prov/m2", model, err)
	}
	waitFor(t, "the re-indexed room", func() bool {
		rows, err := vecs.ThreadVectors(ctx, "prov/m2", []string{"c1"}, allRows)
		return err == nil && len(rows) == 2
	})
	// Rows that were valid under m1 are gone: the sweep embedded every
	// message under m2 and the cross-model delete ran while the role
	// still resolved to it.
	if rows, _ := vecs.ThreadVectors(ctx, "prov/m1", []string{"c1"}, allRows); len(rows) != 0 {
		t.Fatalf("m1 rows = %d, want 0 after the switch", len(rows))
	}
	for _, m := range []entity.Message{old, reply} {
		if !emb.embedded(vectorText(m.Content())) {
			t.Fatalf("%q was not re-embedded under the new model", m.Content())
		}
	}

	// One List scheduled the sweep; unchanged-model ticks must not
	// re-list.
	if got := convs.listCalls(); got != lists+1 {
		t.Fatalf("List calls = %d, want %d: one sweep for the switch", got, lists+1)
	}
	time.Sleep(100 * time.Millisecond)
	if got := convs.listCalls(); got != lists+1 {
		t.Fatalf("List calls = %d, want %d: unchanged ticks must not re-sweep", got, lists+1)
	}
}

func TestUnsetThenAssignSweeps(t *testing.T) {
	convs, vecs, emb := newFakeConvs(), &fakeVectors{}, &fakeEmbed{model: ""}
	x := New(convs, vecs, emb, func() bool { return true }, nil)
	x.poll = 5 * time.Millisecond
	convs.put("c1", msg(t, enum.RoleUser, "hello", time.Now()))

	ctx := t.Context()
	x.Run(ctx)
	// Unset: no sweep, no lists, and the ticks do nothing.
	time.Sleep(100 * time.Millisecond)
	if got := convs.listCalls(); got != 0 {
		t.Fatalf("List calls = %d with the role unset, want 0", got)
	}
	if n := vecs.count("c1"); n != 0 {
		t.Fatalf("vectors = %d with the role unset, want 0", n)
	}

	// The first assignment sweeps history under the new model.
	emb.setModel("prov/m2")
	waitFor(t, "the assigned model's sweep", func() bool { return vecs.count("c1") == 1 })
	if rows, _ := vecs.ThreadVectors(ctx, "prov/m2", []string{"c1"}, allRows); len(rows) != 1 {
		t.Fatalf("m2 rows = %d, want 1", len(rows))
	}
}

func TestLookupErrorKeepsTheBaseline(t *testing.T) {
	convs, vecs, emb := newFakeConvs(), &fakeVectors{}, &fakeEmbed{model: "prov/m1"}
	x := New(convs, vecs, emb, func() bool { return true }, nil)
	x.poll = 5 * time.Millisecond
	convs.put("c1", msg(t, enum.RoleUser, "hello", time.Now()))

	ctx := t.Context()
	x.Run(ctx)
	waitFor(t, "the startup sweep", func() bool { return vecs.count("c1") == 1 })
	lists := convs.listCalls()

	// A broken role read changes nothing: no List, and the baseline
	// survives so recovery under the same model does not re-sweep.
	emb.setLookupErr(errors.New("settings store down"))
	time.Sleep(100 * time.Millisecond)
	if got := convs.listCalls(); got != lists {
		t.Fatalf("List calls = %d during lookup errors, want %d", got, lists)
	}
	emb.setLookupErr(nil)
	time.Sleep(100 * time.Millisecond)
	if got := convs.listCalls(); got != lists {
		t.Fatalf("List calls = %d after recovery under the same model, want %d: the baseline must survive the error", got, lists)
	}

	// A real switch still sweeps, exactly once.
	emb.setModel("prov/m2")
	waitFor(t, "the switch sweep", func() bool {
		rows, err := vecs.ThreadVectors(ctx, "prov/m2", []string{"c1"}, allRows)
		return err == nil && len(rows) == 1
	})
	time.Sleep(50 * time.Millisecond)
	if got := convs.listCalls(); got != lists+1 {
		t.Fatalf("List calls = %d, want %d: one sweep for the switch", got, lists+1)
	}
}

func TestBackfillOffModelSwitchKeepsTheFloor(t *testing.T) {
	convs, vecs, emb := newFakeConvs(), &fakeVectors{}, &fakeEmbed{model: "prov/m1"}
	var on atomic.Bool
	x := New(convs, vecs, emb, on.Load, nil)
	x.poll = 5 * time.Millisecond
	watch := x.Watch()
	old := msg(t, enum.RoleUser, "written before the switch", time.Now().Add(-24*time.Hour))
	convs.put("c1", old)

	ctx := t.Context()
	x.Run(ctx)
	// Off: the old message stays under its floor — nothing embedded.
	if n := vecs.count("c1"); n != 0 {
		t.Fatalf("vectors = %d with backfill off, want 0", n)
	}
	lists := convs.listCalls()

	// Off-mode A→B: no relist and no historic embeds.
	emb.setModel("prov/m2")
	time.Sleep(100 * time.Millisecond)
	if got := convs.listCalls(); got != lists {
		t.Fatalf("List calls = %d after the switch while off, want %d", got, lists)
	}
	if n := vecs.count("c1"); n != 0 {
		t.Fatalf("vectors = %d: history embedded under the new model while backfill is off", n)
	}
	if emb.embedded(vectorText(old.Content())) {
		t.Fatal("the pre-switch message was embedded while backfill is off")
	}

	// An append on B indexes only the new message, under B's own floor.
	m := msg(t, enum.RoleUser, "fresh on the new model", time.Now())
	if _, err := watch.AppendMessage(ctx, "c1", m); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the new message's vector", func() bool { return vecs.count("c1") == 1 })
	rows, err := vecs.ThreadVectors(ctx, "prov/m2", []string{"c1"}, allRows)
	if err != nil || len(rows) != 1 || rows[0].Seq != 1 {
		t.Fatalf("m2 rows = %+v, %v; want only the appended message at seq 1", rows, err)
	}
	floor, ok, err := vecs.ThreadVectorFloor(ctx, "prov/m2")
	if err != nil || !ok || !floor.After(old.CreatedAt()) {
		t.Fatalf("m2 floor = %v, %v, %v; want a floor after the old message", floor, ok, err)
	}
	if !emb.embedded(vectorText(m.Content())) {
		t.Fatal("the appended message was not embedded")
	}
	if emb.embedded(vectorText(old.Content())) {
		t.Fatal("the floored message was embedded under the new model")
	}
}

func TestWalkRejectsVectorsOfAnotherModel(t *testing.T) {
	convs, vecs, emb := newFakeConvs(), &fakeVectors{}, &fakeEmbed{model: "prov/m2"}
	x := New(convs, vecs, emb, func() bool { return true }, nil)
	convs.put("c1", msg(t, enum.RoleUser, "hello", time.Now()))

	// The batch expected m1 but the embed answered m2: nothing may be
	// applied — the next pass under m2 embeds it.
	x.walk(context.Background(), "c1", "prov/m1", nil, true)
	if n := vecs.count("c1"); n != 0 {
		t.Fatalf("vectors = %d, want 0: foreign-model vectors must not be stored", n)
	}
	x.walk(context.Background(), "c1", "prov/m2", nil, true)
	if n := vecs.count("c1"); n != 1 {
		t.Fatalf("vectors under the matching model = %d, want 1", n)
	}
}

func TestStartupListFailureRetriesOnTick(t *testing.T) {
	convs, vecs, emb := newFakeConvs(), &fakeVectors{}, &fakeEmbed{model: "prov/m1"}
	x := New(convs, vecs, emb, func() bool { return true }, nil)
	x.poll = 5 * time.Millisecond
	convs.put("c1", msg(t, enum.RoleUser, "hello", time.Now()))
	// The startup sweep's List fails once; the baseline must stay unset
	// so the first poll retries the sweep instead of suppressing it.
	convs.listErrs = 1

	ctx := t.Context()
	x.Run(ctx)
	waitFor(t, "the recovered sweep", func() bool { return vecs.count("c1") == 1 })
	// Startup List + exactly one recovery List; the settled baseline
	// keeps later ticks from listing again.
	if got := convs.listCalls(); got != 2 {
		t.Fatalf("List calls = %d, want 2: startup failure plus one recovery", got)
	}
	time.Sleep(100 * time.Millisecond)
	if got := convs.listCalls(); got != 2 {
		t.Fatalf("List calls = %d, want 2: recovery must list once", got)
	}
}
