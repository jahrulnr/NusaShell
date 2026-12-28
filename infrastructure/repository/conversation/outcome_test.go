package repoconversation

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// SaveOutcome writes the terminal and its failure, nothing else: a turn's
// in-memory binding stays uncommitted.
func TestSaveOutcomeWritesOnlyTheOutcome(t *testing.T) {
	r := NewConversationRepository(t.TempDir())
	ctx := t.Context()
	conv, err := aggregate.NewConversation("c_out")
	if err != nil {
		t.Fatal(err)
	}
	conv.SetProviderID("stored")
	if err := r.Save(ctx, conv); err != nil {
		t.Fatal(err)
	}
	conv.SetProviderID("trying")
	conv.Fail(valueobject.TurnFailure{Status: 502, Message: "upstream gone", At: time.Now()})
	if err := r.SaveOutcome(ctx, conv); err != nil {
		t.Fatal(err)
	}
	loaded, err := r.Load(ctx, "c_out")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.ProviderID() != "stored" {
		t.Fatalf("provider = %q, SaveOutcome committed the binding", loaded.ProviderID())
	}
	if f, ok := loaded.Failure(); loaded.Terminal() != "failed" || !ok || f.Message != "upstream gone" {
		t.Fatalf("outcome = %q %+v %v", loaded.Terminal(), f, ok)
	}
	conv.SetTerminal("running")
	if err := r.SaveOutcome(ctx, conv); err != nil {
		t.Fatal(err)
	}
	// The stored word stays running — Info reports it verbatim — while
	// Load reads it the way a dead turn reads: interrupted by the death.
	info, err := r.Info(ctx, "c_out")
	if err != nil || info.Terminal != "running" {
		t.Fatalf("info terminal = %q (%v), want the stored running", info.Terminal, err)
	}
	loaded, err = r.Load(ctx, "c_out")
	if err != nil || loaded.Terminal() != "interrupted" {
		t.Fatalf("loaded terminal = %q (%v), want the synthesized interrupted", loaded.Terminal(), err)
	}
	if i, ok := loaded.Interruption(); !ok || i.Cause != enum.InterruptCauseDied {
		t.Fatalf("loaded interruption = %+v %v, want died", i, ok)
	}
	if _, ok := loaded.Failure(); ok {
		t.Fatal("a running outcome kept the old failure")
	}
	if err := r.SaveOutcome(ctx, mustConv(t, "c_missing")); err == nil {
		t.Fatal("SaveOutcome created a room it was never given")
	}
}

func mustConv(t *testing.T, id string) *aggregate.Conversation {
	t.Helper()
	c, err := aggregate.NewConversation(id)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// One stored outcome reads the same through Load and Info, whichever word
// it carries: the two share the decoder, and this holds them to it.
func TestLoadAndInfoReadOneStoredOutcome(t *testing.T) {
	ctx := t.Context()
	at := time.Date(2026, 12, 8, 2, 0, 0, 0, time.UTC)
	cases := map[string]struct {
		store        func(*aggregate.Conversation)
		loaded       string
		failure      *valueobject.TurnFailure
		interruption *valueobject.TurnInterruption
		died         bool
	}{
		"failed": {
			store: func(c *aggregate.Conversation) {
				c.Fail(valueobject.TurnFailure{Status: 502, Code: "upstream", Message: "gone", At: at, AfterText: true})
			},
			loaded:  "failed",
			failure: &valueobject.TurnFailure{Status: 502, Code: "upstream", Message: "gone", At: at, AfterText: true},
		},
		"interrupted": {
			store: func(c *aggregate.Conversation) {
				c.Interrupt(valueobject.TurnInterruption{Cause: enum.InterruptCauseRestart, At: at, Attempted: true})
			},
			loaded:       "interrupted",
			interruption: &valueobject.TurnInterruption{Cause: enum.InterruptCauseRestart, At: at, Attempted: true},
		},
		"interrupted without a record": {
			store:  func(c *aggregate.Conversation) { c.SetTerminal("interrupted") },
			loaded: "interrupted",
		},
		"abandoned running": {
			store:  func(c *aggregate.Conversation) { c.SetTerminal("running") },
			loaded: "interrupted",
			died:   true,
		},
		"completed": {
			store:  func(c *aggregate.Conversation) { c.SetTerminal("completed") },
			loaded: "completed",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			r := NewConversationRepository(root)
			conv := unsavedRoom(t)
			tc.store(conv)
			if err := r.Save(ctx, conv); err != nil {
				t.Fatal(err)
			}
			// A second repository on the same folder is the reload after a restart.
			r = NewConversationRepository(root)
			loaded, err := r.Load(ctx, conv.ID())
			if err != nil {
				t.Fatal(err)
			}
			info, err := r.Info(ctx, conv.ID())
			if err != nil {
				t.Fatal(err)
			}
			want := tc.interruption
			if tc.died {
				want = &valueobject.TurnInterruption{Cause: enum.InterruptCauseDied, At: info.UpdatedAt}
			}
			if loaded.Terminal() != tc.loaded {
				t.Fatalf("loaded terminal = %q, want %q", loaded.Terminal(), tc.loaded)
			}
			failure, failed := loaded.Failure()
			if failed != (tc.failure != nil) || failed && failure != *tc.failure {
				t.Fatalf("loaded failure = %+v, %v; want %+v", failure, failed, tc.failure)
			}
			interruption, cut := loaded.Interruption()
			if cut != (want != nil) || cut && interruption != *want {
				t.Fatalf("loaded interruption = %+v, %v; want %+v", interruption, cut, want)
			}
			if !reflect.DeepEqual(info.Failure, tc.failure) || !reflect.DeepEqual(info.Interruption, want) {
				t.Fatalf("info = %+v / %+v; want %+v / %+v", info.Failure, info.Interruption, tc.failure, want)
			}
		})
	}
}

// A cause no build wrote makes Load refuse the room and name the word, while
// Info still answers the room with its terminal word and no interruption.
func TestUnknownInterruptionCauseFailsLoadButNotInfo(t *testing.T) {
	ctx := t.Context()
	r := NewConversationRepository(t.TempDir())
	conv := unsavedRoom(t)
	conv.Interrupt(valueobject.TurnInterruption{Cause: enum.InterruptCauseUser, At: time.Now()})
	if err := r.Save(ctx, conv); err != nil {
		t.Fatal(err)
	}
	meta, err := r.readMeta(conv.ID())
	if err != nil {
		t.Fatal(err)
	}
	meta.Interruption.Cause = "gremlins"
	if err := r.writeMeta(conv.ID(), meta); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Load(ctx, conv.ID()); err == nil || !strings.Contains(err.Error(), `unknown interruption cause "gremlins"`) {
		t.Fatalf("Load = %v, want the unknown cause named", err)
	}
	info, err := r.Info(ctx, conv.ID())
	if err != nil {
		t.Fatal(err)
	}
	if info.Terminal != "interrupted" || info.Interruption != nil {
		t.Fatalf("info = %q %+v, want interrupted with no cause", info.Terminal, info.Interruption)
	}
}
