package whatsapp

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"

	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// pairReadyWait bounds how long PairPhone waits for the pre-login socket
// to offer its first QR — the signal that it is in pairing mode and can
// take a link-code request. The socket itself lives about 160 seconds, so
// the code request must not dawdle once the socket is up.
const pairReadyWait = 20 * time.Second

// phonePair is the transient state of one phone-number pairing attempt.
// It lives only in memory and clears on success, cancel, disconnect,
// logout, or timeout; the number is kept only to recognize a duplicate
// submission and is never logged or persisted.
type phonePair struct {
	phone  string
	code   string
	gen    uint64
	cancel context.CancelFunc
}

// qrReadySignal closes on the first QR offer of one connect attempt — the
// moment the pre-login socket can take a PairPhone request.
type qrReadySignal struct {
	ch   chan struct{}
	once sync.Once
}

func (s *qrReadySignal) fire() { s.once.Do(func() { close(s.ch) }) }

// normalizePairPhone turns what the owner typed into the international
// digits PairPhone wants: one optional leading +, digits, and the usual
// separators (space, dash, parentheses, dot) ignored. Anything else, a
// leading 0, or a length outside 7–15 digits is refused — the country
// code is never guessed.
func normalizePairPhone(raw string) (string, error) {
	s := strings.TrimPrefix(strings.TrimSpace(raw), "+")
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == ' ' || r == '-' || r == '(' || r == ')' || r == '.':
		default:
			return "", apperror.New(400, "phone must be an international number: digits with an optional leading +", nil)
		}
	}
	digits := b.String()
	if len(digits) < 7 || len(digits) > 15 || digits[0] == '0' {
		return "", apperror.New(400, "phone must be international digits without a leading 0 (7 to 15 digits)", nil)
	}
	return digits, nil
}

// pairClientType matches the device props the channel already reports:
// DeviceProps.PlatformType is CHROME, which is what QR pairing uses.
func pairClientType() whatsmeow.PairClientType { return whatsmeow.PairClientChrome }

// pairDisplayName is the "Browser (OS)" label WhatsApp validates; the OS
// follows the host the device store lives on.
func pairDisplayName() string {
	switch runtime.GOOS {
	case "darwin":
		return "Chrome (Mac OS X)"
	case "windows":
		return "Chrome (Windows)"
	default:
		return "Chrome (Linux)"
	}
}

// PairPhone starts a phone-number pairing attempt: it brings up (or reuses)
// the pre-login socket, waits bounded for the first QR offer — the signal
// the socket is in pairing mode — then asks WhatsApp for a linking code.
// The code and the submitted number live only in c.pair until the attempt
// ends; Status projects them as pairing{method:"phone"}.
func (c *Channel) PairPhone(ctx context.Context, phone string) error {
	digits, err := normalizePairPhone(phone)
	if err != nil {
		return err
	}
	c.mu.Lock()
	if !c.cfg.Enabled {
		c.mu.Unlock()
		return apperror.New(400, "enable WhatsApp first", nil)
	}
	if err := c.ensureClientLocked(ctx); err != nil {
		c.mu.Unlock()
		return err
	}
	client := c.client
	switch {
	case client.Store.ID != nil:
		c.mu.Unlock()
		return apperror.New(409, "WhatsApp is already paired; unlink the device to pair again", nil)
	case c.pair != nil && c.pair.phone == digits:
		// The active attempt already asks for this number: answer its live
		// state rather than refuse a duplicate submission.
		c.mu.Unlock()
		return nil
	case c.pair != nil:
		c.mu.Unlock()
		return apperror.New(409, "a WhatsApp phone pairing attempt is already active", nil)
	}
	needConnect := !c.connecting && !client.IsConnected()
	c.mu.Unlock()

	// Connect clears any live attempt — right for an owner's Connect, wrong
	// for the socket this attempt itself needs — so the attempt registers
	// only after the connect call returns.
	if needConnect {
		if err := c.Connect(ctx); err != nil {
			return apperror.New(400, err.Error(), err)
		}
	}

	c.mu.Lock()
	if c.client != client || client.Store.ID != nil {
		c.mu.Unlock()
		return apperror.New(409, "the pairing state changed while connecting; try again", nil)
	}
	if c.pair != nil {
		// Another attempt landed in the connect window.
		dup := c.pair.phone == digits
		c.mu.Unlock()
		if dup {
			return nil
		}
		return apperror.New(409, "a WhatsApp phone pairing attempt is already active", nil)
	}
	if !c.connecting && !client.IsConnected() {
		c.mu.Unlock()
		return apperror.New(409, "the pairing socket closed before the attempt could start; try again", nil)
	}
	c.pairGen++
	gen := c.pairGen
	// pairCtx is attempt-scoped, not request-scoped: a dropped HTTP request
	// must not kill an attempt the status poll can still show.
	pairCtx, cancel := context.WithCancel(c.life)
	c.pair = &phonePair{phone: digits, gen: gen, cancel: cancel}
	ready := c.qrReady
	c.state, c.detail = "pairing", "Requesting a pairing code from WhatsApp…"
	c.updated = time.Now()
	c.mu.Unlock()
	defer cancel()

	fail := func(err error) error {
		c.dropPair(gen)
		return err
	}
	if ready != nil {
		timer := time.NewTimer(pairReadyWait)
		select {
		case <-ready.ch:
		case <-pairCtx.Done():
			timer.Stop()
			return fail(apperror.New(409, "the pairing attempt was cancelled", nil))
		case <-timer.C:
			return fail(apperror.New(504, "WhatsApp did not offer pairing in time; try again", nil))
		}
		timer.Stop()
	}
	c.mu.Lock()
	stale := c.pair == nil || c.pair.gen != gen || c.client != client || client.Store.ID != nil
	c.mu.Unlock()
	if stale {
		return fail(apperror.New(409, "the pairing attempt ended before WhatsApp answered", nil))
	}
	// showPushNotification asks the phone to confirm the link; the display
	// name must keep WhatsApp's "Browser (OS)" shape.
	code, err := client.PairPhone(pairCtx, digits, true, pairClientType(), pairDisplayName())
	if err != nil {
		// An IQError can carry the request stanza — and with it the phone
		// number — in its nodes; the cause chain keeps only the status.
		cause := err
		if iqe, ok := errors.AsType[*whatsmeow.IQError](err); ok {
			cause = fmt.Errorf("info query returned status %d: %s", iqe.Code, iqe.Text)
		}
		return fail(apperror.New(502, "WhatsApp refused the pairing request", cause))
	}
	c.mu.Lock()
	if c.pair != nil && c.pair.gen == gen && c.client == client && client.Store.ID == nil {
		c.pair.code = code
		c.state, c.detail = "pairing", "Enter "+code+" in WhatsApp → Linked devices → Link with phone number."
		c.updated = time.Now()
	}
	c.mu.Unlock()
	return nil
}

// CancelPhonePairing abandons the active attempt and hands the view back
// to the QR code the socket is still offering.
func (c *Channel) CancelPhonePairing(context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pair == nil {
		return apperror.New(404, "no phone pairing attempt is active", nil)
	}
	c.clearPairLocked()
	if c.connecting && c.state == "pairing" {
		c.state, c.detail = "pairing", "Scan the QR code from WhatsApp → Linked devices → Link a device."
		c.updated = time.Now()
	}
	return nil
}

// clearPairLocked drops the attempt; the caller holds c.mu.
func (c *Channel) clearPairLocked() {
	if c.pair == nil {
		return
	}
	c.pair.cancel()
	c.pair = nil
}

// dropPair clears the attempt when it is still the given generation and
// the socket is still pairing, restoring the QR view. A stale or already
// cleared attempt is left alone.
func (c *Channel) dropPair(gen uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pair == nil || c.pair.gen != gen {
		return
	}
	c.clearPairLocked()
	if c.connecting && c.state == "pairing" {
		c.state, c.detail = "pairing", "Scan the QR code from WhatsApp → Linked devices → Link a device."
		c.updated = time.Now()
	}
}
