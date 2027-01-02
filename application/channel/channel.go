// Package appchannel connects external chats (WhatsApp, Telegram) to rooms.
// A chat is linked to one room; a message from it becomes a turn in that
// room — run through the same turn path the web uses, so the web sees it
// live — and the room's reply goes back to the chat; with the channel's
// progress setting, so does what the assistant says while it works. A few
// slash commands are handled here instead of reaching the agent.
//
// Channels own their wire, identity, allowlist, and text format. This
// package owns the room side: linking, commands, routing of replies, and
// approval pings. It never sees thoughts or tool output leave the web.
package appchannel

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	appcombo "github.com/jahrulnr/nusashell/application/combo"
	appcontact "github.com/jahrulnr/nusashell/application/contact"
	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Runner runs turns the way the web does. The WebSocket hub implements it.
type Runner interface {
	// Run opens a send turn and blocks until it ends. An empty convID
	// mints a room; the room id comes back.
	Run(ctx context.Context, convID, providerID, modelID, content string, attachments []valueobject.Attachment, opts appjob.SendOptions, observe event.TurnEventHandler) (string, appconversation.SendResult, error)
	// Steer adds text to the room's running turn. (false, nil) means no turn
	// took it and the caller may queue; an error means the attempt failed —
	// a durable acceptance may already stand, so the caller must not queue
	// the same words a second time.
	Steer(convID string, in valueobject.UserInput) (bool, error)
	// Cancel stops the room's running turn; false when none runs.
	Cancel(convID string) bool
	// Busy reports whether a turn of the room runs.
	Busy(convID string) bool
}

// Rooms is what this use case reads and changes on rooms.
// *appconversation.ConversationApp satisfies it.
type Rooms interface {
	Info(ctx context.Context, id string) (drepo.ConversationInfo, error)
	List(ctx context.Context) ([]drepo.ConversationInfo, error)
	History(ctx context.Context, id string, start, end int) ([]entity.Message, error)
	Annotate(ctx context.Context, convID string, a appconversation.Annotation) (bool, error)
	PendingApprovals(convID string) []valueobject.ApprovalRequest
	Approve(convID, requestID, optionID string) error
	AnswerElicitation(convID, id string, a valueobject.ElicitationAnswer) error
	// AgentCommands are the slash commands the room's agent session offers.
	AgentCommands(ctx context.Context, convID string) []dservice.AgentCommand
	// Roots are the folders a room's turns work in and the storage that
	// reaches them; a reply's file links resolve only inside them.
	Roots(ctx context.Context, p appconversation.Place) (drepo.Workspace, []string, error)
	// RecordDelivery notes on a reply the files that went to a chat with
	// it and the chat's receipt.
	RecordDelivery(ctx context.Context, convID, msgID string, files []valueobject.Attachment, receipt valueobject.Receipt) error
	// RecordDeliveryFailure notes on a reply a chat that refused it, so the
	// room shows the loss instead of an unanswered silence.
	RecordDeliveryFailure(ctx context.Context, convID, msgID string, failure valueobject.DeliveryFailure) error
}

// Runtime is what a turn runs on: an agent, or a provider and model with
// the reasoning effort its role starts on.
type Runtime struct {
	Kind       enum.Runtime
	AgentID    string
	ProviderID string
	ModelID    string
	Effort     enum.Effort
	// Combo is the name of the model combo the ids name; "" for anything
	// else.
	Combo string
}

func (r Runtime) empty() bool { return r.Kind == "" }

func (r Runtime) String() string {
	if r.Kind.MirrorsAgentCommands() {
		if r.ModelID != "" {
			return r.AgentID + "/" + r.ModelID + " (ACP)"
		}
		return r.AgentID + " (ACP)"
	}
	if r.Combo != "" {
		return r.Combo + " (model combo)"
	}
	return r.ProviderID + "/" + r.ModelID + " (API)"
}

// Choice is one runtime a chat may switch to with /use.
type Choice struct {
	Runtime Runtime
	Name    string
}

// Contacts turns a sender into an admission (application/contact) and, when
// a channel unlinks, forgets what that channel showed and the owner never
// configured (ADR-0015 §1).
type Contacts interface {
	Resolve(ctx context.Context, in appcontact.ResolveInput) (aggregate.Admission, error)
	// Intake answers a channel's mid-turn rule (ADR-0015 §7).
	Intake(ctx context.Context, channel string) (enum.ChannelIntake, error)
	// Replies answers what a channel's chats get back from a turn
	// (ADR-0015 §9).
	Replies(ctx context.Context, channel string) (enum.ChannelReplies, error)
	// LearnGroupNames renames the channel's registered groups to the titles
	// it reports; groups the owner never added are ignored.
	LearnGroupNames(ctx context.Context, channel string, names []dservice.GroupName) error
	// ForgetChannel forgets one unlinked channel's unconfigured contacts,
	// groups, requests, and archived chats.
	ForgetChannel(ctx context.Context, channel string) (appcontact.PurgeReport, error)
}

type askedSender struct{ channel, externalID string }

// askOwnerEvery is the least gap between two prompts to the owner about the
// same sender.
const askOwnerEvery = 24 * time.Hour

// Catalog answers which runtimes exist and which one a new chat starts on.
type Catalog interface {
	// Default is the runtime for a room opened from a chat.
	Default(ctx context.Context) (Runtime, error)
	// Choices lists the runtimes /use can pick.
	Choices(ctx context.Context) ([]Choice, error)
}

// App is the channel use case.
type App struct {
	links drepo.ChannelLink
	index drepo.ChatIndex
	// resident names the resident room (NusaBoss), "" while there is none.
	// The owner's private chats talk to it instead of a thread of their own.
	resident func() string
	inbound  drepo.InboundLog
	uploads  drepo.Uploads
	projects drepo.Project
	rooms    Rooms
	runner   Runner
	catalog  Catalog
	contacts Contacts

	// chatRoot answers chats.workspace: the root each chat's own folder sits
	// under. Nil means the composition wired none, and no room is bound to a
	// chat workspace.
	chatRoot       func() (string, error)
	askOwner       func(channel, name string)
	asked          map[askedSender]time.Time
	contactsWarned bool
	log            *slog.Logger

	mu       sync.Mutex
	channels map[string]dservice.Channel
	next     map[string]Runtime             // /use picks waiting for the room's next turn
	origins  map[string]valueobject.ChatRef // the chat each running turn came from
	polls    map[string]*pollWaiter         // polls sent for running turns' requests
	// sent maps a chat's message id ("channel|id") to the reply it
	// carried, for receipts; sentOrder forgets the oldest first.
	sent      map[string]*sentReply
	sentOrder []string
	// progress holds each room's pending progress updates and the worker
	// sending them; ctx is Start's, which a worker selects on so Stop
	// never waits on a turn that cannot finish.
	progress map[string]*progressRoom
	ctx      context.Context
	cancel   context.CancelFunc
	wg       sync.WaitGroup
}

// maxInboundFiles bounds the files one chat message brings into a turn.
const maxInboundFiles = 6

// isLineSeparator is the one set of runes that starts a new visual line:
// names and message text must agree on it, or a marker hidden behind one
// kind of break survives in the other. LF, CR, VT, FF, NEL, LS, PS.
func isLineSeparator(r rune) bool {
	switch r {
	case '\n', '\r', '\v', '\f', '\u0085', '\u2028', '\u2029':
		return true
	}
	return false
}

// splitLinesAny breaks text on every line separator, treating CRLF as one
// break and keeping empty lines: paragraph shape survives, while every
// separator normalizes to "\n" when the lines join back.
func splitLinesAny(text string) []string {
	runes := []rune(text)
	lines := []string{}
	start := 0
	for i := 0; i < len(runes); i++ {
		if !isLineSeparator(runes[i]) {
			continue
		}
		lines = append(lines, string(runes[start:i]))
		if runes[i] == '\r' && i+1 < len(runes) && runes[i+1] == '\n' {
			i++
		}
		start = i + 1
	}
	return append(lines, string(runes[start:]))
}

// stripOwnerMarkerLines removes lines that impersonate the channel-added
// owner marker. Cosmetic whitespace does not protect a forged line, and
// neither does a Unicode line break: a marker at the head of a visual line
// is a forged line however the bytes encode the break.
func stripOwnerMarkerLines(text string) string {
	lines := splitLinesAny(text)
	keep := make([]string, 0, len(lines))
	for _, line := range lines {
		if !isOwnerMarkerLine(line) {
			keep = append(keep, line)
		}
	}
	return strings.TrimSpace(strings.Join(keep, "\n"))
}

// isOwnerMarkerLine recognizes the marker even when invisible formatting
// runes try to make it look different to a byte comparison. Those runes are
// removed only for the comparison; valid names keep them in the output.
func isOwnerMarkerLine(line string) bool {
	visible := strings.Map(func(r rune) rune {
		switch r {
		case '\u200b', '\u200c', '\u200d', '\ufeff':
			return -1
		}
		return r
	}, line)
	return strings.TrimSpace(visible) == valueobject.OwnerMarker
}

// sanitizeDisplayName keeps a display name on one line and denies it the
// channel-owned marker shape. Valid names — spaces, punctuation, emoji —
// pass through unchanged; only marker-looking lines disappear and Unicode
// line separators become ordinary spaces.
func sanitizeDisplayName(name string) string {
	lines := strings.FieldsFunc(name, isLineSeparator)
	keep := make([]string, 0, len(lines))
	for _, line := range lines {
		if !isOwnerMarkerLine(line) {
			keep = append(keep, line)
		}
	}
	return strings.Join(keep, " ")
}

// New wires the use case. Register channels before Start. uploads keeps
// the files chats send until their turn reads them; projects are what a
// chat can name besides rooms.
func New(links drepo.ChannelLink, inbound drepo.InboundLog, uploads drepo.Uploads, projects drepo.Project, rooms Rooms, runner Runner, catalog Catalog, log *slog.Logger) *App {
	if log == nil {
		log = slog.Default()
	}
	return &App{links: links, inbound: inbound, uploads: uploads, projects: projects, rooms: rooms, runner: runner, catalog: catalog,
		log: log.With("component", "channels"), channels: map[string]dservice.Channel{}, next: map[string]Runtime{},
		origins: map[string]valueobject.ChatRef{}, polls: map[string]*pollWaiter{}, sent: map[string]*sentReply{},
		progress: map[string]*progressRoom{}, ctx: context.Background()}
}

// UseContacts sets the contact resolver. It must be set before Start; nil
// refuses every message.
func (a *App) UseContacts(c Contacts) {
	a.mu.Lock()
	a.contacts = c
	a.asked = map[askedSender]time.Time{}
	a.contactsWarned = false
	a.mu.Unlock()
}

// UseAskOwner sets the hook told when a refusal asks the owner.
func (a *App) UseAskOwner(fn func(channel, name string)) {
	a.mu.Lock()
	a.askOwner = fn
	a.mu.Unlock()
}

// UseChatWorkspace sets the root each chat's room keeps its own folder
// under (chats.workspace). It must be called before Start; nil leaves every
// room on the driver's own default workspace.
func (a *App) UseChatWorkspace(root func() (string, error)) {
	a.mu.Lock()
	a.chatRoot = root
	a.mu.Unlock()
}

// chatWorkspaceRoot answers the wired chats.workspace resolver, nil when the
// composition set none.
func (a *App) chatWorkspaceRoot() func() (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.chatRoot
}

// prepareChatWorkspace creates the folder this chat's room works in and
// answers it. A composition with no root wired answers "", nil — the room
// keeps the driver's default workspace. Every failure is the caller's to
// report: a chat whose folder cannot be made never falls back to another
// folder, the owner's home included.
func (a *App) prepareChatWorkspace(chat valueobject.ChatRef) (string, error) {
	root := a.chatWorkspaceRoot()
	if root == nil {
		return "", nil
	}
	dir, err := root()
	if err != nil {
		return "", err
	}
	workspace, err := valueobject.ChatWorkspaceDir(dir, chat)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		return "", err
	}
	return workspace, nil
}

// Admit is the channel's early gate; HandleInbound resolves again before use.
func (a *App) Admit(ctx context.Context, q dservice.AdmitQuery) bool {
	return a.admission(ctx, q).Admit
}

// admission resolves a sender fail-closed and throttles owner prompts.
func (a *App) admission(ctx context.Context, q dservice.AdmitQuery) aggregate.Admission {
	a.mu.Lock()
	contacts, hook := a.contacts, a.askOwner
	a.mu.Unlock()
	if contacts == nil {
		a.mu.Lock()
		warned := a.contactsWarned
		a.contactsWarned = true
		a.mu.Unlock()
		if !warned {
			a.log.Warn("channel messages refused: contacts are not wired", "channel", q.Channel)
		}
		return aggregate.Admission{Reason: aggregate.RefuseUnknown}
	}
	adm, err := contacts.Resolve(ctx, appcontact.ResolveInput{Channel: q.Channel, Sender: q.Sender, ChatID: q.ChatID, ChatName: q.ChatName, Group: q.Group, SenderName: q.SenderName})
	if err != nil {
		a.log.Warn("could not resolve a channel sender", "channel", q.Channel, "error", err)
		return aggregate.Admission{Reason: aggregate.RefuseUnknown}
	}
	if adm.AskOwner && hook != nil && len(q.Sender) > 0 {
		key := askedSender{channel: q.Channel, externalID: q.Sender[0].ExternalID}
		now := time.Now()
		a.mu.Lock()
		last, seen := a.asked[key]
		if !seen || now.Sub(last) >= askOwnerEvery {
			if a.asked == nil {
				a.asked = map[askedSender]time.Time{}
			}
			// Forget senders whose quiet period is over, so the map holds at
			// most a day of askers.
			for k, at := range a.asked {
				if now.Sub(at) >= askOwnerEvery {
					delete(a.asked, k)
				}
			}
			a.asked[key] = now
			seen = false
		}
		a.mu.Unlock()
		if !seen {
			name := strings.TrimSpace(q.SenderName)
			if name == "" {
				name = q.Sender[0].ExternalID
			}
			hook(q.Channel, name)
		}
	}
	return adm
}

// UseResident sets how the resident room is found. The owner's private chat
// is the owner talking to the resident assistant, so it belongs to that room
// rather than to a thread of its own.
func (a *App) UseResident(id func() string) {
	a.mu.Lock()
	a.resident = id
	a.mu.Unlock()
}

// residentFor is the resident room a message must reach: the owner writing in
// a private chat, while the resident room exists. Any other message — a
// group, someone else, or no resident room — answers "".
func (a *App) residentFor(in dservice.InboundMessage) string {
	if !in.FromOwner || in.Group {
		return ""
	}
	a.mu.Lock()
	id := a.resident
	a.mu.Unlock()
	if id == nil {
		return ""
	}
	return id()
}

// Origin is the chat the room's running turn came from; false when no
// chat turn runs there.
func (a *App) Origin(convID string) (valueobject.ChatRef, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	c, ok := a.origins[convID]
	return c, ok
}

// Register adds a channel.
func (a *App) Register(ch dservice.Channel) {
	a.mu.Lock()
	a.channels[ch.Name()] = ch
	a.mu.Unlock()
}

// Channel returns a registered channel.
func (a *App) Channel(name string) (dservice.Channel, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	ch, ok := a.channels[name]
	return ch, ok
}

// Statuses lists every registered channel's status, by name.
func (a *App) Statuses() []dservice.ChannelStatus {
	a.mu.Lock()
	list := make([]dservice.Channel, 0, len(a.channels))
	for _, ch := range a.channels {
		list = append(list, ch)
	}
	a.mu.Unlock()
	out := make([]dservice.ChannelStatus, 0, len(list))
	for _, ch := range list {
		out = append(out, ch.Status())
	}
	slices.SortFunc(out, func(x, y dservice.ChannelStatus) int { return strings.Compare(x.Name, y.Name) })
	return out
}

// Logout unlinks a channel's account, then forgets what that channel showed
// and the owner never configured (ADR-0015 §1). The account is already gone
// when the forgetting runs: a failure there is logged, never returned.
func (a *App) Logout(ctx context.Context, name string) error {
	ch, ok := a.Channel(name)
	if !ok {
		return apperror.NewNotFoundError("channel "+name, nil)
	}
	if err := ch.Logout(ctx); err != nil {
		a.log.Warn("channel logout failed; its unconfigured contacts were not forgotten", "channel", name, "error", err)
		return err
	}
	a.forgetChannel(ctx, name)
	return nil
}

// UpdateSettings writes a channel's own settings document. A write that takes
// away the credential the channel connects with — Telegram's bot token —
// unlinks it, so it forgets what it showed exactly as Logout does.
func (a *App) UpdateSettings(ctx context.Context, name string, raw []byte) error {
	ch, ok := a.Channel(name)
	if !ok {
		return apperror.NewNotFoundError("channel "+name, nil)
	}
	before, _ := ch.Settings(ctx)
	if err := ch.UpdateSettings(ctx, raw); err != nil {
		return err
	}
	after, err := ch.Settings(ctx)
	if err != nil {
		return err
	}
	if credentialed(before) && !credentialed(after) {
		a.forgetChannel(ctx, name)
	}
	return nil
}

// forgetChannel is the unlink cleanup: best effort, always logged.
func (a *App) forgetChannel(ctx context.Context, name string) {
	a.mu.Lock()
	contacts := a.contacts
	a.mu.Unlock()
	if contacts == nil {
		a.log.Warn("could not forget an unlinked channel's unconfigured contacts: contacts are not wired", "channel", name)
		return
	}
	rep, err := contacts.ForgetChannel(ctx, name)
	if err != nil {
		a.log.Warn("could not forget an unlinked channel's unconfigured contacts", "channel", name, "error", err)
		return
	}
	a.log.Info("forgot an unlinked channel's unconfigured contacts", "channel", name,
		"contacts", rep.Contacts, "groups", rep.Groups, "requests", rep.Requests, "chats", rep.Chats, "messages", rep.Messages)
}

// credentialed reports whether a channel's own settings document says it
// holds the account credential it connects with (Telegram's `tokenSet`); no
// other channel keeps one there, so no write to it is an unlink.
func credentialed(raw []byte) bool {
	var doc struct {
		TokenSet bool `json:"tokenSet"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return false
	}
	return doc.TokenSet
}

// Start starts every channel and the dedupe-log pruning. It returns once
// the channels have started their own background work.
func (a *App) Start(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	a.ctx = ctx
	a.cancel = cancel
	a.mu.Lock()
	list := make([]dservice.Channel, 0, len(a.channels))
	for _, ch := range a.channels {
		list = append(list, ch)
	}
	a.mu.Unlock()
	for _, ch := range list {
		if err := ch.Start(ctx, a); err != nil {
			a.log.Warn("channel failed to start", "channel", ch.Name(), "error", err)
		}
	}
	a.wg.Go(func() {
		t := time.NewTicker(time.Hour)
		defer t.Stop()
		for {
			_ = a.inbound.Prune(context.Background(), time.Now().Add(-7*24*time.Hour))
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	})
}

// Stop stops every channel and waits for in-flight chat turns to report.
func (a *App) Stop() {
	if a.cancel != nil {
		a.cancel()
	}
	a.mu.Lock()
	list := make([]dservice.Channel, 0, len(a.channels))
	for _, ch := range a.channels {
		list = append(list, ch)
	}
	a.mu.Unlock()
	for _, ch := range list {
		_ = ch.Stop()
	}
	a.wg.Wait()
}

// HandleInbound takes one chat message. The work runs on its own goroutine
// so a slow turn never stalls the channel's receive loop.
func (a *App) HandleInbound(_ context.Context, in dservice.InboundMessage) {
	a.wg.Go(func() { a.process(context.Background(), in) })
}

// HandleGroupNames takes the titles a channel reports for groups it knows
// and lets contacts rename the registered ones. Nothing is created: a title
// is metadata, never admission (ADR-0015).
func (a *App) HandleGroupNames(ctx context.Context, channel string, names []dservice.GroupName) {
	if len(names) == 0 {
		return
	}
	a.mu.Lock()
	contacts := a.contacts
	a.mu.Unlock()
	if contacts == nil {
		return
	}
	if err := contacts.LearnGroupNames(ctx, channel, names); err != nil {
		a.log.Warn("could not learn group names", "channel", channel, "error", err)
	}
}

// reply sends text to the chat a message came from; failures are logged.
func (a *App) reply(ctx context.Context, chat valueobject.ChatRef, text string) {
	ch, ok := a.Channel(chat.Channel())
	if !ok {
		return
	}
	if _, err := ch.Send(ctx, chat, text); err != nil {
		a.log.Warn("could not reply on channel", "channel", chat.Channel(), "error", err)
	}
}

func (a *App) process(ctx context.Context, in dservice.InboundMessage) {
	chat := in.Chat
	if in.MessageID != "" {
		fresh, err := a.inbound.Claim(ctx, chat.Channel(), in.MessageID)
		if err != nil {
			a.log.Warn("could not record an inbound message", "error", err)
			return
		}
		if !fresh {
			return
		}
	}
	adm := a.admission(ctx, dservice.AdmitQuery{Channel: chat.Channel(), Sender: in.Sender, ChatID: chat.ChatID(), Group: in.Group, SenderName: in.SenderName})
	if !adm.Admit {
		return
	}
	in.FromOwner = adm.Owner
	if in.Vote != nil {
		a.vote(ctx, in)
		return
	}
	text := stripOwnerMarkerLines(strings.TrimSpace(in.Text))
	if text == "" && len(in.Files) == 0 {
		return
	}
	convID := ""
	if l, err := a.links.Find(ctx, chat); err == nil {
		convID = l.ConversationID()
	} else if apperror.As(err).StatusCode() != apperror.StatusNotFound {
		a.log.Warn("could not read a channel link", "error", err)
		return
	}
	// The owner's private chat is always the resident room's: a link that
	// still points elsewhere (or none yet) is moved there before anything
	// reads it.
	resident := a.residentFor(in)
	if resident != "" && convID != resident {
		if err := a.link(ctx, in, resident); err != nil {
			a.reply(ctx, chat, "Could not link this chat to NusaBoss: "+err.Error())
			return
		}
		convID = resident
	}
	if cmd, args, ok := parseCommand(text); ok {
		if a.command(ctx, in, convID, cmd, args) {
			return
		}
	}
	// A group message nobody wrote to this account — a slash command meant
	// for another bot or tool — never becomes a turn.
	if in.Group && !in.Addressed {
		return
	}
	// Who sent it, what it answers, and what did not arrive ride the line as
	// its chat record — the body is what the sender typed — so the room's
	// model reads them as a head and the web draws them from data.
	sender := ""
	if in.Group {
		sender = strings.TrimSpace(sanitizeDisplayName(in.SenderName))
	}
	var files []valueobject.Attachment
	lost := 0
	for i, f := range in.Files {
		if i >= maxInboundFiles {
			lost += len(in.Files) - i
			break
		}
		name := f.Name
		if name == "" {
			name = fmt.Sprintf("attachment-%d", i+1)
		}
		mediaType := f.MediaType
		if mediaType == "" {
			mediaType = http.DetectContentType(f.Data)
		}
		_, att, err := a.uploads.Save(ctx, name, mediaType, f.Data)
		if err != nil {
			a.log.Warn("could not keep a file a chat sent", "channel", chat.Channel(), "error", err)
			lost++
			continue
		}
		files = append(files, att)
	}
	source := valueobject.NewChatSource(chat.Channel(), sender, in.FromOwner, in.Quote, lost)
	// The verified sender identities ride the line as authorization input:
	// the job re-resolves them at execution, so a grant narrowed after
	// acceptance still applies. Display fields above stay untrusted.
	source.Actor = &valueobject.ChannelActor{ChatID: chat.ChatID(), Thread: chat.Thread(), Group: in.Group, Identities: slices.Clone(in.Sender)}
	var refs []valueobject.Reference
	if in.Inline {
		refs = a.inlineReferences(ctx, text)
	}
	// Chat intake (ADR-0015 §7): in queue mode every message waits its turn;
	// in steer mode a plain-text message may join the running turn, and the
	// turn itself decides whether this sender may fold in — anything it
	// refuses is queued below, once.
	steerable := convID != "" && len(files) == 0 && len(refs) == 0 && a.intake(ctx, chat.Channel()) == enum.ChannelIntakeSteer
	if steerable && convID == resident {
		// The resident room folds only into a turn a chat started: a
		// heartbeat's reply does not come back to this chat.
		_, steerable = a.Origin(convID)
	}
	if steerable && a.runner.Busy(convID) {
		steered, serr := a.runner.Steer(convID, valueobject.UserInput{Text: text, Chat: &source, Origin: enum.TurnOriginChannel})
		if serr != nil {
			// The steer failed, not refused: the durable acceptance may
			// already stand, so queueing the same words again could deliver
			// them twice. The record stays for reconciliation and the chat
			// hears the failure.
			a.log.Warn("could not steer a channel message into the running turn", "channel", chat.Channel(), "error", serr)
			a.replyTurnError(ctx, chat, serr)
			return
		}
		if steered {
			return
		}
	}
	a.runTurn(ctx, in, convID, text, source, files, refs, adm)
}

// intake answers a channel's mid-turn rule (ADR-0015 §7). A read that fails
// is queue: the isolation default, never a silent fold.
func (a *App) intake(ctx context.Context, channel string) enum.ChannelIntake {
	if a.contacts == nil {
		return enum.ChannelIntakeQueue
	}
	in, err := a.contacts.Intake(ctx, channel)
	if err != nil {
		a.log.Warn("could not read the channel's intake rule; queueing", "channel", channel, "error", err)
		return enum.ChannelIntakeQueue
	}
	return in
}

// contactRuntime resolves the admitted chat's serving model to a runtime
// the catalog still offers (ADR-0015 §5): the contact's model in a direct
// chat, the group's in a group — Admission.ServingModel already applied
// both rules and the policy's runtime list. A model the catalog does not
// offer warns and falls back to the Chat channels default; an unset
// model is silently the default.
func (a *App) contactRuntime(ctx context.Context, adm aggregate.Admission) Runtime {
	m := adm.ServingModel()
	if m.IsZero() {
		return Runtime{}
	}
	choices, err := a.catalog.Choices(ctx)
	if err != nil {
		if a.log != nil {
			a.log.Warn("could not list runtimes for a contact's serving model; using the Chat channels model", "error", err)
		}
		return Runtime{}
	}
	for _, c := range choices {
		switch m.Kind() {
		case enum.RuntimeAgent:
			if c.Runtime.Kind == enum.RuntimeAgent && c.Runtime.AgentID == m.Agent {
				return Runtime{Kind: enum.RuntimeAgent, AgentID: m.Agent}
			}
		case enum.RuntimeHarness:
			if c.Runtime.Kind == enum.RuntimeHarness && c.Runtime.ProviderID == m.Provider && c.Runtime.ModelID == m.Model {
				return Runtime{Kind: enum.RuntimeHarness, ProviderID: m.Provider, ModelID: m.Model}
			}
		}
	}
	if a.log != nil {
		a.log.Warn("a contact's serving model is not in the catalog; using the Chat channels model",
			"agent", m.Agent, "provider", m.Provider, "model", m.Model)
	}
	return Runtime{}
}

// runTurn opens (or continues) the chat's room and runs one turn there,
// then routes the final reply. adm is the sender's admission: its access
// is the admission-time grant snapshot that scopes outbound file
// delivery, and its serving model (ADR-0015 §5) picks a fresh room's
// runtime — the turn itself re-resolves the asserted identities when it
// executes.
func (a *App) runTurn(ctx context.Context, in dservice.InboundMessage, convID, body string, source valueobject.ChatSource, files []valueobject.Attachment, refs []valueobject.Reference, adm aggregate.Admission) {
	chat := in.Chat
	fresh := convID == ""
	// workspace is the chat's own folder this turn binds, "" when the room
	// keeps the workspace it has.
	workspace := ""
	rt := a.takeNext(convID)
	if fresh {
		if pick := a.takeNext("chat:" + chat.Key()); !pick.empty() {
			rt = pick
		}
		conv, err := aggregate.NewConversation("")
		if err != nil {
			a.reply(ctx, chat, "Could not open a thread: "+err.Error())
			return
		}
		convID = conv.ID()
		if rt.empty() {
			// The admitted contact's or group's serving model opens
			// the room before the Chat channels default; a model the
			// catalog no longer offers falls back to that default.
			rt = a.contactRuntime(ctx, adm)
		}
		if rt.empty() {
			if rt, err = a.catalog.Default(ctx); err != nil || rt.empty() {
				a.reply(ctx, chat, "No model or agent is set up yet. Add a provider or an agent in NusaShell first.")
				return
			}
		}
		// The chat's own folder is made before its room exists, so a room
		// that could not get one is never opened on another folder.
		if workspace, err = a.prepareChatWorkspace(chat); err != nil {
			a.log.Warn("could not prepare a chat's workspace", "channel", chat.Channel(), "chat", chat.ChatID(), "error", err)
			a.reply(ctx, chat, "Could not prepare this chat's workspace: "+err.Error())
			return
		}
		if err := a.link(ctx, in, convID); err != nil {
			a.reply(ctx, chat, "Could not link this chat: "+err.Error())
			return
		}
	}
	routing := valueobject.DefaultRouting()
	if !fresh {
		info, err := a.rooms.Info(ctx, convID)
		if err == nil && info.Routing != nil {
			routing = *info.Routing
		}
		// A room nobody has bound yet adopts its chat's own folder: an owner
		// rebind, the resident room and its watch room, and an earlier chat
		// folder are all bindings this path never touches — once bound, a
		// room keeps its folder for good.
		if err == nil && info.Workspace == "" && info.ProjectID == "" && !info.Role().OwnWorkspace() {
			if workspace, err = a.prepareChatWorkspace(chat); err != nil {
				a.log.Warn("could not prepare a chat's workspace", "channel", chat.Channel(), "chat", chat.ChatID(), "error", err)
				a.reply(ctx, chat, "Could not prepare this chat's workspace: "+err.Error())
				return
			}
		}
		// A room nobody has bound yet (the resident room before the owner
		// picked its model) runs on the chat default, as a new room would.
		if err == nil && rt.empty() && info.Unrouted() {
			if rt, err = a.catalog.Default(ctx); err != nil || rt.empty() {
				a.reply(ctx, chat, "No model or agent is set up yet. Add a provider or an agent in NusaShell first.")
				return
			}
		}
	}
	ch, ok := a.Channel(chat.Channel())
	if !ok {
		return
	}
	stopTyping := ch.Typing(ctx, chat)
	// The turn's questions reach the chat it came from when the room
	// notifies; one answered elsewhere retires its poll.
	observe := func(ev event.TurnEvent) {
		switch ev.Kind() {
		case enum.TurnEventApproval:
			if routing.NotifyApprovals {
				a.askApproval(ctx, chat, in.SenderID, convID, ev.Approval())
			}
		case enum.TurnEventElicitation:
			if routing.NotifyApprovals {
				a.askElicitation(ctx, chat, in.SenderID, convID, ev.Elicitation())
			}
		case enum.TurnEventApprovalResolved:
			id := ev.Approval().ID()
			a.dropPolls(func(w *pollWaiter) bool { return w.approval == id })
		case enum.TurnEventElicitationResolved:
			id := ev.Elicitation().ID()
			a.dropPolls(func(w *pollWaiter) bool { return w.elicitation == id })
		}
	}
	opts := appjob.SendOptions{Agent: rt.AgentID, Effort: rt.Effort, References: refs, Chat: &source, Workspace: workspace,
		LabelBase: channelLabelBase(in, adm),
		Origin:    valueobject.TurnOrigin{Kind: enum.TurnOriginChannel, Name: chat.Channel()}}
	a.mu.Lock()
	a.origins[convID] = chat
	a.mu.Unlock()
	_, result, err := a.runner.Run(ctx, convID, rt.ProviderID, rt.ModelID, body, files, opts, observe)
	a.mu.Lock()
	if a.origins[convID] == chat {
		delete(a.origins, convID)
	}
	a.mu.Unlock()
	a.dropPolls(func(w *pollWaiter) bool { return w.convID == convID })
	stopTyping()
	// What the turn said mid-answer goes out before any reply or error
	// text; a queued acceptance has not run, so the room's progress state
	// belongs to the turn still running.
	said := ""
	if !result.Queued {
		said = a.finishProgress(convID)
	}
	if err != nil {
		a.replyTurnError(ctx, chat, err)
		return
	}
	// A queued acceptance has not run a turn: the room's final reply is
	// still the previous turn's, so there is nothing new to deliver. The
	// turn that drains the queue delivers its own reply when it finishes.
	if result.Queued {
		return
	}
	if fresh {
		title := chatTitle(in)
		_, _ = a.rooms.Annotate(ctx, convID, appconversation.Annotation{Title: &title})
	}
	// The reply is the turn's own exact answer — captured on the job's
	// result, never a later room tail. Outbound delivery re-resolves the
	// sender's admission and takes the narrower of the snapshots: a
	// contact restricted while the turn ran loses file delivery, and one
	// whose admission no longer resolves gets text only.
	if answer := result.ChannelReply; answer != nil && answer.ReplyID != "" {
		if answer.Declined {
			// The guard refused this reply (ADR-0015 §4): the contact
			// gets the decline, never the reply or its files.
			a.reply(ctx, chat, "Sorry, I can't share that.")
		} else if link, err := a.links.Find(ctx, chat); err == nil && link.ConversationID() == convID {
			current := a.admission(ctx, dservice.AdmitQuery{Channel: chat.Channel(), Sender: in.Sender, ChatID: chat.ChatID(), Group: in.Group, SenderName: in.SenderName})
			out := valueobject.AccessRules{}
			if current.Admit {
				// A room that works in its chat's own folder needs @room
				// resolved on both snapshots before grants can be compared:
				// the turn's answer already carries the resolved rules.
				roomDir := ""
				if root := a.chatWorkspaceRoot(); root != nil {
					rootDir, _ := root()
					if info, ierr := a.rooms.Info(ctx, convID); ierr == nil && valueobject.IsChatWorkspace(rootDir, info.Workspace) {
						roomDir = info.Workspace
					}
				}
				out = adm.Access.ForRoom(roomDir).Intersect(answer.Access).Intersect(current.Access.ForRoom(roomDir))
			}
			a.deliverAnswer(dservice.WithContactAccess(ctx, out), convID, chat, answer.Routing, answer.ReplyID, answer.ReplyText, answer.ReplyMedia, said)
		}
	}
	a.syncMenus(ctx, convID)
}

// hookRefusedText is all a chat hears about a message a hook refused.
const hookRefusedText = "That message could not be handled."

// Refused tells the chat a steered message came from that a hook refused it
// (ADR-0023 §6): the turn that took it goes on and answers something else, so
// no turn error reaches this chat. It returns at once.
func (a *App) Refused(source valueobject.ChatSource) {
	if source.Actor == nil {
		return
	}
	chat, err := valueobject.NewChatRef(source.Channel, source.Actor.ChatID, source.Actor.Thread)
	if err != nil {
		return
	}
	a.wg.Go(func() { a.reply(a.ctx, chat, hookRefusedText) })
}

// replyTurnError is the chat's answer to a turn that failed: a stop reads
// as a stop, anything else names the failure. A sender no longer admitted
// when their turn came up gets nothing, as if they had written just now.
func (a *App) replyTurnError(ctx context.Context, chat valueobject.ChatRef, err error) {
	ae := apperror.As(err)
	if ae.Code() == appcontact.CodeSenderRefused {
		return
	}
	// A hook refused the message (ADR-0023 §6): a contact is told only that
	// it could not be handled. The reason and the hook's output stay with
	// the owner — Settings → Hooks and the room's own record.
	if ae.Code() == appjob.CodeHookBlocked {
		a.reply(ctx, chat, hookRefusedText)
		return
	}
	if ae.StatusCode() == 408 && !ae.IsUpstream() {
		a.reply(ctx, chat, "Stopped.")
		return
	}
	// Nobody in the chat can do anything about which models were asked, and
	// a group need not know them: the room keeps the whole account.
	if ae.Code() == appcombo.CodeExhausted || ae.Code() == appcombo.CodeUnavailable {
		a.reply(ctx, chat, comboSilentText)
		return
	}
	a.reply(ctx, chat, "That did not go through: "+ae.Error())
}

// comboSilentText is what a chat hears when no model of a combo answered.
const comboSilentText = "None of the models could answer just now. Please try again in a few minutes."

// deliverAnswer sends one exact reply — the one a queued turn produced —
// through the room's routing, under the access scope the caller resolved.
// A chat that already holds this reply is skipped: receipts outlive the
// turn, so a retried finish of the same answer never sends it twice. said
// is the last progress text the origin chat already received; when it is
// the reply verbatim, the origin is left out and mirrors still get it.
func (a *App) deliverAnswer(ctx context.Context, convID string, origin valueobject.ChatRef, routing valueobject.Routing, replyID, text string, media []valueobject.Attachment, said string) {
	chats := a.replyChats(ctx, convID, origin, routing)
	seen := said != "" && len(media) == 0 && strings.TrimSpace(text) == said &&
		len(a.prepare(ctx, convID, strings.TrimSpace(text), nil).files) == 0
	var fresh []valueobject.ChatRef
	for _, chat := range chats {
		if seen && chat.Key() == origin.Key() {
			continue
		}
		if !a.replySent(chat, convID, replyID) {
			fresh = append(fresh, chat)
		}
	}
	if len(fresh) == 0 {
		return
	}
	if err := a.sendAnswer(ctx, convID, replyID, text, media, fresh); err != nil {
		a.log.Warn("could not deliver a channel reply", "conversation", convID, "error", err)
	}
}

// link points the chat at a room.
func (a *App) link(ctx context.Context, in dservice.InboundMessage, convID string) error {
	display := strings.TrimSpace(in.ChatName)
	if display == "" {
		display = strings.TrimSpace(in.SenderName)
	}
	l, err := aggregate.NewChannelLink(in.Chat, convID, display, in.Group, time.Now())
	if err != nil {
		return err
	}
	return a.links.Save(ctx, l)
}

// deliver sends the room's final reply where its routing says: back to the
// origin chat, and to the room's other chats when mirroring. origin may be
// the zero value for a turn that came from the web.
func (a *App) deliver(ctx context.Context, convID string, origin valueobject.ChatRef, routing valueobject.Routing) {
	if chats := a.replyChats(ctx, convID, origin, routing); len(chats) > 0 {
		_ = a.sendFinal(ctx, convID, chats)
	}
}

// replyChats is the chat set a finished reply goes to: the origin when the
// room answers it, every other linked chat when the room mirrors.
func (a *App) replyChats(ctx context.Context, convID string, origin valueobject.ChatRef, routing valueobject.Routing) []valueobject.ChatRef {
	var chats []valueobject.ChatRef
	if origin.Channel() != "" && routing.ReplyToOrigin {
		chats = append(chats, origin)
	}
	if routing.MirrorFinal {
		if links, err := a.links.ListByConversation(ctx, convID); err == nil {
			for _, l := range links {
				if l.Chat().Key() != origin.Key() {
					chats = append(chats, l.Chat())
				}
			}
		}
	}
	return chats
}

// sendFinal sends the room's final reply to chats and notes the trip on
// the reply: the files that went with it, kept as uploads so the web shows
// them, and the ids receipts will name. It fails when the room has no
// reply, or when every chat failed.
func (a *App) sendFinal(ctx context.Context, convID string, chats []valueobject.ChatRef) error {
	msg, ok := a.finalReply(ctx, convID)
	if !ok {
		return apperror.New(409, "the thread has no reply to send", nil)
	}
	return a.sendAnswer(ctx, convID, msg.ID(), msg.Closing(), msg.Media(), chats)
}

// sendAnswer sends one known reply — id, text, media — to chats and notes
// the trip on it: the files that went with it, kept as uploads so the web
// shows them, and the ids receipts will name. It fails when every chat
// failed.
func (a *App) sendAnswer(ctx context.Context, convID, replyID, text string, media []valueobject.Attachment, chats []valueobject.ChatRef) error {
	text = strings.TrimSpace(valueobject.SpokenReply(text))
	out := a.prepare(ctx, convID, text, media)
	if text == "" && len(out.files) == 0 {
		return nil
	}
	sent := map[string]dservice.ChannelFile{}
	var errs []error
	var failures []valueobject.DeliveryFailure
	for _, chat := range chats {
		ids, files, err := a.sendReply(ctx, chat, out)
		if err != nil {
			a.log.Warn("could not reply on channel", "channel", chat.Channel(), "error", err)
			errs = append(errs, err)
			failures = append(failures, valueobject.DeliveryFailure{Channel: chat.Channel(), Chat: chat.ChatID(), Reason: deliveryReason(err)})
		}
		a.rememberSent(chat, ids, convID, replyID)
		for _, f := range files {
			sent[f.Name] = f
		}
	}
	for _, f := range failures {
		if err := a.rooms.RecordDeliveryFailure(ctx, convID, replyID, f); err != nil {
			a.log.Warn("could not note a refused reply", "conversation", convID, "channel", f.Channel, "error", err)
		}
	}
	var atts []valueobject.Attachment
	for _, f := range out.files { // in the reply's order
		if _, ok := sent[f.Name]; !ok {
			continue
		}
		_, att, err := a.uploads.Save(ctx, f.Name, f.MediaType, f.Data)
		if err != nil {
			a.log.Warn("could not keep a file a reply sent", "file", f.Name, "error", err)
			continue
		}
		atts = append(atts, att)
	}
	if len(atts) > 0 {
		if err := a.rooms.RecordDelivery(ctx, convID, replyID, atts, valueobject.ReceiptNone); err != nil {
			a.log.Warn("could not note the files a reply sent", "conversation", convID, "error", err)
		}
	}
	if len(errs) == len(chats) && len(errs) > 0 {
		return errs[0]
	}
	return nil
}

// ForgetRoom unlinks every chat of a deleted room, so their next message
// opens a new thread instead of reviving the old id.
func (a *App) ForgetRoom(convID string) {
	if err := a.links.DeleteByConversation(context.Background(), convID); err != nil {
		a.log.Warn("could not unlink a deleted room's chats", "conversation", convID, "error", err)
	}
	a.mu.Lock()
	delete(a.next, convID)
	a.mu.Unlock()
}

// LinkView is a chat linked to a room, for the web.
type LinkView struct {
	Channel string    `json:"channel"`
	ChatID  string    `json:"chatId"`
	Thread  string    `json:"thread,omitempty"`
	Key     string    `json:"key"`
	Display string    `json:"display"`
	Group   bool      `json:"group"`
	Since   time.Time `json:"since"`
}

// Links lists the chats linked to a room.
func (a *App) Links(ctx context.Context, convID string) ([]LinkView, error) {
	links, err := a.links.ListByConversation(ctx, convID)
	if err != nil {
		return nil, err
	}
	return linkViews(links), nil
}

func linkViews(links []aggregate.ChannelLink) []LinkView {
	out := []LinkView{}
	for _, l := range links {
		c := l.Chat()
		out = append(out, LinkView{Channel: c.Channel(), ChatID: c.ChatID(), Thread: c.Thread(), Key: c.Key(),
			Display: l.Display(), Group: l.IsGroup(), Since: l.CreatedAt()})
	}
	return out
}

// Send writes text (Markdown) to a chat.
func (a *App) Send(ctx context.Context, chat valueobject.ChatRef, text string) error {
	ch, ok := a.Channel(chat.Channel())
	if !ok {
		return apperror.New(400, "channel "+chat.Channel()+" is not available", nil)
	}
	_, err := ch.Send(ctx, chat, text)
	return err
}

// SendFinal writes a room's final reply to a chat that need not be linked
// to the room — an automation's result chat.
func (a *App) SendFinal(ctx context.Context, convID string, chat valueobject.ChatRef) error {
	if _, ok := a.Channel(chat.Channel()); !ok {
		return apperror.New(400, "channel "+chat.Channel()+" is not available", nil)
	}
	return a.sendFinal(ctx, convID, []valueobject.ChatRef{chat})
}

// Unlink removes one chat's link to a room by the chat's key.
func (a *App) Unlink(ctx context.Context, convID, key string) error {
	links, err := a.links.ListByConversation(ctx, convID)
	if err != nil {
		return err
	}
	for _, l := range links {
		if l.Chat().Key() == key {
			return a.links.Delete(ctx, l.Chat())
		}
	}
	return apperror.NewNotFoundError("chat link "+key, nil)
}

// TurnFinished delivers a finished turn's reply where it belongs: a turn
// whose fact carries a channel gets that exact reply back to the origin
// chat — whoever asked for the turn, a socket retry of a failed channel
// request included — while a send turn without one mirrors the room's
// final reply to its linked chats when the room mirrors. Edit, resume,
// and other regeneration kinds are not new answers and do not mirror.
func (a *App) TurnFinished(convID, kind string, origin valueobject.TurnOrigin, external bool, err error, fact valueobject.TurnFact) {
	if external {
		return
	}
	// Progress the finished turn said mid-answer goes out before its
	// reply; said is the last text the origin chat already has.
	said := a.finishProgress(convID)
	ctx := context.Background()
	if origin.Kind == enum.TurnOriginChannel || fact.Channel != nil {
		if fact.Channel == nil || fact.FactsLost {
			return
		}
		result := fact.Channel
		src := result.Source
		if src.Actor == nil {
			return
		}
		chat, cerr := valueobject.NewChatRef(src.Channel, src.Actor.ChatID, src.Actor.Thread)
		if cerr != nil {
			return
		}
		link, lerr := a.links.Find(ctx, chat)
		if lerr != nil || link.ConversationID() != convID {
			return
		}
		if err != nil {
			a.replyTurnError(ctx, chat, err)
			return
		}
		if result.ReplyID == "" {
			return
		}
		if result.Declined {
			a.reply(ctx, chat, "Sorry, I can't share that.")
			return
		}
		// Outbound delivery re-resolves the sender's admission and takes
		// the narrower of the turn's snapshot and the current one — a
		// contact restricted while the turn ran loses what it may not
		// have, and one whose admission no longer resolves gets text only.
		current := a.admission(ctx, dservice.AdmitQuery{Channel: src.Channel, Sender: src.Actor.Identities, ChatID: src.Actor.ChatID, Group: src.Actor.Group, SenderName: src.Sender})
		access := valueobject.AccessRules{}
		if current.Admit {
			access = result.Access.Intersect(current.Access)
		}
		a.deliverAnswer(dservice.WithContactAccess(ctx, access), convID, chat, result.Routing, result.ReplyID, result.ReplyText, result.ReplyMedia, said)
		a.syncMenus(ctx, convID)
		return
	}
	a.syncMenus(ctx, convID)
	if kind != "send" || err != nil {
		return
	}
	// A completion turn answers a record the room already showed as a
	// system message — mirroring it reports background work in the place
	// the owner talks, uninvited. Automation is not filtered here: it is
	// work the owner scheduled, and its results belong where he pointed
	// them; if that ever gets noisy, the decision lives in automation,
	// not in a turn-origin filter.
	// An event turn is the resident assistant's: it delivers its own report
	// to its chats, with its own retry, and keeps a quiet heartbeat silent.
	// An agent's own run ends as a follow, which the send check above
	// already leaves out.
	if origin.Kind.Machine() {
		return
	}
	info, ierr := a.rooms.Info(ctx, convID)
	if ierr != nil || info.Routing == nil || !info.Routing.MirrorFinal {
		return
	}
	a.deliver(ctx, convID, valueobject.ChatRef{}, *info.Routing)
}

// finalReply is the room's last assistant message with text, when the
// room's history ends on one.
func (a *App) finalReply(ctx context.Context, convID string) (entity.Message, bool) {
	msgs, err := a.rooms.History(ctx, convID, -40, 0)
	if err != nil {
		return entity.Message{}, false
	}
	for _, m := range slices.Backward(msgs) {
		if m.Role() == enum.RoleUser && m.UserType().OwnerSide() {
			return entity.Message{}, false
		}
		if m.Role() == enum.RoleAssistant && (strings.TrimSpace(m.Closing()) != "" || len(m.Media()) > 0) {
			return m, true
		}
	}
	return entity.Message{}, false
}

func (a *App) takeNext(convID string) Runtime {
	if convID == "" {
		return Runtime{}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	rt := a.next[convID]
	delete(a.next, convID)
	return rt
}

func approvalPing(r valueobject.ApprovalRequest) string {
	short := shortID(r.ID())
	what := r.Title()
	if what == "" {
		what = r.Action().String()
	}
	return fmt.Sprintf("🔐 The agent asks to run: %s\nReply /approve %s or /deny %s — or answer on the web.", what, short, short)
}

func shortID(id string) string {
	id = strings.TrimPrefix(id, "apr_")
	if len(id) > 6 {
		id = id[:6]
	}
	return strings.ToLower(id)
}

func chatTitle(in dservice.InboundMessage) string {
	name := strings.TrimSpace(sanitizeDisplayName(in.ChatName))
	if name == "" {
		name = strings.TrimSpace(sanitizeDisplayName(in.SenderName))
	}
	if name == "" {
		name = in.Chat.ChatID()
	}
	label := in.Chat.Channel()
	switch label {
	case "whatsapp":
		label = "WhatsApp"
	case "telegram":
		label = "Telegram"
	}
	return label + " · " + name
}

// channelLabelBase names the room a channel opens: <channel>-<name>, so the
// animal pool stays for the owner's own threads. The name is the first of
// these a label can spell: the admitted contact's or group's own name, the
// chat's name, the sender's name, the sender's phone number, the chat id's
// local part. A name written only in emoji or a non-Latin script spells
// nothing, so the next one is tried. A group is never named for whoever wrote
// in it first.
func channelLabelBase(in dservice.InboundMessage, adm aggregate.Admission) string {
	names := []string{adm.Brief().Name, in.ChatName}
	if !in.Group {
		names = append(names, in.SenderName, senderPhone(in.Sender))
	}
	for _, name := range append(names, chatLocalPart(in.Chat.ChatID())) {
		if valueobject.RoleLabel(name) != "" {
			return valueobject.RoleLabel(in.Chat.Channel(), name)
		}
	}
	return valueobject.RoleLabel(in.Chat.Channel())
}

// senderPhone is the sender's phone number when the channel asserted one:
// the local part of a WhatsApp phone-number JID. A LID's digits are not a
// phone number and are never read as one.
func senderPhone(identities []valueobject.ContactIdentity) string {
	for _, id := range identities {
		if strings.HasSuffix(id.ExternalID, "@s.whatsapp.net") {
			if local := chatLocalPart(id.ExternalID); local != "" {
				return local
			}
		}
	}
	return ""
}

// chatLocalPart is the part of a chat or sender address before its "@" — a
// WhatsApp JID's number, or the id itself for a channel that has none.
func chatLocalPart(id string) string {
	local, _, _ := strings.Cut(strings.TrimPrefix(id, "+"), "@")
	return strings.TrimSpace(local)
}

// syncMenus puts the room's agent commands on the "/" menu of each chat
// linked to it, for chats that have their own menu.
func (a *App) syncMenus(ctx context.Context, convID string) {
	links, err := a.links.ListByConversation(ctx, convID)
	if err != nil || len(links) == 0 {
		return
	}
	cmds := a.rooms.AgentCommands(ctx, convID)
	for _, l := range links {
		a.syncMenu(ctx, l.Chat(), cmds)
	}
}

// syncMenu sets one chat's menu to cmds; none puts it back on the
// channel's default menu.
func (a *App) syncMenu(ctx context.Context, chat valueobject.ChatRef, cmds []dservice.AgentCommand) {
	ch, ok := a.Channel(chat.Channel())
	if !ok {
		return
	}
	if menu, ok := ch.(dservice.CommandMenu); ok {
		menu.SyncCommands(ctx, chat, cmds)
	}
}
