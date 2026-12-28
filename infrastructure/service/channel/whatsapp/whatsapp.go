// Package whatsapp is the WhatsApp channel: a linked device (whatsmeow)
// paired by QR code. It lets through messages its allowlist and group
// policy accept and sends replies in WhatsApp markup. The device keys live
// in their own SQLite file; settings live in the channel's settings
// document. Every message the account sees or sends is kept in the chat
// index for search, and sends to one chat are paced.
package whatsapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/skip2/go-qrcode"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/proto/waCompanionReg"
	"go.mau.fi/whatsmeow/proto/waE2E"
	wastore "go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/service/channel/markup"
	"github.com/jahrulnr/nusashell/infrastructure/system/livedb"
)

const (
	name          = "whatsapp"
	maxReplyRunes = 30000
	maxMessageAge = 2 * time.Hour
	typingEvery   = 8 * time.Second
	// groupNameRetry is how long a failed title lookup answers the
	// fallback before WhatsApp is asked again.
	groupNameRetry = 5 * time.Minute
	// joinedGroupsTTL caches the joined-groups listing between reads.
	joinedGroupsTTL = time.Minute
	// groupSyncTimeout bounds one title fetch or push.
	groupSyncTimeout = 30 * time.Second
)

// Channel is the WhatsApp adapter.
type Channel struct {
	dbPath   string
	settings drepo.ChannelSettings
	index    drepo.ChatIndex
	log      *slog.Logger
	appName  string
	fake     FakeServer
	pacer    *pacer

	mu         sync.Mutex
	settingsMu sync.Mutex
	handler    dservice.InboundHandler
	cfg        Settings
	container  *sqlstore.Container
	client     *whatsmeow.Client
	state      string
	detail     string
	qr         string
	connecting bool
	stopQR     context.CancelFunc
	// pair is the live phone-number pairing attempt — transient, memory
	// only (pairphone.go). qrReady closes on the first QR offer of the
	// current connect, the signal the pre-login socket can take PairPhone.
	pair    *phonePair
	pairGen uint64
	qrReady *qrReadySignal
	updated time.Time
	life    context.Context
	// groupNames holds real titles only — a fallback is never stored.
	// groupMiss is when each title lookup last failed, so a failure does
	// not turn into a lookup per message. groupsList/groupsAt cache the
	// joined-groups listing for joinedGroupsTTL.
	groupNames map[string]string
	groupMiss  map[string]time.Time
	groupsList []Group
	groupsAt   time.Time

	// polls keeps the option names of polls seen or sent, by chat:message,
	// so votes read back as names.
	pollMu sync.Mutex
	polls  map[string][]string

	// mentionIdx caches each group's participant lookup for mentionCacheTTL
	// (mention.go).
	mentionMu  sync.Mutex
	mentionIdx map[string]mentionIndex
}

// New builds the channel. dbPath is the device store file; appName is how
// the device is named in the phone's linked-devices list; index keeps the
// account's messages for search; fake redirects every connection to a test
// double — the zero value talks to real WhatsApp.
func New(dbPath, appName string, settings drepo.ChannelSettings, index drepo.ChatIndex, fake FakeServer, log *slog.Logger) *Channel {
	if log == nil {
		log = slog.Default()
	}
	log = log.With("channel", name)
	if fake.Addr != "" {
		// Process-global: at construction no client exists yet, and from
		// here on this process cannot reach real WhatsApp.
		whatsmeow.WACertPubKey = fake.RootKey
		log.Warn("WhatsApp is redirected to a fake server; this process cannot reach real WhatsApp", "addr", fake.Addr)
	}
	return &Channel{dbPath: dbPath, appName: appName, settings: settings, index: index, fake: fake, log: log,
		cfg: failClosed(), state: "unpaired", life: context.Background(), groupNames: map[string]string{},
		groupMiss: map[string]time.Time{}, polls: map[string][]string{}, pacer: newPacer()}
}

// current is the settings in force.
func (c *Channel) current() Settings {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg
}

var _ dservice.Channel = (*Channel)(nil)

func (c *Channel) Name() string { return name }

// Start opens the device store and connects a paired, enabled device.
func (c *Channel) Start(ctx context.Context, handler dservice.InboundHandler) error {
	c.mu.Lock()
	c.handler = handler
	c.life = ctx
	c.cfg = c.load(ctx, c.cfg)
	err := c.ensureClientLocked(ctx)
	paired := c.client != nil && c.client.Store.ID != nil
	enabled := c.cfg.Enabled
	c.mu.Unlock()
	if err != nil {
		c.setState("error", err.Error())
		return err
	}
	go c.upkeep(ctx)
	if enabled && paired {
		return c.Connect(ctx)
	}
	return nil
}

// ensureClientLocked opens the device store and replaces a client whose
// device record WhatsApp revoked.
func (c *Channel) ensureClientLocked(ctx context.Context) error {
	if c.client != nil {
		if !c.client.Store.Deleted {
			return nil
		}
		c.client.Disconnect()
		c.client = nil
	}
	if c.container == nil {
		livedb.Register(c.dbPath)
		dsn := "file:" + c.dbPath + "?_pragma=foreign_keys(1)&_pragma=busy_timeout(8000)&_pragma=journal_mode(WAL)"
		container, err := sqlstore.New(ctx, "sqlite", dsn, waLogger{log: c.log, module: "store"})
		if err != nil {
			return fmt.Errorf("open the WhatsApp device store: %w", err)
		}
		c.container = container
		wastore.SetOSInfo(c.appName, [3]uint32{0, 1, 0})
		wastore.DeviceProps.PlatformType = waCompanionReg.DeviceProps_CHROME.Enum()
	}
	device, err := c.container.GetFirstDevice(ctx)
	if err != nil {
		return err
	}
	client := whatsmeow.NewClient(device, waLogger{log: c.log, module: "client"})
	if c.fake.Addr != "" {
		hc := c.fake.httpClient()
		client.SetPreLoginHTTPClient(hc)
		client.SetWebsocketHTTPClient(hc)
		client.SetMediaHTTPClient(hc)
	}
	client.EnableAutoReconnect = true
	// Retry a failed first dial for a saved session. Pairing needs to report
	// dial failures since the library cannot reconnect without a device ID.
	client.InitialAutoReconnect = device.ID != nil
	client.AddEventHandler(c.handleEvent)
	c.client = client
	if device.ID != nil {
		c.state, c.detail = "offline", "Linked as +"+device.ID.User+". Connect to receive messages."
	} else {
		c.state, c.detail = "unpaired", "Connect, then scan the QR code from WhatsApp → Linked devices."
	}
	c.updated = time.Now()
	return nil
}

// Stop fails the sends still queued, disconnects, and closes the device
// store.
func (c *Channel) Stop() error {
	c.stopPacer()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopQR != nil {
		c.stopQR()
		c.stopQR = nil
	}
	c.qrReady = nil
	c.clearPairLocked()
	if c.client != nil {
		c.client.Disconnect()
		c.client = nil
	}
	if c.container != nil {
		_ = c.container.Close()
		c.container = nil
	}
	return nil
}

// Connect connects a paired device, or starts QR pairing.
func (c *Channel) Connect(ctx context.Context) error {
	c.mu.Lock()
	if !c.cfg.Enabled {
		c.mu.Unlock()
		return errors.New("enable WhatsApp first")
	}
	if err := c.ensureClientLocked(ctx); err != nil {
		c.mu.Unlock()
		return err
	}
	client := c.client
	if client.IsConnected() || c.connecting {
		c.mu.Unlock()
		return nil
	}
	c.connecting = true
	c.qr = ""
	c.qrReady = &qrReadySignal{ch: make(chan struct{})}
	c.clearPairLocked()
	c.state, c.detail = "connecting", "Connecting to WhatsApp…"
	c.updated = time.Now()
	qrCtx, cancel := context.WithCancel(c.life)
	c.stopQR = cancel
	c.mu.Unlock()
	go c.connect(qrCtx, client)
	return nil
}

func (c *Channel) connect(ctx context.Context, client *whatsmeow.Client) {
	defer c.finishConnect()
	if client.Store.ID != nil {
		if err := client.Connect(); err != nil && !client.IsConnected() {
			c.setState("error", "Could not connect to WhatsApp: "+err.Error())
		}
		return
	}
	qrChan, err := client.GetQRChannel(ctx)
	if err != nil {
		c.setState("error", "Could not start pairing: "+err.Error())
		return
	}
	if err := client.Connect(); err != nil && !client.IsConnected() {
		c.setState("error", "Could not connect to WhatsApp: "+err.Error())
		return
	}
	for item := range qrChan {
		switch item.Event {
		case "code":
			c.mu.Lock()
			c.qr = item.Code
			// A phone-number attempt keeps its own detail; the QR stays
			// scannable as the fallback the whole time.
			if c.pair == nil {
				c.state, c.detail = "pairing", "Scan the QR code from WhatsApp → Linked devices → Link a device."
			}
			c.updated = time.Now()
			c.mu.Unlock()
		case "success":
			// Linked, not yet logged in: the client reconnects with the new
			// identity, and events.Connected marks it usable.
			c.setState("connecting", "Linked; logging in…")
		case "timeout":
			c.setState("unpaired", "Pairing timed out. Connect again for a fresh QR code.")
		case "err-scanned-without-multidevice":
			c.setState("unpaired", "Turn on linked devices on your phone, then scan again.")
		case "err-client-outdated":
			c.setState("error", "This WhatsApp client is outdated; update NusaShell.")
		default:
			if item.Error != nil {
				c.setState("error", "Pairing failed: "+item.Error.Error())
			}
		}
	}
}

func (c *Channel) finishConnect() {
	c.mu.Lock()
	c.connecting = false
	c.qr = ""
	c.qrReady = nil
	c.clearPairLocked()
	c.mu.Unlock()
}

// Disconnect drops the connection; the device stays linked.
func (c *Channel) Disconnect() error {
	c.mu.Lock()
	if c.stopQR != nil {
		c.stopQR()
		c.stopQR = nil
	}
	if c.client != nil {
		c.client.Disconnect()
	}
	c.connecting, c.qr = false, ""
	c.qrReady = nil
	c.clearPairLocked()
	c.state, c.detail = "disconnected", "Disconnected. Connect to resume."
	c.updated = time.Now()
	c.mu.Unlock()
	return nil
}

// Logout unlinks the device from the phone.
func (c *Channel) Logout(ctx context.Context) error {
	c.mu.Lock()
	if c.stopQR != nil {
		c.stopQR()
		c.stopQR = nil
	}
	c.qrReady = nil
	c.clearPairLocked()
	client := c.client
	c.client = nil
	c.mu.Unlock()
	if client != nil {
		lctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		if err := client.Logout(lctx); err != nil {
			_ = client.Store.Delete(context.Background())
		}
		cancel()
		client.Disconnect()
	}
	c.mu.Lock()
	err := c.ensureClientLocked(ctx)
	c.state, c.detail = "unpaired", "Device unlinked. Connect to pair again."
	c.updated = time.Now()
	c.mu.Unlock()
	return err
}

// QR renders the current pairing code as a PNG.
func (c *Channel) QR(context.Context) ([]byte, error) {
	c.mu.Lock()
	code := c.qr
	c.mu.Unlock()
	if code == "" {
		return nil, errors.New("no pairing code yet — press Connect")
	}
	return qrcode.Encode(code, qrcode.Medium, 512)
}

func (c *Channel) setState(state, detail string) {
	c.mu.Lock()
	c.state, c.detail = state, detail
	if state != "pairing" {
		c.qr = ""
		c.clearPairLocked()
	}
	c.updated = time.Now()
	c.mu.Unlock()
	if state == "error" {
		c.log.Warn("WhatsApp error", "detail", detail)
	}
}

// Status reports the channel.
func (c *Channel) Status() dservice.ChannelStatus {
	c.mu.Lock()
	defer c.mu.Unlock()
	paired := c.client != nil && c.client.Store.ID != nil
	st := dservice.ChannelStatus{Name: name, Label: "WhatsApp", Enabled: c.cfg.Enabled, IngestOnly: c.cfg.IngestOnly, State: c.state, Detail: c.detail,
		Connected: c.state == "connected", HasQR: c.qr != "", PairPhone: true, UpdatedAt: c.updated}
	switch {
	case c.pair != nil:
		st.Pairing = &dservice.ChannelPairing{Method: "phone", Code: c.pair.code}
	case c.qr != "" || (c.connecting && !paired):
		st.Pairing = &dservice.ChannelPairing{Method: "qr"}
	}
	if paired {
		st.Account = "+" + c.client.Store.ID.User
	}
	return st
}

func (c *Channel) handleEvent(evt any) {
	switch v := evt.(type) {
	case *events.Message:
		// Kept here, in event order, so an edit or a revoke lands after its
		// original. The chat name is what is known without asking
		// WhatsApp: a cached group name, or the sender's push name.
		chatName := ""
		if v.Info.IsGroup {
			c.mu.Lock()
			chatName = c.groupNames[v.Info.Chat.ToNonAD().String()]
			c.mu.Unlock()
		} else if !v.Info.IsFromMe {
			chatName = strings.TrimSpace(v.Info.PushName)
		}
		if err := c.indexMessage(context.Background(), v, chatName, true, false, false); err != nil {
			c.log.Warn("could not keep a WhatsApp message for search", "error", err)
		}
		// A read-only channel keeps the message for search and never turns it
		// into a turn.
		if !c.current().Routes() {
			return
		}
		go c.handleMessage(v)
	case *events.HistorySync:
		go c.indexHistory(v)
	case *events.Receipt:
		c.handleReceipt(v)
	case *events.Connected:
		c.setState("connected", "")
		c.log.Info("WhatsApp connected")
		go c.syncGroupNames()
		go c.announceActive()
	case *events.AppStateSyncComplete:
		// A new link learns its push name here, after Connected, and a
		// presence cannot be sent without one.
		if v.Name == appstate.WAPatchCriticalBlock {
			go c.announceActive()
		}
	case *events.QR:
		// The first QR offer means the pre-login socket is in pairing
		// mode and can take a PairPhone request.
		c.mu.Lock()
		ready := c.qrReady
		c.mu.Unlock()
		if ready != nil {
			ready.fire()
		}
	case *events.GroupInfo:
		// Membership and metadata changed: the joined listing is stale,
		// and a new title is learned whether or not it came with a name.
		c.invalidateGroups()
		if v.Name != nil {
			c.learnGroupName(v.JID, v.Name.Name)
		}
	case *events.JoinedGroup:
		c.invalidateGroups()
		c.learnGroupName(v.GroupInfo.JID, v.GroupInfo.GroupName.Name)
	case *events.Disconnected:
		c.setState("reconnecting", "Connection lost; reconnecting.")
	case *events.LoggedOut:
		c.setState("unpaired", "This device was unlinked from the phone.")
	case *events.StreamReplaced:
		c.setState("disconnected", "Another process connected with the same WhatsApp session.")
	case *events.ConnectFailure:
		c.setState("error", "WhatsApp connection failure: "+v.Message)
	case *events.TemporaryBan:
		c.setState("error", "WhatsApp temporarily banned this connection: "+v.String())
	}
}

// activePulse is how long the device shows as online when it announces
// itself.
const activePulse = 5 * time.Second

// announceActive marks the linked device as used. The phone's "last
// active" time moves on an available presence, not on connecting or
// sending, and WhatsApp logs out a device that stays unused for weeks.
// Going unavailable again keeps the phone's notifications coming.
func (c *Channel) announceActive() {
	c.mu.Lock()
	ctx, client := c.life, c.client
	c.mu.Unlock()
	if client == nil || !client.IsLoggedIn() {
		return
	}
	if err := client.SendPresence(ctx, types.PresenceAvailable); err != nil {
		if !errors.Is(err, whatsmeow.ErrNoPushName) {
			c.log.Warn("could not mark the WhatsApp device as active", "error", err)
		}
		return
	}
	select {
	case <-ctx.Done():
	case <-time.After(activePulse):
	}
	if err := client.SendPresence(context.WithoutCancel(ctx), types.PresenceUnavailable); err != nil {
		c.log.Warn("could not take the WhatsApp device offline again", "error", err)
	}
}

// handleReceipt records how far messages this account sent got, in the
// chat index and for the rooms whose replies they were. Only delivered and
// read count: "sender" receipts acknowledge the account's own other
// devices, "read-self" is the owner reading on their phone, and "retry" is
// a decryption failure.
func (c *Channel) handleReceipt(v *events.Receipt) {
	var receipt valueobject.Receipt
	switch v.Type {
	case types.ReceiptTypeDelivered:
		receipt = valueobject.ReceiptDelivered
	case types.ReceiptTypeRead:
		receipt = valueobject.ReceiptRead
	default:
		return
	}
	if len(v.MessageIDs) == 0 {
		return
	}
	ids := make([]string, 0, len(v.MessageIDs))
	for _, id := range v.MessageIDs {
		ids = append(ids, id)
	}
	if c.index != nil {
		if err := c.index.MarkReceipt(context.Background(), name, v.Chat.ToNonAD().String(), ids, receipt); err != nil {
			c.log.Warn("could not record a WhatsApp receipt", "error", err)
		}
	}
	c.mu.Lock()
	handler := c.handler
	c.mu.Unlock()
	if handler != nil {
		go handler.HandleReceipt(context.Background(), c.Name(), ids, receipt)
	}
}

func (c *Channel) clientCopy() *whatsmeow.Client {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.client
}

// lookupClient is the slice of the WhatsApp client the on-demand lookups
// need: group detail and profile pictures. *whatsmeow.Client satisfies it;
// tests substitute a fake.
type lookupClient interface {
	IsLoggedIn() bool
	GetGroupInfo(ctx context.Context, jid types.JID) (*types.GroupInfo, error)
	GetProfilePictureInfo(ctx context.Context, jid types.JID, params *whatsmeow.GetProfilePictureParams) (*types.ProfilePictureInfo, error)
}

var _ lookupClient = (*whatsmeow.Client)(nil)

// lookup returns the connected client through the lookupClient interface,
// or nil when nothing is connected. clientCopy's typed nil must not leak
// into the interface or the disconnected check would never fire.
func (c *Channel) lookup() lookupClient {
	if client := c.clientCopy(); client != nil {
		return client
	}
	return nil
}

// handleMessage gates one message and hands it on.
func (c *Channel) handleMessage(evt *events.Message) {
	info := evt.Info
	if info.IsFromMe || info.Chat.IsEmpty() || info.Sender.IsEmpty() || evt.IsEdit {
		return
	}
	if info.Chat.Server == types.BroadcastServer || info.Chat.Server == types.NewsletterServer || info.Chat.User == "status" {
		return
	}
	c.mu.Lock()
	cfg, handler := c.cfg, c.handler
	c.mu.Unlock()
	if !cfg.Enabled || handler == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	text := waText(evt.Message)
	pollSentHere := false
	if mk := pollCreationKey(evt.Message); mk != nil && mk.GetFromMe() {
		pollSentHere = c.sentHere(ctx, info.Chat, mk.GetID())
	}
	addressed := true
	if info.IsGroup {
		switch cfg.GroupPolicy {
		case "disabled":
			return
		case "mention":
			addressed = pollSentHere || c.mentionsMe(ctx, info.Chat, evt.Message, text)
			if !addressed && !strings.HasPrefix(text, "/") {
				return
			}
		}
	}
	if !info.Timestamp.IsZero() && time.Since(info.Timestamp) > maxMessageAge {
		return
	}
	// Contacts decide who may talk to the device; ask before any media is
	// downloaded for a sender who may be turned away.
	senders := c.identities(ctx, info.Sender, info.SenderAlt)
	admitChatName := ""
	if info.IsGroup {
		if title := c.groupName(ctx, info.Chat); title != groupFallbackName(info.Chat) {
			admitChatName = title
		}
	}
	if !handler.Admit(ctx, dservice.AdmitQuery{Channel: name, Sender: senders, ChatID: info.Chat.ToNonAD().String(), ChatName: admitChatName,
		Group: info.IsGroup, SenderName: strings.TrimSpace(info.PushName)}) {
		return
	}
	text = c.stripOwnMentions(text)
	m := evt.Message
	var vote *dservice.PollVote
	if upd := m.GetPollUpdateMessage(); upd != nil {
		mk := upd.GetPollCreationMessageKey()
		// A poll the owner sent through a send request is ordinary chat
		// content: its votes reach the room as text, not as an answer.
		explicit := false
		if mk.GetFromMe() {
			if explicitNames, ok := c.explicitPollOptions(ctx, info.Chat, mk.GetID()); ok {
				explicit = true
				c.rememberPoll(info.Chat.ToNonAD().String(), mk.GetID(), explicitNames)
			}
		}
		picked, ok := c.decodeVote(ctx, evt, mk)
		switch {
		case explicit && len(picked) > 0:
			text = joinText(text, "[Poll vote: "+strings.Join(picked, ", ")+"]\n[Poll ID: "+mk.GetID()+"]")
		case explicit:
			text = joinText(text, "[Poll vote]\n[Poll ID: "+mk.GetID()+"]")
		case pollSentHere:
			// Only a poll this device sent can answer a room's request.
			if !ok {
				picked = nil
			}
			vote = &dservice.PollVote{PollID: mk.GetID(), Selected: picked}
		case len(picked) > 0:
			text = joinText(text, "[Poll vote: "+strings.Join(picked, ", ")+"]")
		default:
			text = joinText(text, "[Poll vote]")
		}
	}
	if p := pollCreation(m); p != nil {
		text = joinText(text, pollText(p))
		names := []string{}
		for _, o := range p.GetOptions() {
			if n := strings.TrimSpace(o.GetOptionName()); n != "" {
				names = append(names, n)
			}
		}
		c.rememberPoll(info.Chat.String(), info.ID, names)
	}
	if add := m.GetPollAddOptionMessage(); add != nil {
		text = joinText(text, c.rememberPollOption(add))
	}
	files, text := c.inboundFiles(ctx, m, info.ID, text)
	if vote != nil {
		text, files = "", nil
	} else if strings.TrimSpace(text) == "" && len(files) == 0 {
		return
	}
	chatJID := info.Chat.ToNonAD().String()
	chat, err := valueobject.NewChatRef(name, chatJID, "")
	if err != nil {
		return
	}
	sender := strings.TrimSpace(info.PushName)
	if sender == "" {
		sender = "+" + info.Sender.User
	}
	chatName := sender
	if info.IsGroup {
		chatName = c.groupName(ctx, info.Chat)
	}
	if client := c.clientCopy(); client != nil && cfg.ReadReceipts {
		_ = client.MarkRead(ctx, []types.MessageID{info.ID}, time.Now(), info.Chat, info.Sender)
	}
	handler.HandleInbound(ctx, dservice.InboundMessage{
		Chat: chat, MessageID: chatJID + ":" + info.ID,
		SenderID: info.Sender.ToNonAD().String(), SenderName: sender, ChatName: chatName, Sender: senders,
		Text: text, Quote: quoteOf(m), Group: info.IsGroup, Addressed: addressed, Files: files, Vote: vote, At: info.Timestamp,
	})
}

// identities are the contact identities WhatsApp asserts for a sender:
// each JID and its phone-number/LID counterpart from the device store,
// without the device part, user servers only. A phone-number JID comes
// first, then a hosted one, then the LIDs; bare digits are never emitted,
// because a LID's digits are not a phone number.
func (c *Channel) identities(ctx context.Context, jids ...types.JID) []valueobject.ContactIdentity {
	client := c.clientCopy()
	rank := map[string]int{types.DefaultUserServer: 0, types.HostedServer: 1, types.HiddenUserServer: 2, types.HostedLIDServer: 3}
	var all []types.JID
	for _, j := range jids {
		if j.IsEmpty() {
			continue
		}
		all = append(all, j)
		if client != nil && client.Store != nil && client.Store.LIDs != nil {
			if alt, err := client.Store.GetAltJID(ctx, j); err == nil && !alt.IsEmpty() {
				all = append(all, alt)
			}
		}
	}
	out := []valueobject.ContactIdentity{}
	for _, j := range all {
		if _, ok := rank[j.Server]; !ok {
			continue
		}
		id := valueobject.ContactIdentity{Channel: name, ExternalID: j.ToNonAD().String()}
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	slices.SortStableFunc(out, func(a, b valueobject.ContactIdentity) int {
		return rank[serverOf(a.ExternalID)] - rank[serverOf(b.ExternalID)]
	})
	return out
}

// serverOf is the server part of a JID string.
func serverOf(jid string) string {
	_, server, _ := strings.Cut(jid, "@")
	return server
}

// ownIDs are the number and LID of the linked account, normalized.
func (c *Channel) ownIDs() map[string]bool {
	client := c.clientCopy()
	out := map[string]bool{}
	if client == nil {
		return out
	}
	if client.Store.ID != nil {
		out[normalizeNumber(client.Store.ID.User)] = true
	}
	if !client.Store.LID.IsEmpty() {
		out[normalizeNumber(client.Store.LID.User)] = true
	}
	return out
}

// mentionsMe reports a group message that @mentions the linked account or
// replies to a message this device sent.
func (c *Channel) mentionsMe(ctx context.Context, chat types.JID, msg *waE2E.Message, text string) bool {
	own := c.ownIDs()
	if len(own) == 0 {
		return false
	}
	for _, ci := range contextInfos(msg) {
		if ci == nil {
			continue
		}
		for _, jid := range ci.GetMentionedJID() {
			if own[normalizeNumber(jid)] {
				return true
			}
		}
		if p := ci.GetParticipant(); p != "" && own[normalizeNumber(p)] && c.sentHere(ctx, chat, ci.GetStanzaID()) {
			return true
		}
	}
	lower := strings.ToLower(text)
	for id := range own {
		if id != "" && containsNumberMention(lower, id) {
			return true
		}
	}
	return false
}

// containsNumberMention finds "@<id>" without accepting the longer number
// that merely starts with it. The text is already lowercase.
func containsNumberMention(lower, id string) bool {
	needle := "@" + id
	for start := 0; ; {
		i := strings.Index(lower[start:], needle)
		if i < 0 {
			return false
		}
		i += start
		end := i + len(needle)
		if end == len(lower) || lower[end] < '0' || lower[end] > '9' {
			return true
		}
		start = i + 1
	}
}

// contextInfos are the reply and mention contexts of every kind of message
// a chat can send.
func contextInfos(msg *waE2E.Message) []*waE2E.ContextInfo {
	if msg == nil {
		return nil
	}
	return []*waE2E.ContextInfo{
		msg.GetExtendedTextMessage().GetContextInfo(), msg.GetImageMessage().GetContextInfo(),
		msg.GetVideoMessage().GetContextInfo(), msg.GetDocumentMessage().GetContextInfo(),
		msg.GetAudioMessage().GetContextInfo(), msg.GetStickerMessage().GetContextInfo(),
		msg.GetPtvMessage().GetContextInfo(), msg.GetEventMessage().GetContextInfo(),
		msg.GetLiveLocationMessage().GetContextInfo(), msg.GetGroupInviteMessage().GetContextInfo(),
		msg.GetContactsArrayMessage().GetContextInfo(), msg.GetInteractiveResponseMessage().GetContextInfo(),
		msg.GetButtonsResponseMessage().GetContextInfo(), msg.GetListResponseMessage().GetContextInfo(),
		msg.GetContactMessage().GetContextInfo(), msg.GetLocationMessage().GetContextInfo(),
		pollCreation(msg).GetContextInfo(),
	}
}

// quoteOf is what a reply quotes: the quoted message's text, or a label for
// what it was when it had none ("an image"). It is empty for a message that
// replies to nothing.
func quoteOf(msg *waE2E.Message) string {
	for _, ci := range contextInfos(msg) {
		q := unwrapQuoted(ci.GetQuotedMessage())
		if q == nil {
			continue
		}
		if text := waText(q); text != "" {
			return text
		}
		return quotedKindLabel(q)
	}
	return ""
}

// unwrapQuoted peels view-once and ephemeral wrappers off a quoted message:
// quoted payloads arrive raw, unlike incoming events, which whatsmeow has
// already unwrapped.
func unwrapQuoted(m *waE2E.Message) *waE2E.Message {
	for m != nil {
		inner := m.GetViewOnceMessage().GetMessage()
		if inner == nil {
			inner = m.GetViewOnceMessageV2().GetMessage()
		}
		if inner == nil {
			inner = m.GetViewOnceMessageV2Extension().GetMessage()
		}
		if inner == nil {
			inner = m.GetEphemeralMessage().GetMessage()
		}
		if inner == nil {
			return m
		}
		m = inner
	}
	return nil
}

func quotedKindLabel(m *waE2E.Message) string {
	switch {
	case m.GetImageMessage() != nil:
		return "an image"
	case m.GetVideoMessage() != nil:
		return "a video"
	case m.GetAudioMessage() != nil:
		return "a voice message"
	case m.GetStickerMessage() != nil:
		return "a sticker"
	case m.GetDocumentMessage() != nil:
		return "a document"
	case pollCreation(m) != nil:
		return "a poll"
	case m.GetPollUpdateMessage() != nil:
		return "a poll vote"
	case m.GetPollAddOptionMessage() != nil:
		return "a poll option"
	case m.GetContactMessage() != nil, m.GetContactsArrayMessage() != nil:
		return "a contact"
	case m.GetEventMessage() != nil:
		return "an event"
	case m.GetPtvMessage() != nil:
		return "a video note"
	case m.GetLocationMessage() != nil, m.GetLiveLocationMessage() != nil:
		return "a location"
	case m.GetGroupInviteMessage() != nil:
		return "a group invite"
	}
	return "a message"
}

// stripOwnMentions removes "@<own number>" tokens so the room reads the
// request, not the address.
func (c *Channel) stripOwnMentions(text string) string {
	for id := range c.ownIDs() {
		if id != "" {
			text = strings.ReplaceAll(text, "@"+id, "")
		}
	}
	return strings.TrimSpace(text)
}

// groupFallbackName is the placeholder title for a group whose real
// name is not known yet — an id in words, never a learned title.
func groupFallbackName(jid types.JID) string { return "Group +" + jid.User }

// learnGroupName records a title the channel just learned — from a lookup,
// a metadata event, or the joined-groups listing — and hands it to the app,
// which renames the groups the owner registered. An empty title teaches
// nothing.
func (c *Channel) learnGroupName(jid types.JID, title string) {
	title = strings.TrimSpace(title)
	if title == "" {
		return
	}
	key := jid.ToNonAD().String()
	c.mu.Lock()
	c.groupNames[key] = title
	delete(c.groupMiss, key)
	c.mu.Unlock()
	c.pushGroupNames(dservice.GroupName{ChatID: key, Name: title})
}

// pushGroupNames hands titles to the app off the caller's goroutine; the
// app decides which registered groups they rename.
func (c *Channel) pushGroupNames(names ...dservice.GroupName) {
	if len(names) == 0 {
		return
	}
	c.mu.Lock()
	handler := c.handler
	c.mu.Unlock()
	if handler == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), groupSyncTimeout)
		defer cancel()
		handler.HandleGroupNames(ctx, name, names)
	}()
}

// invalidateGroups drops the joined-groups listing cache after a change
// event so the next read asks WhatsApp again.
func (c *Channel) invalidateGroups() {
	c.mu.Lock()
	c.groupsAt = time.Time{}
	c.mu.Unlock()
}

// syncGroupNames learns every joined group's title after a connect, so a
// registered group gets its name without waiting for a message.
func (c *Channel) syncGroupNames() {
	ctx, cancel := context.WithTimeout(context.Background(), groupSyncTimeout)
	defer cancel()
	groups, err := c.fetchGroups(ctx)
	if err != nil {
		c.log.Warn("could not sync WhatsApp group names", "error", err)
		return
	}
	names := make([]dservice.GroupName, 0, len(groups))
	for _, g := range groups {
		if title := strings.TrimSpace(g.Name); title != "" {
			names = append(names, dservice.GroupName{ChatID: g.JID, Name: title})
		}
	}
	c.pushGroupNames(names...)
}

func (c *Channel) groupName(ctx context.Context, jid types.JID) string {
	key := jid.ToNonAD().String()
	c.mu.Lock()
	n, ok := c.groupNames[key]
	recentMiss := false
	if at, seen := c.groupMiss[key]; seen {
		recentMiss = time.Since(at) < groupNameRetry
	}
	c.mu.Unlock()
	if ok {
		return n
	}
	if recentMiss {
		return groupFallbackName(jid)
	}
	title := ""
	if client := c.clientCopy(); client != nil && client.IsLoggedIn() {
		if info, err := client.GetGroupInfo(ctx, jid); err == nil && info != nil {
			title = info.GroupName.Name
		}
	}
	if strings.TrimSpace(title) == "" {
		c.mu.Lock()
		c.groupMiss[key] = time.Now()
		c.mu.Unlock()
		return groupFallbackName(jid)
	}
	c.learnGroupName(jid, title)
	return strings.TrimSpace(title)
}

func parseJID(chat valueobject.ChatRef) (types.JID, error) {
	raw := chat.ChatID()
	if !strings.Contains(raw, "@") {
		raw += "@" + types.DefaultUserServer
	}
	return types.ParseJID(raw)
}

// Send renders Markdown as WhatsApp markup and sends it. In a group, text
// marking a participant "@<digits>" goes out as a mention (mention.go).
func (c *Channel) Send(ctx context.Context, chat valueobject.ChatRef, md string) ([]string, error) {
	jid, err := parseJID(chat)
	if err != nil {
		return nil, err
	}
	client := c.clientCopy()
	if client == nil || !client.IsLoggedIn() {
		return nil, errors.New("WhatsApp is not connected")
	}
	text := markup.Render(strings.TrimSpace(md), markup.WhatsApp)
	if r := []rune(text); len(r) > maxReplyRunes {
		text = string(r[:maxReplyRunes-1]) + "…"
	}
	if text == "" {
		text = "Done."
	}
	msg := c.textMessage(ctx, c.lookup(), jid, text)
	var ids []string
	err = c.paced(ctx, jid.String(), func(sendCtx context.Context) error {
		resp, err := client.SendMessage(sendCtx, jid, msg)
		if err != nil {
			return err
		}
		ids = []string{resp.ID}
		c.indexSent(sendCtx, jid, resp, msg, false)
		return nil
	})
	return ids, err
}

// Typing shows "typing…" until stop is called, when the settings allow it.
func (c *Channel) Typing(ctx context.Context, chat valueobject.ChatRef) func() {
	c.mu.Lock()
	enabled := c.cfg.SendTyping
	c.mu.Unlock()
	jid, err := parseJID(chat)
	client := c.clientCopy()
	if !enabled || err != nil || client == nil {
		return func() {}
	}
	tctx, cancel := context.WithCancel(ctx)
	go func() {
		for {
			_ = client.SendChatPresence(context.Background(), jid, types.ChatPresenceComposing, types.ChatPresenceMediaText)
			select {
			case <-tctx.Done():
				_ = client.SendChatPresence(context.Background(), jid, types.ChatPresencePaused, types.ChatPresenceMediaText)
				return
			case <-time.After(typingEvery):
			}
		}
	}()
	return cancel
}

// Group is one group the linked account has joined.
type Group struct {
	JID          string `json:"jid"`
	Name         string `json:"name"`
	Participants int    `json:"participants"`
}

// Groups lists the joined groups, for picking the ones the assistant may
// answer in (contact groups). The listing is cached for joinedGroupsTTL;
// every fresh fetch also learns the titles it carries.
func (c *Channel) Groups(ctx context.Context) ([]Group, error) {
	c.mu.Lock()
	if !c.groupsAt.IsZero() && time.Since(c.groupsAt) < joinedGroupsTTL {
		out := c.groupsList
		c.mu.Unlock()
		return out, nil
	}
	c.mu.Unlock()
	return c.fetchGroups(ctx)
}

// fetchGroups asks WhatsApp for the joined groups, caches the listing, and
// learns every title it carries. syncGroupNames uses it for the connect
// sweep; Groups serves it through the cache.
func (c *Channel) fetchGroups(ctx context.Context) ([]Group, error) {
	client := c.clientCopy()
	if client == nil || !client.IsLoggedIn() {
		return nil, errors.New("WhatsApp is not connected")
	}
	list, err := client.GetJoinedGroups(ctx)
	if err != nil {
		return nil, err
	}
	out := []Group{}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, g := range list {
		if g == nil || g.JID.IsEmpty() {
			continue
		}
		jid := g.JID.ToNonAD().String()
		if title := strings.TrimSpace(g.GroupName.Name); title != "" {
			c.groupNames[jid] = title
			delete(c.groupMiss, jid)
		}
		out = append(out, Group{JID: jid, Name: g.GroupName.Name, Participants: g.ParticipantCount})
	}
	c.groupsList, c.groupsAt = out, time.Now()
	return out, nil
}

// waText extracts the readable text of a message: its body or caption, or
// a short marker for structured messages.
func waText(msg *waE2E.Message) string {
	if msg == nil {
		return ""
	}
	for _, s := range []string{
		msg.GetConversation(), msg.GetExtendedTextMessage().GetText(),
		msg.GetImageMessage().GetCaption(), msg.GetVideoMessage().GetCaption(), msg.GetDocumentMessage().GetCaption(),
		msg.GetButtonsResponseMessage().GetSelectedDisplayText(), msg.GetListResponseMessage().GetTitle(),
	} {
		if s = strings.TrimSpace(s); s != "" {
			return s
		}
	}
	if x := msg.GetLocationMessage(); x != nil {
		return fmt.Sprintf("[Location: %.6f, %.6f]", x.GetDegreesLatitude(), x.GetDegreesLongitude())
	}
	if x := msg.GetContactMessage(); x != nil {
		return "[Contact card: " + x.GetDisplayName() + "]"
	}
	return ""
}

// GroupsJSON is Groups for the HTTP boundary.
func (c *Channel) GroupsJSON(ctx context.Context) (json.RawMessage, error) {
	groups, err := c.Groups(ctx)
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{"data": groups})
}

// GroupJSON is one group's detail through the running connection: name,
// topic, participant count, and owner — a single GetGroupInfo call. It is
// read-only and uncached: it neither touches the joined-groups listing nor
// teaches groupNames, and it never fills a contact group's brief.
func (c *Channel) GroupJSON(ctx context.Context, target string) (json.RawMessage, error) {
	return groupDetail(ctx, c.lookup(), target)
}

// groupDetail is the GroupJSON lookup itself, split out so tests can drive
// it with a fake client.
func groupDetail(ctx context.Context, lc lookupClient, target string) (json.RawMessage, error) {
	raw := strings.TrimSpace(target)
	jid, err := types.ParseJID(raw)
	if err != nil || jid.IsEmpty() || jid.User == "" || jid.Server != types.GroupServer || strings.Count(raw, "@") != 1 {
		return nil, apperror.New(400, "id must be a WhatsApp group JID (…@g.us)", err)
	}
	jid = jid.ToNonAD()
	if lc == nil || !lc.IsLoggedIn() {
		return nil, apperror.New(503, "WhatsApp is not connected", nil)
	}
	info, err := lc.GetGroupInfo(ctx, jid)
	if err != nil {
		return nil, apperror.New(502, "could not get the group from WhatsApp", err)
	}
	if info == nil {
		return nil, apperror.New(502, "WhatsApp returned no group info", nil)
	}
	out := map[string]any{
		"jid":          jid.String(),
		"name":         info.GroupName.Name,
		"topic":        info.Topic,
		"participants": info.ParticipantCount,
	}
	if !info.TopicSetAt.IsZero() {
		out["topicSetAt"] = info.TopicSetAt
	}
	if !info.OwnerJID.IsEmpty() {
		out["owner"] = info.OwnerJID.ToNonAD().String()
	}
	return json.Marshal(out)
}
