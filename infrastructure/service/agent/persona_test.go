package agent

import (
	"context"
	"strings"
	"testing"
)

// The persona reaches the session with the prompt after each switch and not
// again while it stays; going back to none revokes it in words.
func TestPersonaIsToldOnlyWhenItChanges(t *testing.T) {
	_, in := setup(t, "hi")
	trace := traceTo(t, in.Agent, map[string]string{})
	rt := New(Options{ClientName: "nusashell-test", ClientVersion: "0"})
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })
	ctx := timeout(t)
	steps := []struct{ persona, text string }{
		{"# Persona: Researcher\n\nCite sources.", "one"},
		{"# Persona: Researcher\n\nCite sources.", "two"},
		{"# Persona: Agent\n\nRun the tests.", "three"},
		{"", "four"},
		{"", "five"},
	}
	for i, st := range steps {
		if i > 0 {
			next(t, &in, st.text)
		}
		in.Persona = st.persona
		if err := rt.Prompt(ctx, in, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	var got []string
	for l := range strings.SplitSeq(readTrace(t, trace), "\n") {
		if p, ok := strings.CutPrefix(l, "prompt_start "); ok {
			got = append(got, p)
		}
	}
	if len(got) != len(steps) {
		t.Fatalf("prompts = %d, want %d", len(got), len(steps))
	}
	want := []string{"Cite sources.", "", "Run the tests.", "switched this thread back to the default assistant", ""}
	for i, w := range want {
		told := strings.Contains(got[i], "Persona from NusaShell")
		if told != (w != "") || (w != "" && !strings.Contains(got[i], w)) {
			t.Fatalf("prompt %d = %q; want persona %q", i+1, got[i], w)
		}
	}
}
