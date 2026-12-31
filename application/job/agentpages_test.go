package job

import (
	"context"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// fakeAgentPages records the watches a turn asks for and the turn
// beginnings it announces.
type fakeAgentPages struct {
	convIDs  []string
	agentIDs []string
	begins   []string
}

func (f *fakeAgentPages) WatchAgentPages(_ context.Context, convID, agentID string) dservice.AgentPageWatch {
	f.convIDs = append(f.convIDs, convID)
	f.agentIDs = append(f.agentIDs, agentID)
	return fakeAgentPageWatch{}
}

func (f *fakeAgentPages) BeginAgentPageTurn(convID string) { f.begins = append(f.begins, convID) }

func (f *fakeAgentPages) NoteAgentRun(string, string) func() { return func() {} }

type fakeAgentPageWatch struct{}

func (fakeAgentPageWatch) Started()                 {}
func (fakeAgentPageWatch) Report(string)            {}
func (fakeAgentPageWatch) ReportMCP(string, string) {}
func (fakeAgentPageWatch) ReportFile(string)        {}
func (fakeAgentPageWatch) TakeNotes() []string      { return nil }
func (fakeAgentPageWatch) Finish(func(string))      {}

func agentPageTestConv(t *testing.T) *aggregate.Conversation {
	t.Helper()
	conv, err := aggregate.NewConversation("c_pages")
	if err != nil {
		t.Fatal(err)
	}
	return conv
}

var agentPageWeb = valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}

func TestStartAgentPageWatchOnlyForQualifyingTurns(t *testing.T) {
	local := EnvironmentBundle{}
	remote := EnvironmentBundle{MachineName: "builder"}

	t.Run("web turn of an owner room watches", func(t *testing.T) {
		pages := &fakeAgentPages{}
		d := Deps{AgentPages: pages}
		conv := agentPageTestConv(t)
		ctx, w := d.startAgentPageWatch(context.Background(), "c_pages", conv, local, agentPageWeb, "")
		if w == nil {
			t.Fatal("a web turn must get a page watch")
		}
		if agentPageWatchFrom(ctx) == nil {
			t.Fatal("the watch must ride the turn's context")
		}
		if len(pages.convIDs) != 1 || pages.convIDs[0] != "c_pages" {
			t.Fatalf("watches = %v, want [c_pages]", pages.convIDs)
		}
	})

	t.Run("non-web origins never watch", func(t *testing.T) {
		for _, kind := range []enum.TurnOriginKind{
			enum.TurnOriginChannel, enum.TurnOriginAutomation,
			enum.TurnOriginConversation, enum.TurnOriginCompletion,
		} {
			pages := &fakeAgentPages{}
			d := Deps{AgentPages: pages}
			conv := agentPageTestConv(t)
			_, w := d.startAgentPageWatch(context.Background(), "c_pages", conv, local,
				valueobject.TurnOrigin{Kind: kind}, "")
			if w != nil {
				t.Fatalf("origin %s must not watch", kind)
			}
		}
	})

	t.Run("a contact-scoped turn never watches", func(t *testing.T) {
		pages := &fakeAgentPages{}
		d := Deps{AgentPages: pages}
		conv := agentPageTestConv(t)
		ctx := dservice.WithContactAccess(context.Background(), valueobject.AccessRules{})
		_, w := d.startAgentPageWatch(ctx, "c_pages", conv, local, agentPageWeb, "")
		if w != nil {
			t.Fatal("a contact's turn must not watch")
		}
	})

	t.Run("a sandboxed room never watches", func(t *testing.T) {
		pages := &fakeAgentPages{}
		d := Deps{AgentPages: pages}
		conv := agentPageTestConv(t)
		if err := conv.SetSandboxed(); err != nil {
			t.Fatal(err)
		}
		_, w := d.startAgentPageWatch(context.Background(), "c_pages", conv, local, agentPageWeb, "")
		if w != nil {
			t.Fatal("a sandboxed room must not watch")
		}
	})

	t.Run("a remote machine's turn never watches", func(t *testing.T) {
		pages := &fakeAgentPages{}
		d := Deps{AgentPages: pages}
		conv := agentPageTestConv(t)
		_, w := d.startAgentPageWatch(context.Background(), "c_pages", conv, remote, agentPageWeb, "")
		if w != nil {
			t.Fatal("loopback on another machine is not this host's")
		}
	})

	t.Run("nil port watches nothing", func(t *testing.T) {
		d := Deps{}
		conv := agentPageTestConv(t)
		_, w := d.startAgentPageWatch(context.Background(), "c_pages", conv, local, agentPageWeb, "")
		if w != nil {
			t.Fatal("no port wired must mean no watch")
		}
	})
}

// Every Send retires the room's previous page watcher right after the
// turn gate — web or not, watching or not — so a stale tail never
// outlives its turn. The send below fails on its missing provider, which
// is late enough: the begin already ran.
func TestSendBeginsAgentPageTurnForEveryOrigin(t *testing.T) {
	for _, kind := range []enum.TurnOriginKind{
		enum.TurnOriginWeb, enum.TurnOriginChannel,
		enum.TurnOriginAutomation, enum.TurnOriginConversation,
	} {
		t.Run(kind.String(), func(t *testing.T) {
			d := hydrationDeps(t, nil)
			pages := &fakeAgentPages{}
			d.AgentPages = pages
			j := &Send{Deps: d, Ctx: t.Context(), Receipt: NewPersistenceReceipt(),
				ProviderID: "ghost", ModelID: "m9", Message: "hi",
				Opts: SendOptions{Origin: valueobject.TurnOrigin{Kind: kind}}}
			j.Result = make(chan error, 1)
			j.Bind("room_begin", nil)
			_ = j.Execute(t.Context())
			<-j.Result
			if len(pages.begins) != 1 || pages.begins[0] != "room_begin" {
				t.Fatalf("BeginAgentPageTurn calls = %v, want [room_begin]", pages.begins)
			}
			if kind != enum.TurnOriginWeb && len(pages.convIDs) != 0 {
				t.Fatalf("non-web origin %s asked for a watch: %v", kind, pages.convIDs)
			}
		})
	}
}
