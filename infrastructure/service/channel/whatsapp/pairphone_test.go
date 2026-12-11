package whatsapp

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"go.mau.fi/whatsmeow/types"

	repochannel "github.com/jahrulnr/nusashell/infrastructure/repository/channel"
	repochatindex "github.com/jahrulnr/nusashell/infrastructure/repository/chatindex"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

func TestNormalizePairPhone(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want string
	}{
		{"+62 812-3456-7890", "6281234567890"},
		{"+1 (555) 123-4567", "15551234567"},
		{"6281234567890", "6281234567890"},
		{"  +62.812.3456.7890  ", "6281234567890"},
		{"+1234567", "1234567"},
	} {
		got, err := normalizePairPhone(tc.raw)
		if err != nil || got != tc.want {
			t.Errorf("normalizePairPhone(%q) = %q, %v; want %q", tc.raw, got, err, tc.want)
		}
	}
	for _, raw := range []string{
		"", "+", "abc", "+62abc", "++62812", "081234567890", "+0123456",
		"123456", "+1234567890123456", "++", "++62 812",
	} {
		if got, err := normalizePairPhone(raw); err == nil {
			t.Errorf("normalizePairPhone(%q) = %q, want refusal", raw, got)
		}
	}
}

// pairTestChannel is a started channel with a live device store but no
// socket: enough for the attempt-state rules that run before PairPhone's
// network leg.
func pairTestChannel(t *testing.T) *Channel {
	t.Helper()
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ch := New(filepath.Join(dir, "whatsapp.db"), "NusaShell", repochannel.New(db), repochatindex.New(db), FakeServer{}, nil)
	ch.cfg = defaults()
	if err := ch.ensureClientLocked(ctx); err != nil {
		t.Fatal(err)
	}
	return ch
}

func TestPairPhoneRefusesBeforeTheSocket(t *testing.T) {
	ctx := t.Context()

	// Disabled channel: enable first.
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	off := New(filepath.Join(dir, "whatsapp.db"), "NusaShell", repochannel.New(db), repochatindex.New(db), FakeServer{}, nil)
	off.cfg = failClosed()
	if err := off.PairPhone(ctx, "+6281234567890"); err == nil {
		t.Fatal("a disabled channel must refuse pairing")
	}

	ch := pairTestChannel(t)
	// A malformed number is refused before anything else.
	if err := ch.PairPhone(ctx, "not a number"); err == nil {
		t.Fatal("a malformed number must be refused")
	}
	// A linked device cannot start phone pairing.
	own := types.NewJID("628111222333", types.DefaultUserServer)
	ch.client.Store.ID = &own
	if err := ch.PairPhone(ctx, "+6281234567890"); err == nil {
		t.Fatal("an already-paired device must refuse phone pairing")
	}
	ch.client.Store.ID = nil
}

func TestPairPhoneAttemptGuards(t *testing.T) {
	ctx := t.Context()
	ch := pairTestChannel(t)
	ch.pair = &phonePair{phone: "628111222333", gen: 1, cancel: func() {}}

	// The same number answers the live attempt, not a refusal.
	if err := ch.PairPhone(ctx, "+62 811-1222-333"); err != nil {
		t.Fatalf("duplicate submission = %v, want the live attempt", err)
	}
	// A different number while one is active is a clear refusal.
	if err := ch.PairPhone(ctx, "+6281234567890"); err == nil {
		t.Fatal("a second number during an active attempt must be refused")
	}
	// Status projects the attempt as phone pairing with its code.
	ch.pair.code = "ABCD-EFGH"
	st := ch.Status()
	if st.Pairing == nil || st.Pairing.Method != "phone" || st.Pairing.Code != "ABCD-EFGH" || !st.PairPhone {
		t.Fatalf("status pairing = %+v (pairPhone %v)", st.Pairing, st.PairPhone)
	}
}

func TestCancelPhonePairing(t *testing.T) {
	ctx := t.Context()
	ch := pairTestChannel(t)
	if err := ch.CancelPhonePairing(ctx); err == nil {
		t.Fatal("cancelling with no attempt must fail")
	}
	cancelled := false
	ch.pair = &phonePair{phone: "628111222333", gen: 1, cancel: func() { cancelled = true }}
	ch.state, ch.detail = "pairing", "Enter ABCD-EFGH in WhatsApp."
	ch.qr = "2@abc"
	if err := ch.CancelPhonePairing(ctx); err != nil {
		t.Fatal(err)
	}
	if ch.pair != nil || !cancelled {
		t.Fatalf("attempt not cleared: pair=%+v cancelled=%v", ch.pair, cancelled)
	}
	st := ch.Status()
	if st.Pairing == nil || st.Pairing.Method != "qr" {
		t.Fatalf("after cancel the QR view must return, got %+v", st.Pairing)
	}
}

// The transient attempt never reaches the settings document.
func TestPairPhoneStateIsNotPersisted(t *testing.T) {
	ctx := t.Context()
	ch := pairTestChannel(t)
	ch.pair = &phonePair{phone: "628111222333", gen: 1, code: "WXYZ-1234", cancel: func() {}}
	raw, err := ch.Settings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	for k := range doc {
		if k == "pair" || k == "pairPhone" || k == "phone" {
			t.Fatalf("settings carry pairing state: %s", raw)
		}
	}
}
