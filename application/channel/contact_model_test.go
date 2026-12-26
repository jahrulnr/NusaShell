package appchannel

import (
	"context"
	"testing"
	"time"

	appcontact "github.com/jahrulnr/nusashell/application/contact"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// modelContacts admits every sender under the given admission, so a test
// controls the contact/group serving model a fresh room resolves.
type modelContacts struct{ adm aggregate.Admission }

func (m modelContacts) Resolve(context.Context, appcontact.ResolveInput) (aggregate.Admission, error) {
	return m.adm, nil
}

func (m modelContacts) Intake(context.Context, string) (enum.ChannelIntake, error) {
	return enum.ChannelIntakeQueue, nil
}

func (m modelContacts) Replies(context.Context, string) (enum.ChannelReplies, error) {
	return enum.ChannelRepliesFinal, nil
}

func (m modelContacts) LearnGroupNames(context.Context, string, []dservice.GroupName) error {
	return nil
}

func (m modelContacts) ForgetChannel(context.Context, string) (appcontact.PurgeReport, error) {
	return appcontact.PurgeReport{}, nil
}

func modelAdmission(t *testing.T, contactModel, groupModel valueobject.ServingModel, inGroup bool) aggregate.Admission {
	t.Helper()
	contact, err := aggregate.NewContact("", "Ana", valueobject.ContactPolicyTrusted, nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := contact.SetModel(contactModel, time.Now()); err != nil {
		t.Fatal(err)
	}
	var group *aggregate.ContactGroup
	if inGroup {
		group, err = aggregate.NewContactGroup("telegram", "g1", "Team", valueobject.ContactPolicyTrusted, enum.UnknownSenderRefuse, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if err := group.SetModel(groupModel); err != nil {
			t.Fatal(err)
		}
	}
	adm := aggregate.AdmitSender("telegram", contact, inGroup, group, enum.UnknownSenderRefuse)
	p, _ := aggregate.BuiltinAccessPolicy(valueobject.ContactPolicyOwner)
	adm.Access = p.Rules()
	return adm
}

// A fresh DM room opens on the contact's model (here an agent, distinct
// from the catalog default's provider model); a model the catalog does
// not offer falls back to that default; a group room opens on the
// group's model even when the sender has a different one (ADR-0015 §5).
func TestFreshRoomOpensOnContactOrGroupModel(t *testing.T) {
	ctx := context.Background()

	app, _, runner, _, _ := setup(t)
	app.UseContacts(modelContacts{adm: modelAdmission(t, valueobject.ServingModel{Agent: "claude"}, valueobject.ServingModel{}, false)})
	app.process(ctx, msg("42", "1", "hello"))
	if len(runner.calls) != 1 || runner.calls[0].agent != "claude" || runner.calls[0].provider != "" {
		t.Fatalf("dm runs = %+v, want the contact's agent", runner.calls)
	}

	app2, _, runner2, _, _ := setup(t)
	app2.UseContacts(modelContacts{adm: modelAdmission(t, valueobject.ServingModel{Provider: "ghost", Model: "nope"}, valueobject.ServingModel{}, false)})
	app2.process(ctx, msg("43", "1", "hello"))
	if len(runner2.calls) != 1 || runner2.calls[0].provider != "or" || runner2.calls[0].model != "auto" {
		t.Fatalf("absent-model runs = %+v, want the catalog default", runner2.calls)
	}

	app3, _, runner3, _, _ := setup(t)
	adm := modelAdmission(t, valueobject.ServingModel{Provider: "or", Model: "auto"}, valueobject.ServingModel{Agent: "claude"}, true)
	app3.UseContacts(modelContacts{adm: adm})
	in := msg("g1", "1", "hello group")
	in.Group, in.Addressed = true, true
	chat, _ := valueobject.NewChatRef("telegram", "g1", "")
	in.Chat = chat
	app3.process(ctx, in)
	if len(runner3.calls) != 1 || runner3.calls[0].agent != "claude" {
		t.Fatalf("group runs = %+v, want the group's agent, not the sender's model", runner3.calls)
	}
	_ = dservice.InboundMessage{}
}
