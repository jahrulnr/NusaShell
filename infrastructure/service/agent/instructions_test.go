package agent

import (
	"encoding/json"
	"runtime"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/prompt"
	repoprofile "github.com/jahrulnr/nusashell/infrastructure/repository/profile"
)

type tracedNewSession struct {
	SystemPrompt *struct {
		Mode    string `json:"mode"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	} `json:"systemPrompt"`
}

func sessionSystemPrompt(t *testing.T, trace string) (string, string) {
	t.Helper()
	for line := range strings.SplitSeq(readTrace(t, trace), "\n") {
		raw, ok := strings.CutPrefix(line, "lifecycle session/new ")
		if !ok {
			continue
		}
		var req tracedNewSession
		if err := json.Unmarshal([]byte(raw), &req); err != nil {
			t.Fatalf("session/new trace does not decode: %v\n%s", err, raw)
		}
		if req.SystemPrompt == nil || len(req.SystemPrompt.Content) != 1 {
			t.Fatalf("session/new system prompt = %+v", req.SystemPrompt)
		}
		return req.SystemPrompt.Mode, req.SystemPrompt.Content[0].Text
	}
	t.Fatal("session/new was not traced")
	return "", ""
}

func promptBlockTexts(t *testing.T, trace string) []string {
	t.Helper()
	for line := range strings.SplitSeq(readTrace(t, trace), "\n") {
		raw, ok := strings.CutPrefix(line, "prompt_blocks_json ")
		if !ok {
			continue
		}
		var blocks []struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal([]byte(raw), &blocks); err != nil {
			t.Fatalf("prompt blocks do not decode: %v", err)
		}
		out := make([]string, 0, len(blocks))
		for _, block := range blocks {
			out = append(out, block.Text)
		}
		return out
	}
	t.Fatal("prompt blocks were not traced")
	return nil
}

func instructionProfileStore(t *testing.T) *repoprofile.Store {
	t.Helper()
	store := repoprofile.New(t.TempDir())
	if err := store.Write(t.Context(), valueobject.OwnerSoulFile, "Answer plainly."); err != nil {
		t.Fatal(err)
	}
	if err := store.Write(t.Context(), valueobject.OwnerUserFile, "I am the owner."); err != nil {
		t.Fatal(err)
	}
	return store
}

// A one-off instruction set is the session's whole standing guidance: no
// agent-session prompt, workspace note, builtin-skills note, or owner profile
// joins it. The wire system prompt carries the text byte-for-byte.
func TestInstructionsReplaceSessionGuidanceAndProfile(t *testing.T) {
	rt, in := setup(t, "hello")
	const instructions = "CUSTOM WEB SEARCH INSTRUCTIONS\nStay read-only."
	in.Instructions = instructions
	rt.opts.Profile = instructionProfileStore(t)
	rt.opts.Timezone = func() string { return "Asia/Jakarta" }
	trace := traceTo(t, in.Agent, map[string]string{"FAKE_ACP_SYSTEM_PROMPT": "1", "FAKE_ACP_TRACE_SESSION_PROMPT": "1"})
	if err := rt.Prompt(timeout(t), in, nil, nil); err != nil {
		t.Fatal(err)
	}
	mode, got := sessionSystemPrompt(t, trace)
	if mode != "append" || got != instructions {
		t.Fatalf("system prompt mode/text = %q / %q, want exact instructions", mode, got)
	}
	for _, text := range promptBlockTexts(t, trace) {
		if strings.Contains(text, "Owner profile from NusaShell") || strings.Contains(text, prompt.SystemPrompt("agent-session")) {
			t.Fatalf("one-off prompt carried ordinary guidance or the owner profile: %q", text)
		}
	}
}

// An ordinary room prompt still gets NusaShell's agent-session guidance as
// the system prompt and the owner profile ahead of the first input.
func TestOrdinaryPromptKeepsSessionGuidanceAndProfile(t *testing.T) {
	rt, in := setup(t, "hello")
	rt.opts.Profile = instructionProfileStore(t)
	rt.opts.Timezone = func() string { return "Asia/Jakarta" }
	trace := traceTo(t, in.Agent, map[string]string{"FAKE_ACP_SYSTEM_PROMPT": "1", "FAKE_ACP_TRACE_SESSION_PROMPT": "1"})
	if err := rt.Prompt(timeout(t), in, nil, nil); err != nil {
		t.Fatal(err)
	}
	_, got := sessionSystemPrompt(t, trace)
	if base := prompt.SystemPrompt("agent-session"); !strings.HasPrefix(got, base) || !strings.Contains(got[len(base):], "Workspace OS: "+runtime.GOOS+".") {
		t.Fatalf("ordinary system prompt = %q, want agent-session guidance and workspace OS %q", got, runtime.GOOS)
	}
	var hasProfile bool
	for _, text := range promptBlockTexts(t, trace) {
		hasProfile = hasProfile || strings.Contains(text, "Owner profile from NusaShell")
	}
	if !hasProfile {
		t.Fatalf("ordinary prompt carried no owner profile: %v", promptBlockTexts(t, trace))
	}
}

// The resident role prompt reaches an ACP session for the resident room and
// its heartbeat watch room — the same rooms the API head renders it for —
// and stays out of every other room, including an isolated contact turn.
func TestResidentRolePromptFollowsTheRoom(t *testing.T) {
	resident := prompt.SystemPrompt("resident")
	for _, tc := range []struct {
		name      string
		resident  bool
		watch     bool
		alwaysAsk bool
		want      int
	}{
		{name: "ordinary room", want: 0},
		{name: "resident room", resident: true, want: 1},
		{name: "watch room", watch: true, want: 1},
		{name: "resident room on an isolated turn", resident: true, alwaysAsk: true, want: 0},
		{name: "watch room on an isolated turn", watch: true, alwaysAsk: true, want: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt, in := setup(t, "hello")
			if tc.resident {
				in.Conversation.SetResident(true)
			}
			if tc.watch {
				if err := in.Conversation.SetWatchOf("c_resident"); err != nil {
					t.Fatal(err)
				}
			}
			in.AlwaysAsk = tc.alwaysAsk
			trace := traceTo(t, in.Agent, map[string]string{"FAKE_ACP_SYSTEM_PROMPT": "1", "FAKE_ACP_TRACE_SESSION_PROMPT": "1"})
			if err := rt.Prompt(timeout(t), in, nil, nil); err != nil {
				t.Fatal(err)
			}
			_, got := sessionSystemPrompt(t, trace)
			if n := strings.Count(got, resident); n != tc.want {
				t.Fatalf("resident role prompt count = %d, want %d\nsystem prompt:\n%s", n, tc.want, got)
			}
		})
	}
}
