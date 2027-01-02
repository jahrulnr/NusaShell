package conversation

import (
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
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

// An imported room keeps its combo's switch lines; one that names no combo,
// or a reason this version does not know, is refused.
func TestImportComboSwitch(t *testing.T) {
	pass := valueobject.ComboPass{BindingEndpoint: valueobject.BindingEndpoint{ProviderID: "a", ModelID: "m"}, Reason: enum.ComboQuota}
	for name, tc := range map[string]struct {
		combo valueobject.ComboSwitch
		ok    bool
	}{
		"a switch":       {valueobject.ComboSwitch{ID: "combo_1", Name: "Travel", Passed: []valueobject.ComboPass{pass}}, true},
		"no combo":       {valueobject.ComboSwitch{Passed: []valueobject.ComboPass{pass}}, false},
		"nobody passed":  {valueobject.ComboSwitch{ID: "combo_1"}, false},
		"unknown reason": {valueobject.ComboSwitch{ID: "combo_1", Passed: []valueobject.ComboPass{{Reason: "bored"}}}, false},
	} {
		n := valueobject.BindingFallbackNotice{To: valueobject.BindingEndpoint{ProviderID: "b", ModelID: "m"}, Combo: &tc.combo}
		m, err := importMessage(messageDTO{ID: "m1", Role: "user", UserType: "system", Content: "x", CreatedAt: time.Now(), BindingFallback: &n})
		if (err == nil) != tc.ok {
			t.Errorf("%s: err = %v", name, err)
			continue
		}
		if got, has := m.BindingFallback(); tc.ok && (!has || got.Combo == nil || got.Combo.Passed[0] != pass || got.To != n.To) {
			t.Errorf("%s: record = %+v", name, got)
		}
	}
}
