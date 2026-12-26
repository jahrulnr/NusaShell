// Directory projection: every person and group the owner could meet, from
// the records it holds and what the channels can list (ADR-0015 §1). It is a
// read model: visibility is not permission, so nothing here creates, enables,
// or merges a record. A person with no record is shown with the decision that
// would apply if they wrote right now — the channel's stranger rule — and a
// group with no record is Off.
package appcontact

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// DirectorySources is what the directory reads beside its own records: what
// each registered channel can list now, and which serving models the catalog
// still offers. Nil means nothing is wired — coverage then says nothing and
// the model check is skipped.
type DirectorySources interface {
	// Discover answers, per registered channel, what it can list live and the
	// chats the archive has seen.
	Discover(ctx context.Context) []ChannelDiscovery
	// ServingModels answers the models/agents the catalog offers now (to flag
	// a contact's or group's missing model).
	ServingModels(ctx context.Context) ([]valueobject.ServingModel, error)
}

// ChannelDiscovery is one registered channel's discovery answer.
type ChannelDiscovery struct {
	Channel   string
	Connected bool                      // the channel's Status() says connected
	Offered   bool                      // the channel implements DirectorySource
	Live      dservice.ChannelDirectory // zero when !Offered
	Seen      []drepo.ChatSummary       // the chat archive, private and group
}

// Directory is the unified contacts/groups read model.
type Directory struct {
	People   []DirectoryEntry  `json:"people"`
	Groups   []DirectoryEntry  `json:"groups"`
	Coverage []ChannelCoverage `json:"coverage"`
}

// ChannelCoverage says how honestly a channel's rows are complete.
type ChannelCoverage struct {
	Channel string `json:"channel"`
	// Connected is the channel's own status.
	Connected bool `json:"connected"`
	// People is "address_book" when the channel lists people live, else
	// "seen_only" — the archive and requests are all the owner gets.
	People string `json:"people"`
	// Groups is "joined" when the channel lists its groups live, else
	// "seen_only".
	Groups string `json:"groups"`
	// Error is the channel's own words when half of its list is unavailable.
	Error string `json:"error,omitempty"`
	// StrangerRule is what an unadded person's direct chat gets: refuse, ask,
	// or guest.
	StrangerRule string `json:"strangerRule"`
}

// DirectoryEntry is one person or group, recorded or only discovered.
type DirectoryEntry struct {
	Key           string                        `json:"key"`  // "contact:<id>" | "person:<channel>:<externalId>" | "group:<channel>:<chatId>"
	Kind          string                        `json:"kind"` // person | group
	Channels      []string                      `json:"channels"`
	Name          string                        `json:"name"`                 // best human name, "" when none is resolvable
	NameSource    string                        `json:"nameSource,omitempty"` // contact|address_book|push|chat|request
	ExternalID    string                        `json:"externalId,omitempty"` // person: primary address
	ChatID        string                        `json:"chatId,omitempty"`     // group
	Identities    []valueobject.ContactIdentity `json:"identities,omitempty"`
	Sources       []string                      `json:"sources"` // record|address_book|joined|archive|request
	LastSeenAt    *time.Time                    `json:"lastSeenAt,omitempty"`
	Status        string                        `json:"status"`
	StatusReason  string                        `json:"statusReason"`
	Recorded      bool                          `json:"recorded"`
	Enabled       bool                          `json:"enabled"`
	OffChannels   []string                      `json:"offChannels"` // the channels a recorded person is Off on
	Configured    bool                          `json:"configured"`  // true only for a record the owner saved
	ContactID     string                        `json:"contactId,omitempty"`
	Policy        string                        `json:"policy,omitempty"`
	Ceiling       string                        `json:"ceiling,omitempty"`
	MemberDefault string                        `json:"memberDefault,omitempty"`
	Participants  int                           `json:"participants,omitempty"`
	UpdatedAt     *time.Time                    `json:"updatedAt,omitempty"`
	Health        []string                      `json:"health"`
	Duplicates    []string                      `json:"duplicates,omitempty"`
	Request       *valueobject.ContactRequest   `json:"request,omitempty"`
}

// Health words. Status is the permission decision; these are separate facts
// about the entry's metadata, and the client draws them as badges (ADR-0015
// §1: a problem with the data is never mixed into the decision).
const (
	HealthUnnamed      = "unnamed"
	HealthLIDOnly      = "lid_only"
	HealthDuplicate    = "duplicate"
	HealthNotJoined    = "not_joined"
	HealthStale        = "stale"
	HealthModelMissing = "model_missing"
)

// Name sources, best first within each list.
const (
	nameContact     = "contact"
	nameAddressBook = "address_book"
	namePush        = "push"
	nameJoined      = "joined"
	nameChat        = "chat"
	nameRequest     = "request"
)

// UseDirectory sets what the directory reads beside its records; nil means
// the composition wired none, and coverage reports nothing.
func (a *App) UseDirectory(src DirectorySources) {
	a.mu.Lock()
	a.directory = src
	a.mu.Unlock()
}

// UseArchive sets the chat archive an unlink cleans up; nil means the
// composition wired none and unlinking only forgets the stored records.
func (a *App) UseArchive(index drepo.ChatIndex) {
	a.mu.Lock()
	a.archive = index
	a.mu.Unlock()
}

// entryBuilder accumulates one entry from several sources before the
// projection decides its name, status, and health.
type entryBuilder struct {
	key      string
	kind     string
	contact  *aggregate.Contact
	group    *aggregate.ContactGroup
	channels []string
	ids      []valueobject.ContactIdentity
	sources  []string
	name     string
	nameFrom string
	nameRank int
	seen     time.Time
	hasSeen  bool
	request  *valueobject.ContactRequest
	// participants and confirmed are live-list facts: a group's member count,
	// and whether a live list actually carried this entry.
	participants int
	confirmed    bool
	// duplicates are the keys of entries that may be the same person or
	// group; the owner merges, the directory only points.
	duplicates []string
}

const (
	rankContact     = iota // a person's record name
	rankAddressBook        // the address book's own name for a person
	rankPush               // the name a person gave themselves
	rankJoined             // a group's live name
	rankRecord             // a group's stored name
	rankChat               // a chat title the archive saw
	rankRequest            // the name a refused sender typed
)

func (b *entryBuilder) addSource(src string) {
	if !slices.Contains(b.sources, src) {
		b.sources = append(b.sources, src)
	}
}

func (b *entryBuilder) addChannel(ch string) {
	if ch != "" && !slices.Contains(b.channels, ch) {
		b.channels = append(b.channels, ch)
	}
}

// offerName keeps the best-ranked non-empty name seen so far.
func (b *entryBuilder) offerName(name, from string, rank int) {
	name = strings.TrimSpace(name)
	if name == "" || rank >= b.nameRank && b.name != "" {
		return
	}
	if b.name == "" || rank < b.nameRank {
		b.name, b.nameFrom, b.nameRank = name, from, rank
	}
}

func (b *entryBuilder) saw(t time.Time) {
	if t.IsZero() {
		return
	}
	if !b.hasSeen || t.After(b.seen) {
		b.seen, b.hasSeen = t, true
	}
}

func (b *entryBuilder) offerRequest(r valueobject.ContactRequest) {
	if b.request == nil || r.LastAt.After(b.request.LastAt) {
		req := r
		b.request = &req
	}
}

// Directory builds the unified projection: one read of every source, no
// per-entry query (ADR-0015 §1).
func (a *App) Directory(ctx context.Context) (Directory, error) {
	records, err := a.contacts.List(ctx)
	if err != nil {
		return Directory{}, err
	}
	groups, err := a.access.Groups(ctx)
	if err != nil {
		return Directory{}, err
	}
	requests, err := a.access.Requests(ctx)
	if err != nil {
		return Directory{}, err
	}
	a.mu.Lock()
	sources := a.directory
	a.mu.Unlock()
	var discoveries []ChannelDiscovery
	var serving []valueobject.ServingModel
	servingKnown := false
	if sources != nil {
		discoveries = sources.Discover(ctx)
		if m, err := sources.ServingModels(ctx); err == nil {
			serving, servingKnown = m, true
		}
	}
	rules := map[string]enum.UnknownSenderRule{}
	rule := func(channel string) enum.UnknownSenderRule {
		if r, ok := rules[channel]; ok {
			return r
		}
		r, err := a.access.UnknownRule(ctx, channel)
		if err != nil {
			r = enum.UnknownSenderRefuse
		}
		rules[channel] = r
		return r
	}

	people := map[string]*entryBuilder{}
	groupEntries := map[string]*entryBuilder{}
	byIdentity := map[string]*entryBuilder{}
	person := func(channel, externalID string) *entryBuilder {
		key := "person:" + channel + ":" + externalID
		if b, ok := people[key]; ok {
			return b
		}
		b := &entryBuilder{key: key, kind: "person"}
		b.addChannel(channel)
		b.ids = []valueobject.ContactIdentity{{Channel: channel, ExternalID: externalID}}
		people[key] = b
		byIdentity[channel+"\x00"+externalID] = b
		return b
	}
	group := func(channel, chatID string) *entryBuilder {
		key := "group:" + channel + ":" + chatID
		if b, ok := groupEntries[key]; ok {
			return b
		}
		b := &entryBuilder{key: key, kind: "group"}
		b.addChannel(channel)
		groupEntries[key] = b
		return b
	}

	// 1. Every record is one entry, whatever else the channels say about it.
	for _, c := range records {
		b := &entryBuilder{key: "contact:" + c.ID(), kind: "person", contact: c}
		b.addSource("record")
		b.offerName(c.Name(), nameContact, rankContact)
		for _, id := range c.Identities() {
			b.addChannel(id.Channel)
			b.ids = append(b.ids, id)
			byIdentity[id.Channel+"\x00"+id.ExternalID] = b
		}
		people[b.key] = b
	}
	for _, g := range groups {
		b := &entryBuilder{key: "group:" + g.Channel() + ":" + g.ChatID(), kind: "group", group: g}
		b.addSource("record")
		b.addChannel(g.Channel())
		groupEntries[b.key] = b
	}

	// 2. What each channel can list, and what the archive saw.
	var liveGroupsErr = map[string]bool{}
	var liveGroups = map[string]map[string]bool{}
	for _, d := range discoveries {
		for _, p := range d.Live.People {
			b := byIdentity[d.Channel+"\x00"+p.ExternalID]
			if b == nil {
				b = person(d.Channel, p.ExternalID)
			}
			b.addSource(nameAddressBook)
			b.confirmed = true
			b.offerName(p.Name, nameAddressBook, rankAddressBook)
			b.offerName(p.PushName, namePush, rankPush)
			// An alias names the same person twice: both rows are flagged as
			// duplicate candidates, never merged here.
			if p.Alias != "" {
				if other := byIdentity[d.Channel+"\x00"+p.Alias]; other != nil && other != b {
					if !slices.Contains(b.duplicates, other.key) {
						b.duplicates = append(b.duplicates, other.key)
					}
					if !slices.Contains(other.duplicates, b.key) {
						other.duplicates = append(other.duplicates, b.key)
					}
				}
			}
		}
		// A live group list exists only when the channel offered one and it
		// answered: a channel that cannot enumerate groups (Telegram) says
		// nothing about whether a group is joined.
		switch {
		case !d.Offered:
		case d.Live.GroupsError != "":
			liveGroupsErr[d.Channel] = true
		default:
			liveGroups[d.Channel] = map[string]bool{}
			for _, g := range d.Live.Groups {
				liveGroups[d.Channel][g.ChatID] = true
				b := group(d.Channel, g.ChatID)
				b.addSource("joined")
				b.confirmed = true
				b.offerName(g.Name, nameJoined, rankJoined)
				if g.Participants > 0 {
					b.participants = g.Participants
				}
			}
		}
		for _, s := range d.Seen {
			if s.Group {
				b := group(d.Channel, s.Chat)
				b.addSource("archive")
				b.saw(s.LastAt)
				b.offerName(s.ChatName, nameChat, rankChat)
				continue
			}
			b := byIdentity[d.Channel+"\x00"+s.Chat]
			if b == nil {
				b = person(d.Channel, s.Chat)
			}
			b.addSource("archive")
			b.saw(s.LastAt)
			b.offerName(s.ChatName, nameChat, rankChat)
		}
	}

	// 3. Requests: a person turned away in a direct chat, and in a group both
	// the sender and the group they wrote in.
	for _, r := range requests {
		b := byIdentity[r.Channel+"\x00"+r.ExternalID]
		if b == nil {
			b = person(r.Channel, r.ExternalID)
		}
		b.addSource(nameRequest)
		b.saw(r.LastAt)
		b.offerName(r.Name, nameRequest, rankRequest)
		b.offerRequest(r)
		if r.Group && r.ChatID != "" {
			g := group(r.Channel, r.ChatID)
			g.addSource(nameRequest)
			g.saw(r.LastAt)
			g.offerName(r.ChatName, nameRequest, rankRequest)
			g.offerRequest(r)
		}
	}

	// 4. Two records that share a normalized name are duplicate candidates;
	// the owner merges, the directory only points.
	byName := map[string][]*entryBuilder{}
	for _, b := range people {
		if b.contact == nil {
			continue
		}
		name := normalizeName(b.contact.Name())
		byName[name] = append(byName[name], b)
	}
	for _, list := range byName {
		if len(list) < 2 {
			continue
		}
		for _, b := range list {
			for _, other := range list {
				if other != b && !slices.Contains(b.duplicates, other.key) {
					b.duplicates = append(b.duplicates, other.key)
				}
			}
		}
	}

	out := Directory{People: []DirectoryEntry{}, Groups: []DirectoryEntry{}, Coverage: []ChannelCoverage{}}
	for _, b := range people {
		out.People = append(out.People, personEntry(b, rule, discoveries, serving, servingKnown))
	}
	for _, b := range groupEntries {
		joined := liveGroups[b.Channel()]
		out.Groups = append(out.Groups, groupEntry(b, joined, liveGroupsErr[b.Channel()], serving, servingKnown))
	}
	sortEntries(out.People)
	sortEntries(out.Groups)
	for _, d := range discoveries {
		out.Coverage = append(out.Coverage, coverageOf(d, rule))
	}
	slices.SortFunc(out.Coverage, func(x, y ChannelCoverage) int { return strings.Compare(x.Channel, y.Channel) })
	return out, nil
}

// personEntry finishes one person row.
func personEntry(b *entryBuilder, rule func(string) enum.UnknownSenderRule, discoveries []ChannelDiscovery, serving []valueobject.ServingModel, servingKnown bool) DirectoryEntry {
	slices.Sort(b.channels)
	slices.SortFunc(b.ids, func(x, y valueobject.ContactIdentity) int {
		if c := strings.Compare(x.Channel, y.Channel); c != 0 {
			return c
		}
		return strings.Compare(x.ExternalID, y.ExternalID)
	})
	e := DirectoryEntry{
		Key: b.key, Kind: "person", Channels: b.channels, Name: b.name, NameSource: b.nameFrom,
		Identities: b.ids, Sources: b.sources, Recorded: b.contact != nil, OffChannels: []string{}, Health: []string{},
	}
	if len(b.ids) > 0 {
		e.ExternalID = b.ids[0].ExternalID
	}
	if b.hasSeen {
		at := b.seen
		e.LastSeenAt = &at
	}
	if b.request != nil {
		e.Request = b.request
	}
	if c := b.contact; c != nil {
		e.ContactID, e.Policy, e.Enabled, e.Configured = c.ID(), c.Policy().String(), c.Enabled(), c.Configured()
		at := c.UpdatedAt()
		e.UpdatedAt = &at
		e.OffChannels = c.OffChannels()
		// Blocked wins over Off, as it does at admission. A person Off on
		// only some of their channels keeps their policy's word.
		if c.Policy() != valueobject.ContactPolicyBlocked && !c.AnswersAnywhere() {
			e.Status, e.StatusReason = "off", "disabled"
		} else {
			e.Status, e.StatusReason = personStatus(c.Policy()), "contact"
		}
	} else {
		e.Status, e.StatusReason = "off", "stranger_rule"
		if rule(b.Channel()) == enum.UnknownSenderGuest {
			e.Status = "guest"
		}
	}
	channel := b.Channel()
	if b.contact != nil && len(b.ids) > 0 {
		// The record's first identity names the channel its policy speaks for.
		channel = b.ids[0].Channel
	}
	e.Health = healthOf(b, channel, discoveries)
	if b.contact != nil && servingKnown && missingModel(b.contact.Model(), serving) {
		e.Health = append(e.Health, HealthModelMissing)
	}
	if e.Health == nil {
		e.Health = []string{}
	}
	sortHealth(e.Health)
	slices.Sort(b.duplicates)
	if len(b.duplicates) > 0 {
		e.Duplicates = b.duplicates
	}
	return e
}

// groupEntry finishes one group row.
func groupEntry(b *entryBuilder, live map[string]bool, liveErr bool, serving []valueobject.ServingModel, servingKnown bool) DirectoryEntry {
	slices.Sort(b.channels)
	// A group's live name outranks its record; the record is the fallback
	// when the channel cannot list it.
	if b.group != nil {
		b.offerName(b.group.Name(), "record", rankRecord)
	}
	e := DirectoryEntry{
		Key: b.key, Kind: "group", Channels: b.channels, Name: b.name, NameSource: b.nameFrom,
		ChatID: b.groupChatID(), Sources: b.sources, Recorded: b.group != nil, OffChannels: []string{}, Health: []string{},
		Participants: b.participants,
	}
	if b.hasSeen {
		at := b.seen
		e.LastSeenAt = &at
	}
	if b.request != nil {
		e.Request = b.request
	}
	if g := b.group; g != nil {
		e.Ceiling, e.MemberDefault, e.Enabled, e.Configured = g.Ceiling().String(), string(g.MemberDefault()), g.Enabled(), g.Configured()
		at := g.UpdatedAt()
		e.UpdatedAt = &at
		if !g.Enabled() {
			e.Status, e.StatusReason = "off", "disabled"
		} else if g.MemberDefault() == enum.UnknownSenderGuest {
			e.Status, e.StatusReason = "guests_allowed", "contact"
		} else {
			e.Status, e.StatusReason = "contacts_only", "contact"
		}
	} else {
		e.Status, e.StatusReason = "off", "not_added"
	}
	if e.Name == "" {
		e.Health = append(e.Health, HealthUnnamed)
	}
	if b.group != nil {
		switch {
		case liveErr:
			e.Health = append(e.Health, HealthStale)
		case live != nil && !live[e.ChatID]:
			e.Health = append(e.Health, HealthNotJoined)
		}
		if servingKnown && missingModel(b.group.Model(), serving) {
			e.Health = append(e.Health, HealthModelMissing)
		}
	}
	if e.Health == nil {
		e.Health = []string{}
	}
	sortHealth(e.Health)
	return e
}

// Channel is the entry's primary channel: its record's first identity, else
// the first channel any source named.
func (b *entryBuilder) Channel() string {
	if len(b.channels) > 0 {
		return b.channels[0]
	}
	return ""
}

// groupChatID is the chat id from the entry key ("group:<channel>:<chatId>"),
// so a group discovered before its record existed still names itself.
func (b *entryBuilder) groupChatID() string {
	_, rest, ok := strings.Cut(b.key, ":")
	if !ok {
		return ""
	}
	_, chatID, _ := strings.Cut(rest, ":")
	return chatID
}

// healthOf answers the data facts about one person entry: an unnamed row, a
// WhatsApp LID with no name, duplicate candidates, and a channel whose live
// list is unavailable (stale) or which confirms it (not stale).
func healthOf(b *entryBuilder, channel string, discoveries []ChannelDiscovery) []string {
	var health []string
	if b.name == "" {
		health = append(health, HealthUnnamed)
	}
	if channel == "whatsapp" && b.name == "" && lidOnly(b.ids) {
		health = append(health, HealthLIDOnly)
	}
	if len(b.duplicates) > 0 {
		health = append(health, HealthDuplicate)
	}
	for _, d := range discoveries {
		if d.Channel != channel || d.Live.PeopleError == "" {
			continue
		}
		if !b.confirmed {
			health = append(health, HealthStale)
		}
	}
	return health
}

// lidOnly reports whether every identity is a WhatsApp LID: a person the
// channel knows only by an opaque address, with no name to resolve.
func lidOnly(ids []valueobject.ContactIdentity) bool {
	if len(ids) == 0 {
		return false
	}
	for _, id := range ids {
		if !strings.HasSuffix(id.ExternalID, "@lid") {
			return false
		}
	}
	return true
}

// missingModel reports whether a configured serving model is gone: present in
// the record, absent from what the catalog offers now.
func missingModel(m valueobject.ServingModel, serving []valueobject.ServingModel) bool {
	if m.IsZero() {
		return false
	}
	for _, s := range serving {
		if m.Agent != "" {
			if s.Agent == m.Agent {
				return false
			}
			continue
		}
		if s.Agent == "" && s.Provider == m.Provider && s.Model == m.Model {
			return false
		}
	}
	return true
}

// personStatus names a recorded contact's policy the way the sidebar's status
// words do: a built-in by its own name, anything else as custom.
func personStatus(p valueobject.PolicyID) string {
	switch p {
	case valueobject.ContactPolicyOwner, valueobject.ContactPolicyTrusted, valueobject.ContactPolicyGuest, valueobject.ContactPolicyBlocked:
		return p.String()
	default:
		return "custom"
	}
}

// coverageOf answers one channel's honesty row.
func coverageOf(d ChannelDiscovery, rule func(string) enum.UnknownSenderRule) ChannelCoverage {
	c := ChannelCoverage{Channel: d.Channel, Connected: d.Connected, People: "seen_only", Groups: "seen_only", StrangerRule: string(rule(d.Channel))}
	if d.Offered && d.Live.PeopleError == "" {
		c.People = "address_book"
	}
	if d.Offered && d.Live.GroupsError == "" {
		c.Groups = "joined"
	}
	var errs []string
	for _, e := range []string{d.Live.PeopleError, d.Live.GroupsError} {
		if e = strings.TrimSpace(e); e != "" && !slices.Contains(errs, e) {
			errs = append(errs, e)
		}
	}
	c.Error = strings.Join(errs, " · ")
	return c
}

// sortEntries orders one list deterministically: the owner first, then
// recorded before discovered, then newest activity, then name, then key.
func sortEntries(rows []DirectoryEntry) {
	sort.SliceStable(rows, func(i, j int) bool { return entryLess(rows[i], rows[j]) })
}

// entryLess is the directory's one order, shared by the sort and the cursor
// seek so a page boundary can never disagree with the list order: the owner
// first, then recorded before discovered, then newest LastSeenAt, then the
// lowercased name, then the key — a total order, so names that differ only
// in case still land on their keys. The owner is known by policy: their
// status reads off when they are Off, and they stay first.
func entryLess(a, b DirectoryEntry) bool {
	if (a.Policy == "owner") != (b.Policy == "owner") {
		return a.Policy == "owner"
	}
	if a.Recorded != b.Recorded {
		return a.Recorded
	}
	at, bt := time.Time{}, time.Time{}
	if a.LastSeenAt != nil {
		at = *a.LastSeenAt
	}
	if b.LastSeenAt != nil {
		bt = *b.LastSeenAt
	}
	if !at.Equal(bt) {
		return at.After(bt)
	}
	if an, bn := strings.ToLower(a.Name), strings.ToLower(b.Name); an != bn {
		return an < bn
	}
	return a.Key < b.Key
}

// normalizeName folds a name for the duplicate test, the same rule the
// suggestions use.
func normalizeName(name string) string {
	return strings.ToLower(strings.Join(strings.Fields(name), " "))
}

// sortHealth keeps the badges in one order wherever they are read.
func sortHealth(health []string) {
	order := map[string]int{HealthUnnamed: 0, HealthLIDOnly: 1, HealthDuplicate: 2, HealthNotJoined: 3, HealthStale: 4, HealthModelMissing: 5}
	slices.SortStableFunc(health, func(x, y string) int { return order[x] - order[y] })
}

// saveConflict is the answer to an edit made against a record that has moved
// since the owner opened it.
func saveConflict(what string) error {
	return apperror.NewCoded(apperror.StatusConflict, "save_conflict", "this "+what+" changed since you opened it", nil)
}

// ── paging ──────────────────────────────────────────────────────────────

// directoryPageSize is the default page; directoryPageMax caps one request —
// the client asks deeper only to keep its scroll after a mutation.
const (
	directoryPageSize = 50
	directoryPageMax  = 200
)

// DirectoryQuery asks for one page of one kind of the directory.
type DirectoryQuery struct {
	Kind   string // "person" | "group"
	Query  string // case-insensitive substring; "" matches everything
	Filter string // person: all|allowed|off|blocked|attention; group: all|answering|off|attention; "" = all
	Cursor string // opaque; "" is the first page
	Limit  int    // 0 → 50; 1..200; anything else is a 400
}

// DirectoryPage is one page of the directory in its stable order.
type DirectoryPage struct {
	Items []DirectoryEntry `json:"items"`
	// Owner is the owner's entry whatever the query, filter, or page, so the
	// people page can always show it; nil without an owner contact, and on the
	// group page.
	Owner    *DirectoryEntry   `json:"owner"`
	Next     string            `json:"next"`    // cursor for the page after this; "" when this is the last
	Matched  int               `json:"matched"` // entries of this kind matching query+filter
	Counts   DirectoryCounts   `json:"counts"`  // unfiltered totals per kind
	Coverage []ChannelCoverage `json:"coverage"`
}

// DirectoryCounts is the directory's size per kind, before any filter.
type DirectoryCounts struct {
	People int `json:"people"`
	Groups int `json:"groups"`
}

// DirectoryEntryView is one entry for its own page, with the entries it may
// duplicate resolved so the page can offer a merge.
type DirectoryEntryView struct {
	Entry      DirectoryEntry    `json:"entry"`
	Duplicates []DirectoryEntry  `json:"duplicates"`
	Coverage   []ChannelCoverage `json:"coverage"`
}

// DirectoryPage answers one filtered, searched page of one kind of the
// directory. The projection is rebuilt per request; the cursor is a keyset
// position in the page's own order, so rows that arrive between pages never
// shift what a page already showed.
func (a *App) DirectoryPage(ctx context.Context, q DirectoryQuery) (DirectoryPage, error) {
	limit := q.Limit
	if limit == 0 {
		limit = directoryPageSize
	}
	if limit < 1 || limit > directoryPageMax {
		return DirectoryPage{}, badQuery("limit must be between 1 and 200")
	}
	var keep func(DirectoryEntry) bool
	var err error
	switch q.Kind {
	case "person":
		keep, err = personDirectoryFilter(q.Filter)
	case "group":
		keep, err = groupDirectoryFilter(q.Filter)
	default:
		return DirectoryPage{}, badQuery("kind must be person or group")
	}
	if err != nil {
		return DirectoryPage{}, err
	}
	var after *DirectoryEntry
	if q.Cursor != "" {
		e, err := decodeDirectoryCursor(q.Cursor)
		if err != nil {
			return DirectoryPage{}, err
		}
		after = &e
	}
	dir, err := a.Directory(ctx)
	if err != nil {
		return DirectoryPage{}, err
	}
	src := dir.People
	if q.Kind == "group" {
		src = dir.Groups
	}
	needle := directoryNeedle(q.Query)
	matched := make([]DirectoryEntry, 0, len(src))
	for _, e := range src {
		if (keep != nil && !keep(e)) || (needle != nil && !needle(e)) {
			continue
		}
		matched = append(matched, e)
	}
	rest := matched
	if after != nil {
		pos := sort.Search(len(matched), func(i int) bool { return entryLess(*after, matched[i]) })
		rest = matched[pos:]
	}
	page := DirectoryPage{
		Items:    rest,
		Matched:  len(matched),
		Counts:   DirectoryCounts{People: len(dir.People), Groups: len(dir.Groups)},
		Coverage: dir.Coverage,
	}
	if len(rest) > limit {
		page.Items = rest[:limit]
		page.Next = encodeDirectoryCursor(rest[limit-1])
	}
	if page.Items == nil {
		page.Items = []DirectoryEntry{}
	}
	if q.Kind == "person" {
		for i := range dir.People {
			if dir.People[i].Policy == "owner" {
				o := dir.People[i]
				page.Owner = &o
				break
			}
		}
	}
	return page, nil
}

// DirectoryEntry answers one entry's own page: the entry itself, the
// duplicates the projection flagged resolved to entries that still exist,
// and the coverage rows the list pages carry.
func (a *App) DirectoryEntry(ctx context.Context, key string) (DirectoryEntryView, error) {
	dir, err := a.Directory(ctx)
	if err != nil {
		return DirectoryEntryView{}, err
	}
	byKey := make(map[string]DirectoryEntry, len(dir.People)+len(dir.Groups))
	var found *DirectoryEntry
	for i := range dir.People {
		e := dir.People[i]
		byKey[e.Key] = e
		if e.Key == key {
			found = &dir.People[i]
		}
	}
	for i := range dir.Groups {
		e := dir.Groups[i]
		byKey[e.Key] = e
		if found == nil && e.Key == key {
			found = &dir.Groups[i]
		}
	}
	if found == nil {
		return DirectoryEntryView{}, apperror.NewNotFoundError("directory entry", nil)
	}
	view := DirectoryEntryView{Entry: *found, Duplicates: []DirectoryEntry{}, Coverage: dir.Coverage}
	for _, dk := range found.Duplicates {
		if e, ok := byKey[dk]; ok {
			view.Duplicates = append(view.Duplicates, e)
		}
	}
	return view, nil
}

// badQuery is the 400 every malformed page request shares.
func badQuery(msg string) error {
	return apperror.NewCoded(apperror.StatusBadRequest, "invalid_query", msg, nil)
}

// personDirectoryFilter narrows people by the server Status: allowed is
// every policy status that answers (owner, trusted, guest, custom — a
// stranger the channel answers as a guest included), off its own word plus
// anyone Off on a channel they have an address on, blocked its own word,
// attention any entry carrying a health badge.
func personDirectoryFilter(f string) (func(DirectoryEntry) bool, error) {
	switch f {
	case "", "all":
		return nil, nil
	case "allowed":
		return func(e DirectoryEntry) bool {
			switch e.Status {
			case "owner", "trusted", "guest", "custom":
				return true
			}
			return false
		}, nil
	case "off":
		return func(e DirectoryEntry) bool {
			return e.Status == "off" || e.Recorded && e.Status != "blocked" &&
				slices.ContainsFunc(e.Identities, func(x valueobject.ContactIdentity) bool { return slices.Contains(e.OffChannels, x.Channel) })
		}, nil
	case "blocked":
		return func(e DirectoryEntry) bool { return e.Status == "blocked" }, nil
	case "attention":
		return func(e DirectoryEntry) bool { return len(e.Health) > 0 }, nil
	}
	return nil, badQuery("filter must be all, allowed, off, blocked, or attention for people")
}

// groupDirectoryFilter narrows groups the same way: answering is a group
// whose members can be answered, off covers disabled and never-added alike
// (the status word is the same), attention any health badge.
func groupDirectoryFilter(f string) (func(DirectoryEntry) bool, error) {
	switch f {
	case "", "all":
		return nil, nil
	case "answering":
		return func(e DirectoryEntry) bool { return e.Status == "contacts_only" || e.Status == "guests_allowed" }, nil
	case "off":
		return func(e DirectoryEntry) bool { return e.Status == "off" }, nil
	case "attention":
		return func(e DirectoryEntry) bool { return len(e.Health) > 0 }, nil
	}
	return nil, badQuery("filter must be all, answering, off, or attention for groups")
}

// directoryNeedle is the page's substring filter over what a person
// searches by: name, channels, every identity's external id, the primary
// external id, and the group chat id. A leading + is also tried bare, so a
// phone typed +62… finds 62…@s.whatsapp.net.
func directoryNeedle(q string) func(DirectoryEntry) bool {
	needle := strings.ToLower(strings.TrimSpace(q))
	if needle == "" {
		return nil
	}
	alt := ""
	if strings.HasPrefix(needle, "+") {
		alt = needle[1:]
	}
	return func(e DirectoryEntry) bool {
		fields := make([]string, 0, len(e.Channels)+len(e.Identities)+3)
		fields = append(fields, e.Name, e.ExternalID, e.ChatID)
		fields = append(fields, e.Channels...)
		for _, id := range e.Identities {
			fields = append(fields, id.ExternalID)
		}
		for _, f := range fields {
			lf := strings.ToLower(f)
			if strings.Contains(lf, needle) || (alt != "" && strings.Contains(lf, alt)) {
				return true
			}
		}
		return false
	}
}

// directoryCursor is the keyset position a page hands back: the sort fields
// of the page's last entry, so the next page seeks in the same order without
// re-reading what came before. It is opaque and untrusted — a malformed one
// is a 400, a well-formed stranger just lands somewhere in the order.
type directoryCursor struct {
	Owner    bool   `json:"o"`
	Recorded bool   `json:"r"`
	Seen     string `json:"t"`
	Name     string `json:"n"`
	Key      string `json:"k"`
}

func encodeDirectoryCursor(e DirectoryEntry) string {
	cur := directoryCursor{Owner: e.Policy == "owner", Recorded: e.Recorded, Name: e.Name, Key: e.Key}
	if e.LastSeenAt != nil {
		cur.Seen = e.LastSeenAt.UTC().Format(time.RFC3339Nano)
	}
	raw, _ := json.Marshal(cur)
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeDirectoryCursor(s string) (DirectoryEntry, error) {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return DirectoryEntry{}, badQuery("cursor is malformed")
	}
	var cur directoryCursor
	if err := json.Unmarshal(raw, &cur); err != nil || cur.Key == "" {
		return DirectoryEntry{}, badQuery("cursor is malformed")
	}
	e := DirectoryEntry{Key: cur.Key, Name: cur.Name, Recorded: cur.Recorded}
	if cur.Owner {
		e.Policy = "owner"
	}
	if cur.Seen != "" {
		t, err := time.Parse(time.RFC3339Nano, cur.Seen)
		if err != nil {
			return DirectoryEntry{}, badQuery("cursor is malformed")
		}
		e.LastSeenAt = &t
	}
	return e, nil
}
