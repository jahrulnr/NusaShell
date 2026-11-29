package valueobject

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestOwnerProfileFileRefusesAnEditPastTheLimitOrAnotherName(t *testing.T) {
	if got, err := NewOwnerProfileFile(OwnerUserFile, "  "+strings.Repeat("a", OwnerProfileMaxBytes)+"\n"); err != nil || len(got) != OwnerProfileMaxBytes {
		t.Fatalf("a file at the limit = %d bytes, %v; want it kept, trimmed", len(got), err)
	}
	_, err := NewOwnerProfileFile(OwnerSoulFile, strings.Repeat("a", OwnerProfileMaxBytes+1))
	if err == nil || !strings.Contains(err.Error(), "soul.md") {
		t.Fatalf("err = %v; want soul.md named as too long", err)
	}
	if _, err := NewOwnerProfileFile("../config.json", "x"); err == nil {
		t.Fatal("a name other than user.md or soul.md was accepted")
	}
}

func TestClipOwnerProfileCutsAHandEditedFileOnACharacter(t *testing.T) {
	long := strings.Repeat("é", OwnerProfileMaxBytes) // two bytes each
	p := ClipOwnerProfile(long, "short")
	if len(p.User) > OwnerProfileMaxBytes || !utf8.ValidString(p.User) || p.Soul != "short" {
		t.Fatalf("user %d bytes, valid %v, soul %q", len(p.User), utf8.ValidString(p.User), p.Soul)
	}
	if len(p.Clipped) != 1 || p.Clipped[0] != OwnerUserFile {
		t.Fatalf("clipped = %v", p.Clipped)
	}
	if !strings.Contains(p.Record(""), "user.md cut at") {
		t.Fatal("the record does not say the file was cut")
	}
}

func TestOwnerProfileRecord(t *testing.T) {
	empty := OwnerProfile{}.Record("Asia/Jakarta")
	if empty != "Owner's time zone: Asia/Jakarta\nThe owner has not written soul.md or user.md yet." {
		t.Fatalf("empty record = %q", empty)
	}
	p := OwnerProfile{User: "I am Jahrul, a backend developer.", Soul: "Answer in casual Indonesian."}
	got := p.Record("Asia/Jakarta")
	soul, user := strings.Index(got, "=== soul.md ===\nAnswer in casual Indonesian."), strings.Index(got, "=== user.md ===\nI am Jahrul")
	if soul < 0 || user < 0 || soul > user {
		t.Fatalf("record = %q; want soul.md then user.md, as written", got)
	}
	onlySoul := OwnerProfile{Soul: "Be brief."}
	if !strings.Contains(onlySoul.Record(""), "=== user.md ===\n(not written)") {
		t.Fatalf("record = %q; an unwritten file must say so", onlySoul.Record(""))
	}
}
