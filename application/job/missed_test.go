package job

import (
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

const diedMark = "interrupted — nusashell died before this tool finished"

// talk builds messages from short notation, one string per message: "u:text"
// is a prompt, "a:" a reply whose parts are split by "|": "#id=output" is a
// call ("#id!" one cut by the death, "#id?" one the history leaves open), "~"
// reasoning, ">text" a steered line, and everything else text. "e:text" is an
// earlier catch-up's line.
func talk(t *testing.T, lines ...string) []entity.Message {
	t.Helper()
	var out []entity.Message
	for _, line := range lines {
		kind, body, _ := strings.Cut(line, ":")
		if kind != "a" {
			m, err := entity.NewMessage(enum.RoleUser, body)
			if err != nil {
				t.Fatal(err)
			}
			if kind == "e" {
				m.SetUserType(enum.LLMUserTypeEvent)
				m.SetEvent(valueobject.NewSystemEvent("", catchUpSource, enum.EventRoutine, "x"))
			}
			out = append(out, m)
			continue
		}
		m, _ := entity.NewMessage(enum.RoleAssistant, "")
		var parts []entity.MessagePart
		var text strings.Builder
		for p := range strings.SplitSeq(body, "|") {
			switch {
			case p == "":
			case p == "~":
				parts = append(parts, entity.MessagePart{Kind: entity.MessagePartReasoning, Text: "hm"})
			case p[0] == '>':
				parts = append(parts, entity.MessagePart{Kind: entity.MessagePartSteer, Text: p[1:]})
			case p[0] == '#':
				id, output, _ := strings.Cut(p[1:], "=")
				failed := false
				if cut, ok := strings.CutSuffix(id, "!"); ok {
					id, output, failed = cut, strings.TrimSpace(output+"\n"+diedMark), true
				} else if open, ok := strings.CutSuffix(id, "?"); ok {
					id, output, failed = open, dservice.MissingToolResult, true
				}
				c, err := entity.NewToolCall(id, "run", "{}", enum.TooltypeDelegated)
				if err != nil {
					t.Fatal(err)
				}
				c.SetFailed(failed)
				c.SetStoredOutput(output, "")
				if err := m.AddToolCall(c); err != nil {
					t.Fatal(err)
				}
				parts = append(parts, entity.MessagePart{Kind: entity.MessagePartToolCall, ToolCallID: id})
			default:
				text.WriteString(p)
				parts = append(parts, entity.MessagePart{Kind: entity.MessagePartText, Text: p})
			}
		}
		m.SetContent(text.String())
		m.SetParts(parts)
		out = append(out, m)
	}
	return out
}

// told writes messages back in that notation.
func told(messages []entity.Message) string {
	var out []string
	for _, m := range messages {
		if m.Role() == enum.RoleUser {
			out = append(out, "u:"+m.Content())
			continue
		}
		calls := map[string]string{}
		for _, c := range m.ToolCalls() {
			calls[c.ID()] = c.Output()
		}
		var parts []string
		for _, p := range m.Parts() {
			switch p.Kind {
			case entity.MessagePartToolCall:
				parts = append(parts, "#"+p.ToolCallID+"="+calls[p.ToolCallID])
			case entity.MessagePartReasoning:
				parts = append(parts, "~")
			default:
				parts = append(parts, p.Text)
			}
		}
		out = append(out, "a:"+strings.Join(parts, "|"))
	}
	return strings.Join(out, "\n")
}

func TestFindMissed(t *testing.T) {
	type list = []string
	for _, tc := range []struct {
		name            string
		thread, history list
		want            string // the messages to add
		results         string // "id=output" of the filled calls
		refused         bool
	}{
		{
			name:    "the rest of a reply cut in its text",
			thread:  list{"u:hi", "a:Hello.", "u:explain", "a:First part.\n\nSecond pa"},
			history: list{"u:[rules] hi", "a:Hello.", "u:[rules] explain", "a:First part.\n\nSecond part, whole.|#t1=ok"},
			want:    "a:Second part, whole.|#t1=ok",
		}, {
			name:    "a reply cut before its first word",
			thread:  list{"u:hi"},
			history: list{"u:[rules] hi", "a:~|Hello."},
			want:    "a:~|Hello.",
		}, {
			name:    "nothing more than the thread has",
			thread:  list{"u:hi", "a:Hello.\n|#t1=ok|Done."},
			history: list{"u:hi", "a:Hello.|#t1=ok|Done.\n"},
		}, {
			name:    "the thread holds more than the agent wrote down",
			thread:  list{"u:hi", "a:|#t1=ok|Now the second|#t2!"},
			history: list{"u:hi", "a:|#t1=ok|Now the sec"},
		}, {
			name:    "a cut call gets its result, and what was seen of it stays",
			thread:  list{"u:go", "a:|#t1!=line 1|#t2!=odd"},
			history: list{"u:go", "a:|#t1=line 1\nline 2|#t2=result|Done."},
			want:    "a:Done.", results: "t1=line 1\nline 2 t2=odd\n\nresult",
		}, {
			name:    "a call the agent left open too stays as it is",
			thread:  list{"u:go", "a:|#t1!"},
			history: list{"u:go", "a:|#t1?"},
		}, {
			name:    "parallel calls finish in another order",
			thread:  list{"u:go", "a:|#t1!|#t2!"},
			history: list{"u:go", "a:|#t2=b|#t1=a|Both ran."},
			want:    "a:Both ran.", results: "t1=a t2=b",
		}, {
			name:    "whole turns from another client",
			thread:  list{"u:go", "a:Done."},
			history: list{"u:go", "a:Done.", "u:and docs", "a:|#t1=ok|Docs too."},
			want:    "u:and docs\na:#t1=ok|Docs too.",
		}, {
			name:    "a steered line is not repeated as a prompt",
			thread:  list{"u:go", "a:|#t1=ok|On it.|>also lint|Lin"},
			history: list{"u:go", "a:|#t1=ok|On it.", "u:also lint", "a:Linted."},
			want:    "a:Linted.",
		}, {
			name:    "an earlier catch-up is not repeated",
			thread:  list{"u:go", "a:One.\n\nTw", "e:went on", "a:Two.", "u:more", "a:Three"},
			history: list{"u:go", "a:One.\n\nTwo.", "u:more", "a:Three."},
			want:    "a:Three.",
		}, {
			name:    "asked again after a catch-up that was cut itself",
			thread:  list{"u:go", "a:One.\n\nTw", "e:went on", "a:Two."},
			history: list{"u:go", "a:One.\n\nTwo.|#t1=ok"},
			want:    "a:#t1=ok",
		}, {
			name:    "a prompt the agent never got, though an old one holds its words",
			thread:  list{"u:book it", "a:Booked.", "u:ok", "a:Good.", "u:ok"},
			history: list{"u:book it", "a:Booked.", "u:ok", "a:Good."},
		}, {
			name:    "the same short prompt twice",
			thread:  list{"u:ok", "a:Good.", "u:ok"},
			history: list{"u:ok", "a:Good.", "u:ok", "a:Better."},
			want:    "a:Better.",
		}, {
			name:    "a session that began later in the thread",
			thread:  list{"u:a", "a:From another agent.", "u:b", "a:Be"},
			history: list{"u:recap: From another agent. b", "a:Beta."},
			want:    "a:Beta.",
		}, {
			name:    "another conversation",
			thread:  list{"u:go", "a:Done.", "u:more"},
			history: list{"u:hello", "a:World.", "u:more", "a:Less."},
			refused: true,
		}, {
			name:    "replies that differ",
			thread:  list{"u:go", "a:I will start"},
			history: list{"u:go", "a:Something else entirely"},
			refused: true,
		}, {
			name:    "no prompt to stand on",
			thread:  list{"a:Hello."},
			history: list{"u:hi", "a:Hello."},
			refused: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			thread, history := talk(t, tc.thread...), talk(t, tc.history...)
			got, ok := findMissed(thread, history, diedMark)
			if ok == tc.refused {
				t.Fatalf("lined up = %v; found %q", ok, told(got.messages))
			}
			if told(got.messages) != tc.want {
				t.Errorf("messages:\n%s\nwant:\n%s", told(got.messages), tc.want)
			}
			var results []string
			for _, c := range got.results {
				results = append(results, c.ID()+"="+c.Output())
			}
			if strings.Join(results, " ") != tc.results {
				t.Errorf("results = %q, want %q", results, tc.results)
			}
			if !ok || len(got.messages) == 0 {
				return
			}
			// Once it is in the thread, there is nothing more to find.
			again, ok := findMissed(append(append(thread, talk(t, "e:went on")...), got.messages...), history, diedMark)
			if !ok || len(again.messages) != 0 {
				t.Errorf("a second look lined up %v and found:\n%s", ok, told(again.messages))
			}
		})
	}
}

// A cut inside a code block or a table takes the block up from its start, so
// what follows still reads as one.
func TestResumeAt(t *testing.T) {
	text := "Intro.\n\n```go\na\n\nb\n```\n\nEnd of it."
	for cut, want := range map[string]string{
		"Int":                                 text,
		"Intro.\n\n```go\na\n\nb":             text[strings.Index(text, "```go"):],
		"Intro.\n\n```go\na\n\nb\n```\n\nEnd": "End of it.",
		text:                                  "",
	} {
		if got := text[resumeAt(text, len(cut)):]; got != want {
			t.Errorf("cut after %q resumes at %q", cut, got)
		}
	}
}
