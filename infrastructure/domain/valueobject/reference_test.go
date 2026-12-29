package valueobject

import (
	"reflect"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

func TestCheckReferences(t *testing.T) {
	text := "café @room and /a.go"
	room, _ := NewReference("conversation", "c_1", "@room", "", 6, 11)
	file, _ := NewReference("file", "/w/a.go", "/a.go", "", 16, 21)
	if err := CheckReferences(text, []Reference{room, file}); err != nil {
		t.Fatalf("valid selections rejected: %v", err)
	}
	if err := CheckReferences(text, []Reference{file, room}); err == nil {
		t.Fatal("out-of-order selections accepted")
	}
	shifted, _ := NewReference("file", "/w/a.go", "/a.go", "", 15, 20)
	if err := CheckReferences(text, []Reference{shifted}); err == nil {
		t.Fatal("a label that does not match its span was accepted")
	}
	past, _ := NewReference("file", "/w/a.go", "/a.go", "", 20, 25)
	if err := CheckReferences(text, []Reference{past}); err == nil {
		t.Fatal("a span past the text was accepted")
	}
	if _, err := NewReference("thing", "x", "x", "", 0, 1); err == nil {
		t.Fatal("unknown kind accepted")
	}
	if _, err := NewReference("file", "x", "x", "", 2, 2); err == nil {
		t.Fatal("empty span accepted")
	}
	if note := ReferenceNote([]Reference{room}); note != "Selected references:\n@room refers to the NusaShell conversation c_1; the conversation tools can read it or message it." {
		t.Fatalf("note = %q", note)
	}
}

// A ticket dragged from the board names its board ref and points the
// runtime at the board tools.
func TestReferenceNoteNamesATicket(t *testing.T) {
	r, err := NewReference("ticket", "tk_ABC", "#12", "", 0, 3)
	if err != nil {
		t.Fatal(err)
	}
	note := ReferenceNote([]Reference{r})
	if !strings.Contains(note, "#12 refers to the ticket tk_ABC on this thread's project board") || !strings.Contains(note, "board tools") {
		t.Fatalf("note = %q", note)
	}
}

// A ticket reference carries the skills the model must read; the note
// names them in imperative wording. No skills keeps the old line.
func TestReferenceNoteTicketSkills(t *testing.T) {
	ticket, err := NewReference("ticket", "tk_x", "#156", "", 0, 4)
	if err != nil {
		t.Fatal(err)
	}
	one := ticket.WithSkills([]string{"board"})
	if note := ReferenceNote([]Reference{one}); note != `Selected references:`+"\n"+`#156 refers to the ticket tk_x on this thread's project board; the board tools can read it (get) and comment on it. Read the "board" skill with read_skill before you act on it.` {
		t.Fatalf("one-skill note = %q", note)
	}
	two := ticket.WithSkills([]string{"board", "coding-workflow"})
	if note := ReferenceNote([]Reference{two}); note != `Selected references:`+"\n"+`#156 refers to the ticket tk_x on this thread's project board; the board tools can read it (get) and comment on it. Read the "board" and "coding-workflow" skills with read_skill before you act on it.` {
		t.Fatalf("two-skill note = %q", note)
	}
	three := ticket.WithSkills([]string{"a", "b", "c"})
	if note := ReferenceNote([]Reference{three}); !strings.Contains(note, `Read the "a", "b", and "c" skills with read_skill`) {
		t.Fatalf("three-skill note = %q", note)
	}
	if note := ReferenceNote([]Reference{ticket}); note != `Selected references:`+"\n"+`#156 refers to the ticket tk_x on this thread's project board; the board tools can read it (get) and comment on it.` {
		t.Fatalf("no-skill note = %q", note)
	}
	// An ACP agent has no read_skill tool, so its note never names it.
	if note := AgentReferenceNote([]Reference{two}); strings.Contains(note, "read_skill") || !strings.Contains(note, `Read the "board" and "coding-workflow" skills before you act on it: open the file the ticket links`) || !strings.Contains(note, "`skill` MCP server") {
		t.Fatalf("agent note = %q", note)
	}
	if note := AgentReferenceNote([]Reference{ticket}); note != ReferenceNote([]Reference{ticket}) {
		t.Fatalf("agent no-skill note = %q", note)
	}
	// Skills() hands out a copy: mutating it leaves the reference intact.
	got := two.Skills()
	got[0] = "mutated"
	if two.Skills()[0] != "board" {
		t.Fatalf("Skills() aliases the reference's slice: %v", two.Skills())
	}
}

// A browser_tab selection carries the URL the client last saw; the
// resolution stamps the server's answer on top of it.
func TestBrowserTabReference(t *testing.T) {
	if k, ok := enum.ParseReferenceKind("browser_tab"); !ok || k != enum.ReferenceBrowserTab {
		t.Fatalf("ParseReferenceKind(browser_tab) = %q, %v", k, ok)
	}
	if _, err := NewReference("file", "/w/a.go", "/a.go", "https://x", 0, 5); err == nil || err.Error() != "reference url is only for browser tabs" {
		t.Fatalf("url on a file reference: %v", err)
	}
	tab, err := NewReference("browser_tab", "t2", "GitHub", "", 0, 6)
	if err != nil {
		t.Fatal(err)
	}
	if tab.URL() != "" || tab.Live() {
		t.Fatalf("fresh reference carries resolution: url=%q live=%v", tab.URL(), tab.Live())
	}
	tab, err = NewReference("browser_tab", "t2", "GitHub", "https://github.com/x", 0, 6)
	if err != nil {
		t.Fatal(err)
	}
	if tab.URL() != "https://github.com/x" || tab.Live() {
		t.Fatalf("client url not kept: url=%q live=%v", tab.URL(), tab.Live())
	}
	if got := tab.WithBrowserTab("https://github.com/y", true); got.Live() != true || got.URL() != "https://github.com/y" {
		t.Fatalf("WithBrowserTab = %+v", got)
	}
	other, _ := NewReference("file", "/w/a.go", "/a.go", "", 0, 5)
	if zero := other.WithBrowserTab("https://x", true); !reflect.DeepEqual(zero, Reference{}) {
		t.Fatalf("WithBrowserTab on a non-tab kind = %+v", zero)
	}
}

// The note tells the model exactly what the selection resolved to:
// live tab, closed tab with the URL it had, or closed with none.
func TestBrowserTabReferenceNote(t *testing.T) {
	live, err := NewReference("browser_tab", "t2", "GitHub", "https://client", 0, 6)
	if err != nil {
		t.Fatal(err)
	}
	live = live.WithBrowserTab("https://server", true)
	if note := ReferenceNote([]Reference{live}); note != "Selected references:\nGitHub refers to the browser tab t2 (https://server); browser_tabs select t2 focuses it and the browser tools act on it." {
		t.Fatalf("live note = %q", note)
	}
	closed, err := NewReference("browser_tab", "t2", "GitHub", "https://client", 0, 6)
	if err != nil {
		t.Fatal(err)
	}
	closed = closed.WithBrowserTab("https://client", false)
	if note := ReferenceNote([]Reference{closed}); note != "Selected references:\nGitHub refers to a browser tab that was closed before this message was sent (https://client); the browser tools cannot reach it." {
		t.Fatalf("closed note = %q", note)
	}
	bare, err := NewReference("browser_tab", "t2", "GitHub", "", 0, 6)
	if err != nil {
		t.Fatal(err)
	}
	if note := ReferenceNote([]Reference{bare}); note != "Selected references:\nGitHub refers to a browser tab that was closed before this message was sent." {
		t.Fatalf("bare note = %q", note)
	}
}

// A memory or automation chip keeps its kind prefix in the label, but
// the note names the thing itself — the prefix is the chip's, not the
// name's.
func TestReferenceNoteNamesMemoryAndAutomation(t *testing.T) {
	mem, err := NewReference("memory", "m_1", "memory:deploy-notes", "", 0, 19)
	if err != nil {
		t.Fatal(err)
	}
	if note := ReferenceNote([]Reference{mem}); note != "Selected references:\nmemory:deploy-notes refers to the memory deploy-notes (id m_1); the memory tools read it with recall, by its name." {
		t.Fatalf("memory note = %q", note)
	}
	auto, err := NewReference("automation", "a_1", "automation:nightly", "", 0, 19)
	if err != nil {
		t.Fatal(err)
	}
	if note := ReferenceNote([]Reference{auto}); note != "Selected references:\nautomation:nightly refers to the automation nightly (id a_1)." {
		t.Fatalf("automation note = %q", note)
	}
}
