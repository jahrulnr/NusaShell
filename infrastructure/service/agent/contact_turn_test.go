package agent

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// countingProfile is an OwnerProfile that counts reads, so a test can prove
// a contact turn never touched the owner's profile.
type countingProfile struct {
	reads atomic.Int32
}

func (p *countingProfile) Read(context.Context) (string, string, error) {
	p.reads.Add(1)
	return "owner", "soul", nil
}

func (p *countingProfile) Write(context.Context, string, string) error { return nil }

func (p *countingProfile) WriteIfUnchanged(context.Context, string, string, string) (bool, error) {
	return true, nil
}

// A contact turn (AlwaysAsk) opens a fresh session that cannot resume the
// owner's, pins the agent's advertised ask mode so permission callbacks
// fire even when the room's picks say bypass, answers through the turn's
// approver, and leaves the owner's session handle — profile, transcript,
// and stored session — exactly as the owner left it.
func TestContactTurnAlwaysAskAndIsolation(t *testing.T) {
	profile := &countingProfile{}
	rt, in := setupWith(t, "hello", Options{
		ClientName: "nusashell-test", ClientVersion: "0", Profile: profile,
	})
	allow := func(_ context.Context, req valueobject.ApprovalRequest) (string, error) {
		opt, _ := req.AutoAnswer(enum.ApprovalPolicyAutoAll)
		return opt.ID, nil
	}
	// The owner's first turn runs the agent's bypass mode through the
	// prompt's own picks — the fixture must prove the mode applied, not
	// just that a stored pick exists.
	in.Options = valueobject.ConfigSelections{{ID: "mode", Value: "bypass"}}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := rt.Prompt(ctx, in, nil, allow); err != nil {
		t.Fatal(err)
	}
	ownerSession := in.Conversation.AgentSession()
	if ownerSession == "" {
		t.Fatal("owner turn recorded no session")
	}
	profileReads := profile.reads.Load()
	if profileReads == 0 {
		t.Fatal("the owner turn never read the profile — the isolation check below proves nothing")
	}
	opts, state, _, err := rt.Options(ctx, in.Agent, in.Conversation.ID(), "")
	if err != nil || state != dservice.OptionsReady {
		t.Fatalf("owner options = %v, %v, %v", opts, state, err)
	}
	modeBypass := false
	for _, o := range opts {
		if o.Category == "mode" && o.Current == "bypass" {
			modeBypass = true
		}
	}
	if !modeBypass {
		t.Fatalf("owner mode option = %+v, want current bypass", opts)
	}

	// The room's stored picks would run the agent in bypass; the contact
	// turn must not replay them and must prove ask mode instead.
	if err := in.Conversation.SetAgentOption("mode", "bypass"); err != nil {
		t.Fatal(err)
	}

	user, err := entity.NewMessage(enum.RoleUser, "mode-switch-test")
	if err != nil {
		t.Fatal(err)
	}
	in.Conversation.Append(user)
	restricted := in
	restricted.Inputs = []entity.Message{user}
	restricted.AlwaysAsk = true
	// The job withholds Transcript for a contact turn; the runtime's recap
	// then reads only the room's filtered ReplayWindow.
	// Scoped rules with no owner memory: the profile must not be read.
	rules := valueobject.AccessRules{
		Tools:   []valueobject.AccessCategory{valueobject.AccessReadWorkspace, valueobject.AccessWriteWorkspace},
		Folders: []string{in.Workspace},
	}
	sctx, scancel := context.WithTimeout(dservice.WithContactAccess(context.Background(), rules), 30*time.Second)
	defer scancel()
	var asked atomic.Int32
	var sessionChecked atomic.Bool
	approve := func(_ context.Context, req valueobject.ApprovalRequest) (string, error) {
		n := asked.Add(1)
		if sessionChecked.CompareAndSwap(false, true) {
			// Mid-turn, under the live session's own locks: the contact
			// session must show an always-ask mode, and the owner's ACP
			// session id must be gone from the process's live map.
			rt.mu.Lock()
			s := rt.sessions[in.Conversation.ID()]
			rt.mu.Unlock()
			if s == nil {
				t.Error("no live session while the contact turn asked")
			} else {
				s.mu.Lock()
				live := sessionOptions(s.configs, s.modes)
				s.mu.Unlock()
				askMode := false
				for _, o := range live {
					if o.Category != "mode" {
						continue
					}
					for _, v := range alwaysAskValues {
						if o.Current == v {
							askMode = true
						}
					}
				}
				if !askMode {
					t.Errorf("contact session options = %+v, want an always-ask mode current", live)
				}
				s.proc.mu.Lock()
				_, stolen := s.proc.sessions[ownerSession]
				s.proc.mu.Unlock()
				if stolen {
					t.Error("the owner's ACP session id is still live in the contact turn's process")
				}
			}
		}
		if n == 1 {
			opt, _ := req.AllowAnswer()
			return opt.ID, nil
		}
		opt, _ := req.RejectAnswer()
		return opt.ID, nil
	}
	if err := rt.Prompt(sctx, restricted, nil, approve); err != nil {
		t.Fatal(err)
	}
	if asked.Load() != 2 {
		t.Fatalf("permission callbacks = %d, want exactly the fixture's two tool asks — ask mode was not forced", asked.Load())
	}
	last := in.Conversation.Last()
	if got := last.Content(); !strings.Contains(got, "Permission was denied") {
		t.Fatalf("answer = %q, want the rejected tool's stop", got)
	}
	if in.Conversation.AgentSession() != ownerSession {
		t.Fatalf("contact turn stored session %q over the owner's %q", in.Conversation.AgentSession(), ownerSession)
	}
	if profile.reads.Load() != profileReads {
		t.Fatal("restricted turn read the owner profile without owner memory")
	}

	// SetOption is pinned for the whole contact turn's session lifetime is
	// covered by the 409 path; the owner path below proves the room's own
	// session still resumes and answers.
	user2, err := entity.NewMessage(enum.RoleUser, "write a poem")
	if err != nil {
		t.Fatal(err)
	}
	in.Conversation.Append(user2)
	in.Inputs = []entity.Message{user2}
	ctx2, cancel2 := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel2()
	if err := rt.Prompt(ctx2, in, nil, allow); err != nil {
		t.Fatal(err)
	}
	if in.Conversation.AgentSession() != ownerSession {
		t.Fatalf("owner session changed to %q after the contact turn", in.Conversation.AgentSession())
	}
	if !strings.Contains(in.Conversation.Last().Content(), "quiet tide") {
		t.Fatalf("owner answer = %q", in.Conversation.Last().Content())
	}
	t.Logf("owner mode bypass, contact mode ask; %d requests answered; owner session restored", asked.Load())
}
