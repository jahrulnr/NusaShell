package valueobject

import "testing"

func TestNewContactIdentity(t *testing.T) {
	x, err := NewContactIdentity(" WhatsApp ", " 1@s.whatsapp.net ")
	if err != nil || x.Channel != "whatsapp" || x.ExternalID != "1@s.whatsapp.net" {
		t.Fatalf("%+v %v", x, err)
	}
	for _, bad := range [][2]string{{"", "x"}, {"what app", "x"}, {"whatsapp", ""}, {"whatsapp", "a b"}} {
		if _, err := NewContactIdentity(bad[0], bad[1]); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	long := string(make([]byte, 257))
	if _, err := NewContactIdentity("whatsapp", long); err == nil {
		t.Fatal("257 bytes accepted")
	}
}
