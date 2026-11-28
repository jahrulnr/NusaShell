package main

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// A head the current writer emits parses back to the same sender, and the
// body after it is the text the sender wrote.
func TestParseHeadRoundTripsTheWriter(t *testing.T) {
	cases := []struct {
		name string
		rel  valueobject.Relay
	}{
		{"label and title", valueobject.NewRelay("c_1", "otter", "Planner")},
		{"label only", valueobject.NewRelay("c_1", "otter", "")},
		{"title only", valueobject.NewRelay("c_1", "", "Planner")},
		{"id only", valueobject.NewRelay("c_1", "", "")},
		{"title carries parentheses", valueobject.NewRelay("c_PVZXD7VN7CLL7YR2RN472F73ET", "ray", "SA · llm-base audit & contracts (round 0)")},
		{"anonymous", valueobject.Relay{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			const body = "ship the repair"
			got := parseHead(tc.rel.Head() + body)
			if !got.headLike || !got.ok {
				t.Fatalf("parse = %+v, want a parsed head", got)
			}
			if got.body != body {
				t.Fatalf("body = %q", got.body)
			}
			if got.prefix != len(tc.rel.Head()) {
				t.Fatalf("prefix = %d, want %d", got.prefix, len(tc.rel.Head()))
			}
			if got.relay != tc.rel {
				t.Fatalf("relay = %+v, want %+v", got.relay, tc.rel)
			}
			if again := got.relay.Head() + got.body; again != tc.rel.Head()+body {
				t.Fatalf("round trip changed the text")
			}
		})
	}
}

// A long title is still one head. The stored name is the bounded one the
// writer would persist; the body is not cut to make the name fit.
func TestParseHeadKeepsTheBodyWhenTheTitleIsBounded(t *testing.T) {
	title := strings.Repeat("nama ", 30)
	rel := valueobject.NewRelay("c_9", "orca", title)
	if utf8.RuneCountInString(rel.Title) > 80 {
		t.Fatalf("writer did not bound the title: %d", utf8.RuneCountInString(rel.Title))
	}
	body := "the real prompt"
	raw := "[From thread @orca " + title + " (c_9)]\n" +
		noticeLead + "c_9" + noticeTail + "\n\n" + body
	got := parseHead(raw)
	if !got.ok || got.body != body {
		t.Fatalf("parse = ok:%v body:%q", got.ok, got.body)
	}
	if got.relay.Title != rel.Title {
		t.Fatalf("stored title = %q, want the bounded title %q", got.relay.Title, rel.Title)
	}
}

func TestParseHeadRejectsAMarkerThatIsNotTheWriterHead(t *testing.T) {
	cases := []string{
		"[From thread @a (c_1)]\nnot the notice\n\nbody",
		"[From thread @a (c_1)]\n" + noticeLead + "c_OTHER" + noticeTail + "\n\nbody",
		"[From thread @a (c_1)]\n" + noticeLead + "c_1" + noticeTail + "\nbody",
		"[From thread no-closing-id\n\nbody",
		"[From thread @ (c_1)]\n" + noticeLead + "c_1" + noticeTail + "\n\nbody",
		"[From another thread]\nbody",
		"owner text that mentions [From thread @a (c_1)] later",
	}
	for _, content := range cases {
		got := parseHead(content)
		if got.ok {
			t.Fatalf("accepted %q", content)
		}
		if strings.HasPrefix(content, "[From thread ") || strings.HasPrefix(content, "[From another thread]") {
			if !got.headLike {
				t.Fatalf("a broken marker was not counted as a head: %q", content)
			}
		} else if got.headLike {
			t.Fatalf("ordinary text counted as a head: %q", content)
		}
	}
}
