package conversation

import (
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

func TestImportNoReplyOnUserMessageRefused(t *testing.T) {
	dto := messageDTO{Role: enum.RoleUser.String(), Content: "hi", NoReply: true}
	if _, err := importMessage(dto); err == nil {
		t.Fatal("expected refusal")
	}
}

func TestImportNoReplyOnAssistantRoundTrips(t *testing.T) {
	dto := messageDTO{ID: "m1", Role: enum.RoleAssistant.String(), Content: "NO_REPLY", NoReply: true, CreatedAt: time.Now()}
	m, err := importMessage(dto)
	if err != nil {
		t.Fatal(err)
	}
	if !m.NoReply() {
		t.Fatal("noReply not set")
	}
}
