package appchannel

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	appcontact "github.com/jahrulnr/nusashell/application/contact"
	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repocontact "github.com/jahrulnr/nusashell/infrastructure/repository/contact"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

// A message accepted from an admitted sender who is turned Off or Blocked
// before its turn comes up runs no model and sends the chat nothing (#447):
// the real job and the real contact use case, on both ways a turn's error
// reaches the chat.
func TestRefusedSenderIsSilent(t *testing.T) {
	off, blocked := false, "blocked"
	for name, change := range map[string]appcontact.UpdateInput{
		"off":             {Enabled: &off},
		"off on telegram": {OffChannels: &[]string{"telegram"}},
		"blocked":         {Policy: &blocked},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			e := newGuardE2E(t, func(string, string) stubAnswer { return stubAnswer{choice: "allow", confidence: new(0.9)} }, "first answer", "never sent")
			db, err := store.Open(ctx, filepath.Join(t.TempDir(), "contacts.db"), migration.Files)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { db.Close() })
			repo := repocontact.New(db)
			contacts := appcontact.New(repo, repo, nil)
			ana, err := contacts.Create(ctx, appcontact.CreateInput{Name: "Ana", Policy: "trusted", Identities: []valueobject.ContactIdentity{senderIdentity()}})
			if err != nil {
				t.Fatal(err)
			}
			e.runner.deps.Contacts = contacts
			calls := func() int {
				e.svc.mu.Lock()
				defer e.svc.mu.Unlock()
				return e.svc.calls
			}

			e.app.process(ctx, msg("42", "m-1", "first"))
			if got := e.ch.take(); len(got) != 1 || got[0] != "42: first answer" {
				t.Fatalf("admitted turn sent %q", got)
			}
			before := calls()
			if _, err := contacts.Update(ctx, ana.ID, change); err != nil {
				t.Fatal(err)
			}

			// The channel app admitted this one just before the change: its
			// error comes back through runTurn.
			e.app.process(ctx, msg("42", "m-2", "second"))
			if got := e.ch.take(); len(got) != 0 {
				t.Fatalf("runTurn sent %q", got)
			}

			// One that waited in the queue: its error comes through TurnFinished.
			surface := &turnSurface{}
			deps := e.runner.deps
			deps.TurnSurface = surface
			source := valueobject.NewChatSource("telegram", "Ana", false, "", 0)
			source.Actor = &valueobject.ChannelActor{ChatID: "42", Identities: []valueobject.ContactIdentity{senderIdentity()}}
			origin := valueobject.TurnOrigin{Kind: enum.TurnOriginChannel, Name: "telegram"}
			j := &appjob.Send{Deps: deps, Ctx: ctx, Receipt: appjob.NewPersistenceReceipt(), Message: "third",
				Opts: appjob.SendOptions{Chat: &source, Origin: origin, LiveTurn: "t_queued"}, Result: make(chan error, 1)}
			j.Bind(e.runner.convID, nil)
			err = j.Execute(ctx)
			if apperror.As(err).Code() != appcontact.CodeSenderRefused {
				t.Fatalf("queued turn = %v, want %s", err, appcontact.CodeSenderRefused)
			}
			e.app.TurnFinished(e.runner.convID, "send", origin, false, err, surface.last(t))
			if got := e.ch.take(); len(got) != 0 {
				t.Fatalf("TurnFinished sent %q", got)
			}
			if after := calls(); after != before {
				t.Fatalf("the model ran for a refused sender: %d calls, want %d", after, before)
			}

			// Any other refusal still says why.
			e.app.TurnFinished(e.runner.convID, "send", origin, false,
				apperror.NewCoded(403, "channel_access", "this contact cannot use the room's workspace", nil), surface.last(t))
			if got := e.ch.take(); len(got) != 1 || !strings.HasPrefix(got[0], "42: That did not go through: ") {
				t.Fatalf("channel_access sent %q", got)
			}
		})
	}
}
