package agent

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoprofile "github.com/jahrulnr/nusashell/infrastructure/repository/profile"
)

const profileHead = "Owner profile from NusaShell"

// profileRig is the fake agent behind a runtime that reads the owner profile
// from a store, the way the composition wires it. sent answers the prompts
// the agent received, in order.
func profileRig(t *testing.T, text string) (*Runtime, dservice.AgentPrompt, *repoprofile.Store, func() []string) {
	t.Helper()
	store := repoprofile.New(t.TempDir())
	writeProfile(t, store, "Answer in casual Indonesian.")
	if err := store.Write(t.Context(), valueobject.OwnerUserFile, "I am Jahrul."); err != nil {
		t.Fatal(err)
	}
	_, in := setup(t, text)
	trace := traceTo(t, in.Agent, map[string]string{})
	rt := New(Options{ClientName: "nusashell-test", ClientVersion: "0", Profile: store, Timezone: func() string { return "Asia/Jakarta" }})
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })
	sent := func() []string {
		var out []string
		for l := range strings.SplitSeq(readTrace(t, trace), "\n") {
			if p, ok := strings.CutPrefix(l, "prompt_start "); ok {
				out = append(out, p)
			}
		}
		return out
	}
	return rt, in, store, sent
}

func writeProfile(t *testing.T, store *repoprofile.Store, soul string) {
	t.Helper()
	if err := store.Write(t.Context(), valueobject.OwnerSoulFile, soul); err != nil {
		t.Fatal(err)
	}
}

// The profile reaches the session ahead of its first prompt, and again only
// after the owner changes it; a prompt the agent refused leaves it owed, so
// the next prompt carries it.
func TestOwnerProfileIsOwedUntilAPromptIsAnswered(t *testing.T) {
	rt, in, store, sent := profileRig(t, "prompt-fails")
	ctx := timeout(t)
	if err := rt.Prompt(ctx, in, nil, nil); err == nil {
		t.Fatal("the failing prompt succeeded")
	}
	next(t, &in, "hello")
	if err := rt.Prompt(ctx, in, nil, nil); err != nil {
		t.Fatal(err)
	}
	next(t, &in, "and again")
	if err := rt.Prompt(ctx, in, nil, nil); err != nil {
		t.Fatal(err)
	}
	writeProfile(t, store, "Answer in formal English.")
	next(t, &in, "now")
	if err := rt.Prompt(ctx, in, nil, nil); err != nil {
		t.Fatal(err)
	}
	got := sent()
	if len(got) != 4 {
		t.Fatalf("prompts = %q; want four", got)
	}
	for i, want := range []string{"Answer in casual Indonesian.", "Answer in casual Indonesian.", "", "Answer in formal English."} {
		carried := strings.Contains(got[i], profileHead)
		if carried != (want != "") || (want != "" && (!strings.Contains(got[i], want) || !strings.Contains(got[i], "Owner's time zone: Asia/Jakarta"))) {
			t.Fatalf("prompt %d = %q; want profile %q", i+1, got[i], want)
		}
	}
}

// A prompt refused because the session is busy never renders, so it takes
// nothing the agent is still owed — the session's instructions, the recap,
// the owner profile. The held turn is a slash command, which carries none of
// it, so all of it is still owed when the busy prompt comes, and the prompt
// after them carries it.
func TestOwnerProfileSurvivesABusyRefusalAndACommand(t *testing.T) {
	rt, in, store, sent := profileRig(t, "/steer-hold")
	ctx := timeout(t)
	convID := in.Conversation.ID()
	held := make(chan error, 1)
	go func() { held <- rt.Prompt(ctx, in, nil, nil) }()
	var acpID string
	deadline := time.Now().Add(5 * time.Second)
	for {
		rt.mu.Lock()
		s := rt.sessions[convID]
		rt.mu.Unlock()
		if s != nil && s.activeTurn() != nil {
			acpID = s.acpID
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the holding turn never started")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// The busy prompt is the same room as the hub would load it again: its
	// own copy, so the test does not share the held turn's aggregate.
	copyRoom, err := aggregate.NewConversation(convID)
	if err != nil {
		t.Fatal(err)
	}
	if err := copyRoom.BindAgent(in.Agent.ID()); err != nil {
		t.Fatal(err)
	}
	copyRoom.SetAgentSession(acpID)
	busy := in
	busy.Conversation = copyRoom
	next(t, &busy, "while busy")
	writeProfile(t, store, "Answer in formal English.")
	if err := rt.Prompt(ctx, busy, nil, nil); apperror.As(err).StatusCode() != 409 {
		t.Fatalf("prompt on a busy session = %v; want 409", err)
	}
	if err := <-held; err != nil {
		t.Fatal(err)
	}
	next(t, &in, "/compact")
	if err := rt.Prompt(ctx, in, nil, nil); err != nil {
		t.Fatal(err)
	}
	next(t, &in, "after")
	if err := rt.Prompt(ctx, in, nil, nil); err != nil {
		t.Fatal(err)
	}
	got := sent()
	if len(got) != 3 {
		t.Fatalf("prompts = %q; want the held command, /compact, and the one after", got)
	}
	for i, cmd := range []string{"/steer-hold", "/compact"} {
		if text := strings.TrimSpace(strings.SplitN(got[i], " ", 2)[1]); !strings.HasPrefix(text, cmd) {
			t.Fatalf("command %d = %q; want %s alone", i+1, got[i], cmd)
		}
	}
	after := got[2]
	if !strings.Contains(after, "Standing instructions for this session") || !strings.Contains(after, profileHead) ||
		!strings.Contains(after, "Answer in formal English.") || !strings.HasSuffix(after, "after") {
		t.Fatalf("after = %q; want the instructions and the profile the busy prompt left owed", after)
	}
}

// The learned about block rides the owner record, byte for byte, after it;
// the style block belongs to the persona section and never appears here.
func TestProfileRecordAppendsLearnedAbout(t *testing.T) {
	store := repoprofile.New(t.TempDir())
	if err := store.Write(t.Context(), valueobject.OwnerSoulFile, "Be brief."); err != nil {
		t.Fatal(err)
	}
	if err := store.Write(t.Context(), valueobject.OwnerUserFile, "I am Jahrul."); err != nil {
		t.Fatal(err)
	}
	rt := New(Options{
		ClientName: "nusashell-test", ClientVersion: "0", Profile: store,
		Timezone: func() string { return "Asia/Jakarta" },
		LearnedBlocks: func(context.Context) (string, string, error) {
			return "## Learned about the owner\n\nTaken from the owner's own messages.\n\n- likes concise answers",
				"## Learned style\n\n- answer in Indonesian", nil
		},
	})
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })

	record, has := rt.profileRecord(t.Context(), quietSession())
	if !has {
		t.Fatal("profile record unavailable")
	}
	about := strings.Index(record, "## Learned about the owner")
	soul := strings.Index(record, "Be brief.")
	if soul < 0 || about < soul || !strings.HasSuffix(record, "- likes concise answers") {
		t.Fatalf("record = %q; want the about block after the profile", record)
	}
	if strings.Contains(record, "## Learned style") {
		t.Fatalf("the style block leaked into the profile record:\n%s", record)
	}
}

// A learned-lines read failure drops only the about block: the owner
// profile record is still delivered, matching the harness owner tool.
func TestProfileRecordLearnedErrorKeepsRecord(t *testing.T) {
	store := repoprofile.New(t.TempDir())
	if err := store.Write(t.Context(), valueobject.OwnerSoulFile, "Be brief."); err != nil {
		t.Fatal(err)
	}
	boom := errors.New("learned store gone")
	rt := New(Options{
		ClientName: "nusashell-test", ClientVersion: "0", Profile: store,
		LearnedBlocks: func(context.Context) (string, string, error) {
			return "## Learned about the owner\n\n- about", "## Learned style\n\n- style", boom
		},
	})
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })
	record, has := rt.profileRecord(t.Context(), quietSession())
	if !has || !strings.Contains(record, "Be brief.") {
		t.Fatalf("record = %q, %v; want the profile delivered without the learned block", record, has)
	}
	if strings.Contains(record, "## Learned") {
		t.Fatalf("learned text leaked into the record:\n%s", record)
	}
}
