package skill

import (
	"context"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// ranRound is an assistant reply that made one model call with input, which
// succeeded with output.
func ranRound(t *testing.T, id, name, input, output string) entity.Message {
	t.Helper()
	m := newMsg(t, id, enum.RoleAssistant, "")
	tc, err := entity.NewToolCall(id+"-call", name, input, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.AddToolCall(tc); err != nil {
		t.Fatal(err)
	}
	if err := m.SetToolOutput(tc.ID(), output); err != nil {
		t.Fatal(err)
	}
	m.SetFinishReason(enum.FinishReasonToolCalls)
	return m
}

func emptyWorld() *decideWorld {
	return &decideWorld{proposals: map[string]*aggregate.SkillProposal{}, rows: map[string]*aggregate.SkillOwnership{}, files: map[string]string{}}
}

// The method is what was run, so the digest carries each call's input — and
// masks a secret inside it, because the digest leaves for the utility model.
func TestTheDigestShowsWhatACallRanWithSecretsMasked(t *testing.T) {
	turn := room(t,
		newMsg(t, "m1", enum.RoleUser, "the integration tests flaked again, rerun them"),
		ranRound(t, "m2", "bash", `{"command":"TZ=UTC go test ./integration/... -token sk-abcdefghijklmnop"}`, "PASS"),
		finalReply(t, "m3", "green under TZ=UTC"),
	)
	gen := &candidateGen{reply: `{"ops": []}`}
	if outcome := Candidate(context.Background(), candidateDeps(emptyWorld(), gen), candidateInput(turn)); outcome != CandidateNone {
		t.Fatalf("outcome %s, want none", outcome)
	}
	if !strings.Contains(gen.user, "TZ=UTC go test ./integration/...") {
		t.Errorf("the call's input is not in the digest:\n%s", gen.user)
	}
	if strings.Contains(gen.user, "sk-abcdefghijklmnop") {
		t.Errorf("a secret in the call's input reached the model:\n%s", gen.user)
	}
}

// The turns before this one ride as context, so the model sees what was
// tried before the correction — but a call there is never evidence.
func TestEarlierTurnsAreContextNotEvidence(t *testing.T) {
	turn := room(t,
		newMsg(t, "m1", enum.RoleUser, "deploy the site"),
		ranRound(t, "m2", "bash", `{"command":"rsync -a dist/ web:/srv/site"}`, "sent 12 files"),
		finalReply(t, "m3", "deployed"),
		newMsg(t, "m4", enum.RoleUser, "now tell me the time"),
		finalReply(t, "m5", "it is noon"),
	)
	gen := &candidateGen{reply: `{"ops": [{"op": "create", "kind": "tool", "name": "deploy-site",
		"description": "Use when deploying the static site",
		"body": "## Steps\n1. Build with \u0060make dist\u0060.\n2. Sync with \u0060rsync -a dist/ web:/srv/site\u0060.\n\n## Verify\n\u0060curl -I\u0060 answers 200.\n\n## Verified\n- verified against the turn's evidence.",
		"reason": "it worked", "evidence": {"kind": "call", "call": "m2-call", "tool": "bash"}}]}`}
	w := emptyWorld()
	outcome := Candidate(context.Background(), candidateDeps(w, gen), candidateInput(turn))
	if !strings.Contains(gen.users[0], "<earlier_turns>") || !strings.Contains(gen.users[0], "rsync -a dist/ web:/srv/site") {
		t.Errorf("the earlier turn's call is not in the context:\n%s", gen.users[0])
	}
	if outcome != CandidateRejected || len(w.proposals) != 0 {
		t.Errorf("outcome %s with %d proposals; a call of an earlier turn must not prove a skill", outcome, len(w.proposals))
	}
}

// A patch replaces the whole body, so the prompt carries the target's current
// text — first when the turn read it — and the patch is written against it.
func TestAPatchSeesTheTextOfTheSkillTheTurnUsed(t *testing.T) {
	w, gen := candidatePatchWorld(t, "rd1", "rd1")
	turn := room(t,
		newMsg(t, "m1", enum.RoleUser, candidateOwnerLine),
		ranRound(t, "m2", "read_skill", `{"name":"pre-commit-tests"}`, "the skill"),
		finalReply(t, "m3", "done, the tests are green"),
	)
	if outcome := Candidate(context.Background(), candidateDeps(w, gen), candidateInput(turn)); outcome != CandidateApplied {
		t.Fatalf("outcome %s, want the patch stored", outcome)
	}
	if !strings.Contains(gen.user, `<skill name="pre-commit-tests" used-this-turn>`) {
		t.Errorf("the used skill's text is not in the prompt:\n%s", gen.user)
	}
}

// A refused draft gets one repair: the second answer reads the rules the
// first broke, and the validator judges it the same way.
func TestARefusedDraftIsRepairedOnce(t *testing.T) {
	thin := `{"ops": [{"op": "create", "kind": "method", "name": "pre-commit-tests",
		"description": "Use when committing code, to verify the tests first",
		"body": "## Steps\n1. run the tests\n2. commit only when they pass",
		"reason": "the owner said so", "evidence": {"kind": "quote", "quote": "run the tests before you commit"}}]}`
	gen := &candidateGen{replies: []string{thin, candidateCreateReply()}}
	w := emptyWorld()
	outcome := Candidate(context.Background(), candidateDeps(w, gen), candidateInput(candidateRoom(t, candidateOwnerLine)))
	if outcome != CandidateApplied || gen.calls != 2 {
		t.Fatalf("outcome %s after %d calls, want stored after the one repair", outcome, gen.calls)
	}
	repair := gen.users[1]
	for _, want := range []string{"<your_answer>", "<refused>", string(aggregate.SkillRuleProcedureVerify), string(aggregate.SkillRuleProcedureConcrete)} {
		if !strings.Contains(repair, want) {
			t.Errorf("the repair prompt lacks %q:\n%s", want, repair)
		}
	}
}
