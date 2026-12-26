package job

import (
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// An interrupted automation turn resumes from the dispatch line. An earlier
// contact line in the same room is not the retry source, so the contact is
// not authorized or charged again.
func TestResumeAutomationTurnDoesNotRetryEarlierContact(t *testing.T) {
	dir := t.TempDir()
	svc := &scriptedTurn{}
	contacts := &fakeContactAccess{adm: admittedContact(contactRules(dir))}
	d := contactJobDeps(t, svc, contacts, dir)

	contact, err := entity.NewUserMessage(valueobject.UserInput{Text: "contact asks", Chat: channelSource()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Convs.AppendMessage(t.Context(), "room", contact); err != nil {
		t.Fatal(err)
	}
	dispatch := valueobject.NewAutomationDispatch("au_1", "nightly")
	line, err := entity.NewUserMessage(valueobject.UserInput{Text: "automation prompt", Dispatch: &dispatch, Origin: enum.TurnOriginAutomation})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Convs.AppendMessage(t.Context(), "room", line); err != nil {
		t.Fatal(err)
	}

	j := &Resume{Deps: d, Ctx: t.Context(), ProviderID: "gw1", ModelID: "m1"}
	j.Bind("room", nil)
	if err := j.Execute(t.Context()); err != nil {
		t.Fatal(err)
	}
	if contacts.authorized != 0 || contacts.claims != 0 {
		t.Fatalf("authorized=%d claims=%d, want the earlier contact left alone", contacts.authorized, contacts.claims)
	}
	if svc.calls != 1 {
		t.Fatalf("model calls = %d, want the resumed automation turn", svc.calls)
	}
}
