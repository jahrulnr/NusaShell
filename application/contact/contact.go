// Package appcontact owns contacts, their identities, access policies and
// overrides, groups, the unknown-sender rule, and turning a channel's
// sender into an admission.
package appcontact

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// App is the contacts and admission use case.
type App struct {
	contacts drepo.Contact
	access   drepo.ContactAccess
	// directory is what the directory reads beside its own records; nil
	// means the composition wired none.
	directory DirectorySources
	// archive is the chat archive an unlink cleans up; nil means the
	// composition wired none and unlinking only forgets the stored records.
	archive drepo.ChatIndex
	// guardAssigned reports whether a guard model is assigned, read live
	// on every owner guard change for the audit row's guard_assigned flag;
	// nil records false.
	guardAssigned func() bool
	newAuditID    func() string
	now           func() time.Time
	log           *slog.Logger
	mu            sync.Mutex
}

// New wires the use case. Timestamps are whole UTC seconds — what storage
// keeps — so a view an owner echoes back is exactly the stored record, and an
// optimistic save compares equal to itself.
func New(contacts drepo.Contact, access drepo.ContactAccess, log *slog.Logger) *App {
	if log == nil {
		log = slog.Default()
	}
	return &App{contacts: contacts, access: access,
		newAuditID: func() string {
			id, err := valueobject.NewID("guard", "")
			if err != nil {
				return ""
			}
			return id.String()
		},
		now: func() time.Time { return time.Now().UTC().Truncate(time.Second) }, log: log}
}

// UseGuardAssigned wires the live guard-model check the audit rows read.
func (a *App) UseGuardAssigned(assigned func() bool) { a.guardAssigned = assigned }

// guardCheckpoints resolves the effective guard checkpoints for a policy
// under a contact override: the override's block replaces the policy's
// whole guard block when present, else the policy's stands.
func guardCheckpoints(p aggregate.AccessPolicy, override valueobject.AccessOverride) valueobject.GuardCheckpoints {
	return override.Apply(p.Rules()).Guard.GuardCheckpoints
}

// guardChange builds the audit row for an owner guard configuration
// change, or nil when the effective checkpoint set did not move. The
// ledger keeps real time — a.now is the contact record's whole-second
// clock, not the audit's — and the live guard-model read runs only when a
// row is actually written.
func (a *App) guardChange(scope enum.GuardScope, scopeID string, before, after valueobject.GuardCheckpoints) *valueobject.GuardRecord {
	if before == after {
		return nil
	}
	rec, ok := valueobject.NewGuardChange(a.newAuditID(), time.Now(), scope, scopeID, before, after, a.guardAssigned != nil && a.guardAssigned())
	if !ok {
		return nil
	}
	return &rec
}

// View is the contact projection.
type View struct {
	ID     string                   `json:"id"`
	Name   string                   `json:"name"`
	Notes  string                   `json:"notes"`
	Brief  string                   `json:"brief"`
	Model  valueobject.ServingModel `json:"model"`
	Policy string                   `json:"policy"`
	// Enabled is Off when false: the record keeps everything it configures
	// and the assistant stops answering the person.
	Enabled bool `json:"enabled"`
	// OffChannels are the channels an enabled contact is Off on.
	OffChannels    []string                      `json:"offChannels"`
	AccessOverride valueobject.AccessOverride    `json:"accessOverride"`
	Identities     []valueobject.ContactIdentity `json:"identities"`
	CreatedAt      time.Time                     `json:"createdAt"`
	UpdatedAt      time.Time                     `json:"updatedAt"`
}

// GroupView is a contact group projection. Guard and Enabled are pointers so
// a save request that omits them (nil) keeps the stored values instead of
// reading as "every checkpoint off" or "turned off"; projections always carry
// them.
type GroupView struct {
	Channel string                        `json:"channel"`
	ChatID  string                        `json:"chatId"`
	Name    string                        `json:"name"`
	Brief   string                        `json:"brief"`
	Model   valueobject.ServingModel      `json:"model"`
	Guard   *valueobject.GuardCheckpoints `json:"guard"`
	Ceiling string                        `json:"ceiling"`
	// Enabled is Off when false: the group keeps its configuration and no
	// message from it is answered. Nil on a save keeps an existing group's
	// state, and creates a new group on.
	Enabled       *bool     `json:"enabled"`
	MemberDefault string    `json:"memberDefault"`
	CreatedAt     time.Time `json:"createdAt"`
	UpdatedAt     time.Time `json:"updatedAt"`
	// ExpectUpdatedAt refuses the save when the stored group moved since the
	// owner opened it. Only an existing group compares it.
	ExpectUpdatedAt *time.Time `json:"expectUpdatedAt,omitempty"`
}

// CreateInput is a new contact as the owner submits it. Enabled nil is on: a
// new contact is enabled unless the owner creates it Off. OffChannels absent
// is none.
type CreateInput struct {
	Name           string                        `json:"name"`
	Notes          string                        `json:"notes"`
	Brief          string                        `json:"brief"`
	Model          valueobject.ServingModel      `json:"model"`
	Policy         string                        `json:"policy"`
	Enabled        *bool                         `json:"enabled"`
	OffChannels    []string                      `json:"offChannels"`
	AccessOverride valueobject.AccessOverride    `json:"accessOverride"`
	Identities     []valueobject.ContactIdentity `json:"identities"`
}

// UpdateInput patches a contact; a nil field leaves it unchanged. A present
// accessOverride replaces the whole override — {} clears it — and a present
// offChannels replaces the whole list.
type UpdateInput struct {
	Name           *string                        `json:"name"`
	Notes          *string                        `json:"notes"`
	Brief          *string                        `json:"brief"`
	Model          *valueobject.ServingModel      `json:"model"`
	Policy         *string                        `json:"policy"`
	Enabled        *bool                          `json:"enabled"`
	OffChannels    *[]string                      `json:"offChannels"`
	AccessOverride *valueobject.AccessOverride    `json:"accessOverride"`
	Identities     *[]valueobject.ContactIdentity `json:"identities"`
	// ExpectUpdatedAt refuses the save when the stored contact moved since
	// the owner opened it (409 save_conflict).
	ExpectUpdatedAt *time.Time `json:"expectUpdatedAt"`
}

// Suggestion is a possible duplicate-contact group; it never merges by itself.
type Suggestion struct {
	Contacts []View `json:"contacts"`
	Reason   string `json:"reason"`
}

// ResolveInput is the sender shape a channel asserts for one message.
type ResolveInput struct {
	Channel    string
	Sender     []valueobject.ContactIdentity
	ChatID     string
	ChatName   string
	Group      bool
	SenderName string
}

func view(c *aggregate.Contact) View {
	ids := c.Identities()
	if ids == nil {
		ids = []valueobject.ContactIdentity{}
	}
	return View{ID: c.ID(), Name: c.Name(), Notes: c.Notes(), Brief: c.Brief(), Model: c.Model(), Policy: c.Policy().String(), Enabled: c.Enabled(), OffChannels: c.OffChannels(), AccessOverride: c.AccessOverride(), Identities: ids, CreatedAt: c.CreatedAt(), UpdatedAt: c.UpdatedAt()}
}

func groupView(g *aggregate.ContactGroup) GroupView {
	guard, enabled := g.Guard(), g.Enabled()
	return GroupView{Channel: g.Channel(), ChatID: g.ChatID(), Name: g.Name(), Brief: g.Brief(), Model: g.Model(), Guard: &guard, Ceiling: string(g.Ceiling()), Enabled: &enabled, MemberDefault: string(g.MemberDefault()), CreatedAt: g.CreatedAt(), UpdatedAt: g.UpdatedAt()}
}

func bad(err error) error {
	if err == nil {
		return nil
	}
	return apperror.New(400, err.Error(), err)
}

func cleanIDs(ids []valueobject.ContactIdentity) ([]valueobject.ContactIdentity, error) {
	out := make([]valueobject.ContactIdentity, 0, len(ids))
	for _, x := range ids {
		v, err := valueobject.NewContactIdentity(x.Channel, x.ExternalID)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// ListQuery narrows and pages the contact records. Q is case-insensitive:
// every whitespace-separated word must appear in the contact's name or in
// one of its identities' external ids. An empty Q is no filter.
type ListQuery struct {
	Q      string
	Offset int
	Limit  int
}

// ListPage is one page of contact records, ordered by name
// (case-insensitive), then id. Total counts the records matching Q.
type ListPage struct {
	Items []View
	Total int
}

// List answers one page of contacts matching q, ordered by name
// (case-insensitive), then id. The match, order, and slice all run here
// over the repository's records.
func (a *App) List(ctx context.Context, q ListQuery) (ListPage, error) {
	cs, err := a.contacts.List(ctx)
	if err != nil {
		return ListPage{}, err
	}
	words := strings.Fields(strings.ToLower(q.Q))
	matched := make([]*aggregate.Contact, 0, len(cs))
	for _, c := range cs {
		if contactMatches(c, words) {
			matched = append(matched, c)
		}
	}
	slices.SortFunc(matched, func(x, y *aggregate.Contact) int {
		if d := strings.Compare(strings.ToLower(x.Name()), strings.ToLower(y.Name())); d != 0 {
			return d
		}
		return strings.Compare(x.ID(), y.ID())
	})
	page := ListPage{Items: []View{}, Total: len(matched)}
	start := min(max(q.Offset, 0), len(matched))
	end := len(matched)
	if q.Limit > 0 && q.Limit < end-start {
		end = start + q.Limit
	}
	for _, c := range matched[start:end] {
		page.Items = append(page.Items, view(c))
	}
	return page, nil
}

// contactMatches reports whether every word of the query appears in the
// contact's name or one of its identities' external ids.
func contactMatches(c *aggregate.Contact, words []string) bool {
	if len(words) == 0 {
		return true
	}
	name := strings.ToLower(c.Name())
	ids := make([]string, 0, len(c.Identities()))
	for _, id := range c.Identities() {
		ids = append(ids, strings.ToLower(id.ExternalID))
	}
	for _, w := range words {
		if !strings.Contains(name, w) && !slices.ContainsFunc(ids, func(id string) bool { return strings.Contains(id, w) }) {
			return false
		}
	}
	return true
}

// ContactName answers a contact's current name for readers that hold only
// its id — a guard change row's scope label. A missing record or a read
// failure answers ok=false; the failure is logged at debug.
func (a *App) ContactName(ctx context.Context, id string) (string, bool) {
	c, err := a.contacts.Get(ctx, id)
	if err != nil {
		if apperror.As(err).StatusCode() != apperror.StatusNotFound {
			a.log.Debug("could not read a contact name", "contact", id, "error", err)
		}
		return "", false
	}
	return c.Name(), true
}

// Get answers one contact.
func (a *App) Get(ctx context.Context, id string) (View, error) {
	c, err := a.contacts.Get(ctx, id)
	if err != nil {
		return View{}, err
	}
	return view(c), nil
}

func (a *App) dismiss(ctx context.Context, ids []valueobject.ContactIdentity) {
	for _, id := range ids {
		if err := a.access.DeleteRequests(ctx, id.Channel, id.ExternalID); err != nil {
			a.log.Warn("could not dismiss a contact request", "channel", id.Channel, "externalId", id.ExternalID, "error", err)
		}
	}
}

// Create adds a contact and dismisses requests for its identities.
func (a *App) Create(ctx context.Context, in CreateInput) (View, error) {
	ids, err := cleanIDs(in.Identities)
	if err != nil {
		return View{}, bad(err)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	p, err := a.policyID(ctx, in.Policy)
	if err != nil {
		return View{}, err
	}
	c, err := aggregate.NewContact("", in.Name, p, ids, a.now())
	if err != nil {
		return View{}, bad(err)
	}
	if err := c.SetAccess(p, in.AccessOverride, a.now()); err != nil {
		return View{}, bad(err)
	}
	if err := c.SetNotes(in.Notes, a.now()); err != nil {
		return View{}, bad(err)
	}
	if err := c.SetBrief(in.Brief, a.now()); err != nil {
		return View{}, bad(err)
	}
	if err := c.SetModel(in.Model, a.now()); err != nil {
		return View{}, bad(err)
	}
	if in.Enabled != nil && !*in.Enabled {
		c.SetEnabled(false, a.now())
	}
	if err := c.SetOffChannels(in.OffChannels, a.now()); err != nil {
		return View{}, bad(err)
	}
	// The owner's create is a save: the record counts as configured, so
	// unlinking its channel never forgets it (ADR-0015 §1).
	c.MarkConfigured(a.now())
	// An explicit override that moves the guard checkpoints is a
	// configuration change like any other; without one the contact
	// inherits its policy and nothing changed.
	var audit *valueobject.GuardRecord
	if pol, err := a.policy(ctx, p); err != nil {
		return View{}, err
	} else {
		audit = a.guardChange(enum.GuardScopeContact, c.ID(),
			pol.Rules().Guard.GuardCheckpoints,
			in.AccessOverride.Apply(pol.Rules()).Guard.GuardCheckpoints)
	}
	if err := a.contacts.Create(ctx, c, audit); err != nil {
		return View{}, err
	}
	a.dismiss(ctx, c.Identities())
	return view(c), nil
}

// Update patches one contact.
func (a *App) Update(ctx context.Context, id string, in UpdateInput) (View, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	c, err := a.contacts.Get(ctx, id)
	if err != nil {
		return View{}, err
	}
	// An edit made against a record that moved since it was opened is refused
	// whole: nothing of it lands (ADR-0015 §2).
	if in.ExpectUpdatedAt != nil && !in.ExpectUpdatedAt.Equal(c.UpdatedAt()) {
		return View{}, saveConflict("contact")
	}
	now := a.now()
	// Saving through the owner's edit marks the record configured: an
	// imported row the owner opened and saved is theirs to keep
	// (ADR-0015 §1). Identity linking in Resolve never marks.
	c.MarkConfigured(now)
	if in.Name != nil {
		if err := c.Rename(*in.Name, now); err != nil {
			return View{}, bad(err)
		}
	}
	if in.Notes != nil {
		if err := c.SetNotes(*in.Notes, now); err != nil {
			return View{}, bad(err)
		}
	}
	if in.Brief != nil {
		if err := c.SetBrief(*in.Brief, now); err != nil {
			return View{}, bad(err)
		}
	}
	if in.Model != nil {
		if err := c.SetModel(*in.Model, now); err != nil {
			return View{}, bad(err)
		}
	}
	if in.Enabled != nil {
		c.SetEnabled(*in.Enabled, now)
	}
	if in.OffChannels != nil {
		if err := c.SetOffChannels(*in.OffChannels, now); err != nil {
			return View{}, bad(err)
		}
	}
	policy := c.Policy()
	if in.Policy != nil {
		p, err := a.policyID(ctx, *in.Policy)
		if err != nil {
			return View{}, err
		}
		policy = p
	}
	override := c.AccessOverride()
	if in.AccessOverride != nil {
		override = *in.AccessOverride
	}
	var audit *valueobject.GuardRecord
	if in.Policy != nil || in.AccessOverride != nil {
		// The audit row compares the effective checkpoint set before and
		// after — override else policy — so a policy swap, an override
		// change, and an override removal are all seen; a prompt-only or
		// unrelated edit records nothing.
		beforePolicy, err := a.policy(ctx, c.Policy())
		if err != nil {
			return View{}, err
		}
		afterPolicy := beforePolicy
		if in.Policy != nil {
			if afterPolicy, err = a.policy(ctx, policy); err != nil {
				return View{}, err
			}
		}
		audit = a.guardChange(enum.GuardScopeContact, id,
			guardCheckpoints(beforePolicy, c.AccessOverride()),
			guardCheckpoints(afterPolicy, override))
		if err := c.SetAccess(policy, override, now); err != nil {
			return View{}, bad(err)
		}
	}
	if in.Identities != nil {
		ids, err := cleanIDs(*in.Identities)
		if err != nil {
			return View{}, bad(err)
		}
		for _, old := range c.Identities() {
			c.RemoveIdentity(old, now)
		}
		c.AddIdentities(now, ids...)
	}
	if err := a.contacts.Save(ctx, c, audit); err != nil {
		return View{}, err
	}
	a.dismiss(ctx, c.Identities())
	return view(c), nil
}

// Delete removes a non-owner contact.
func (a *App) Delete(ctx context.Context, id string) error {
	c, err := a.contacts.Get(ctx, id)
	if err != nil {
		return err
	}
	if c.Owner() {
		return apperror.NewCoded(apperror.StatusConflict, "owner_contact", "the owner contact cannot be deleted", nil)
	}
	return a.contacts.Delete(ctx, id)
}

// Merge moves one contact's identities into another and deletes the source.
func (a *App) Merge(ctx context.Context, intoID, fromID string) (View, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	into, err := a.contacts.Get(ctx, intoID)
	if err != nil {
		return View{}, err
	}
	from, err := a.contacts.Get(ctx, fromID)
	if err != nil {
		return View{}, err
	}
	if err := into.Absorb(from, a.now()); err != nil {
		return View{}, bad(err)
	}
	// A merge is an owner save of the surviving record: whatever either
	// side's flag was, the survivor counts as configured (ADR-0015 §1).
	into.MarkConfigured(a.now())
	if err := a.contacts.Merge(ctx, into, fromID); err != nil {
		return View{}, err
	}
	a.dismiss(ctx, into.Identities())
	return view(into), nil
}

// Suggestions groups likely duplicate contacts by normalized name.
func (a *App) Suggestions(ctx context.Context) ([]Suggestion, error) {
	cs, err := a.contacts.List(ctx)
	if err != nil {
		return nil, err
	}
	groups := map[string][]View{}
	for _, c := range cs {
		key := strings.ToLower(strings.Join(strings.Fields(c.Name()), " "))
		groups[key] = append(groups[key], view(c))
	}
	out := []Suggestion{}
	for _, vs := range groups {
		if len(vs) >= 2 {
			out = append(out, Suggestion{Contacts: vs, Reason: "same_name"})
		}
	}
	slices.SortFunc(out, func(a, b Suggestion) int { return strings.Compare(a.Contacts[0].ID, b.Contacts[0].ID) })
	return out, nil
}

// Groups answers every contact group.
func (a *App) Groups(ctx context.Context) ([]GroupView, error) {
	gs, err := a.access.Groups(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]GroupView, 0, len(gs))
	for _, g := range gs {
		out = append(out, groupView(g))
	}
	return out, nil
}

// SaveGroup creates or updates a contact group.
func (a *App) SaveGroup(ctx context.Context, in GroupView) (GroupView, error) {
	// The aggregate trims the keys; the lookup, the write and the audit
	// scope id must all speak the same canonical form, so the trim
	// happens once here — a padded request still finds its group.
	channel, chatID := strings.TrimSpace(in.Channel), strings.TrimSpace(in.ChatID)
	ceiling, err := a.policyID(ctx, in.Ceiling)
	if err != nil {
		return GroupView{}, err
	}
	r, ok := enum.ParseUnknownSenderRule(in.MemberDefault)
	if !ok {
		return GroupView{}, apperror.New(400, "unknown contact group member default", nil)
	}
	created := a.now()
	guard := valueobject.NoGuardCheckpoints
	// before is the stored checkpoint set the save compares against — none
	// for a group that does not exist yet, matching the opt-in default a
	// new group gets (#127); the stored set for an existing one. Off is
	// carried only when the request says so: a save that omits it keeps an
	// existing group's state, and a new group starts on.
	before := valueobject.NoGuardCheckpoints
	enabled := true
	a.mu.Lock()
	defer a.mu.Unlock()
	old, err := a.access.Group(ctx, channel, chatID)
	if err == nil {
		// A save of a group that moved since the owner opened it is refused:
		// another editor's ceiling or member rule is never silently reverted.
		if in.ExpectUpdatedAt != nil && !in.ExpectUpdatedAt.Equal(old.UpdatedAt()) {
			return GroupView{}, saveConflict("group")
		}
		created = old.CreatedAt()
		guard = old.Guard()
		enabled = old.Enabled()
		before = old.Guard()
	} else if apperror.As(err).StatusCode() != apperror.StatusNotFound {
		return GroupView{}, err
	}
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	if in.Guard != nil {
		guard = *in.Guard
	}
	g, err := aggregate.NewContactGroup(channel, chatID, in.Name, ceiling, r, created)
	if err != nil {
		return GroupView{}, bad(err)
	}
	g.SetGuard(guard)
	g.SetEnabled(enabled, a.now())
	if err := g.SetBrief(in.Brief); err != nil {
		return GroupView{}, bad(err)
	}
	if err := g.SetModel(in.Model); err != nil {
		return GroupView{}, bad(err)
	}
	// This is the owner's create-or-update path: the group counts as
	// configured, so unlinking its channel never forgets it (ADR-0015 §1).
	g.MarkConfigured(a.now())
	audit := a.guardChange(enum.GuardScopeGroup, g.Channel()+":"+g.ChatID(), before, guard)
	if err := a.access.SaveGroup(ctx, g, audit); err != nil {
		return GroupView{}, err
	}
	return groupView(g), nil
}

// DeleteGroup removes a contact group. It takes the same mutex the
// owner saves hold, so a delete cannot slip between a save's baseline
// read and its commit and resurrect the row the save just wrote.
func (a *App) DeleteGroup(ctx context.Context, channel, chatID string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.access.DeleteGroup(ctx, strings.TrimSpace(channel), strings.TrimSpace(chatID))
}

// UnknownRule answers a channel's unknown-sender rule.
func (a *App) UnknownRule(ctx context.Context, channel string) (string, error) {
	r, err := a.access.UnknownRule(ctx, channel)
	return string(r), err
}

// SetUnknownRule changes a channel's unknown-sender rule.
func (a *App) SetUnknownRule(ctx context.Context, channel, rule string) error {
	r, ok := enum.ParseUnknownSenderRule(rule)
	if !ok {
		return apperror.New(400, "unknown sender rule", nil)
	}
	return a.access.SetUnknownRule(ctx, channel, r)
}

// Intake answers a channel's mid-turn rule (ADR-0015 §7).
func (a *App) Intake(ctx context.Context, channel string) (enum.ChannelIntake, error) {
	return a.access.Intake(ctx, channel)
}

// SetIntake changes a channel's mid-turn rule: queue or steer.
func (a *App) SetIntake(ctx context.Context, channel, raw string) error {
	in, ok := enum.ParseChannelIntake(raw)
	if !ok {
		return apperror.New(400, "intake must be queue or steer", nil)
	}
	return a.access.SetIntake(ctx, channel, in)
}

// Replies answers what a channel's chats get back from a turn (ADR-0015 §9).
func (a *App) Replies(ctx context.Context, channel string) (enum.ChannelReplies, error) {
	return a.access.Replies(ctx, channel)
}

// SetReplies changes what a channel's chats get back from a turn: the
// final reply only, or the progress updates too.
func (a *App) SetReplies(ctx context.Context, channel, raw string) error {
	r, ok := enum.ParseChannelReplies(raw)
	if !ok {
		return apperror.New(400, "replies must be final or progress", nil)
	}
	return a.access.SetReplies(ctx, channel, r)
}

// Requests answers senders recently turned away.
func (a *App) Requests(ctx context.Context) ([]valueobject.ContactRequest, error) {
	return a.access.Requests(ctx)
}

// DismissRequests forgets requests for one sender identity.
func (a *App) DismissRequests(ctx context.Context, channel, externalID string) error {
	return a.access.DeleteRequests(ctx, channel, externalID)
}

// Resolve turns the channel's sender identities into an admission, linking
// every asserted identity to the one contact they name.
// Resolve turns a channel sender into an admission.
func (a *App) Resolve(ctx context.Context, in ResolveInput) (aggregate.Admission, error) {
	ids := make([]valueobject.ContactIdentity, 0, len(in.Sender))
	for _, x := range in.Sender {
		if x.Channel != "" && x.ExternalID != "" {
			ids = append(ids, x)
		}
	}
	if len(ids) == 0 {
		return aggregate.Admission{Reason: aggregate.RefuseUnknown}, nil
	}
	a.mu.Lock()
	var c *aggregate.Contact
	found, err := a.contacts.FindByIdentities(ctx, ids)
	if err != nil {
		a.mu.Unlock()
		return aggregate.Admission{}, err
	}
	if len(found) > 1 {
		a.mu.Unlock()
		list := make([]string, 0, len(found))
		for _, x := range found {
			list = append(list, x.ID())
		}
		a.log.Warn("sender identities name more than one contact", "channel", in.Channel, "identities", ids, "contacts", list)
		return aggregate.Admission{Reason: aggregate.RefuseAmbiguous}, nil
	}
	if len(found) == 1 {
		c = found[0]
		if added := c.AddIdentities(a.now(), ids...); len(added) > 0 {
			if err := a.contacts.Save(ctx, c, nil); err != nil {
				a.log.Warn("could not link a sender identity", "contact", c.ID(), "error", err)
			}
		}
	}
	a.mu.Unlock()
	var group *aggregate.ContactGroup
	if in.Group {
		g, err := a.access.Group(ctx, in.Channel, in.ChatID)
		if err != nil && apperror.As(err).StatusCode() != 404 {
			return aggregate.Admission{}, err
		}
		if err == nil {
			group = g
		}
	}
	rule, err := a.access.UnknownRule(ctx, in.Channel)
	if err != nil {
		return aggregate.Admission{}, err
	}
	adm := aggregate.AdmitSender(in.Channel, c, in.Group, group, rule)
	if adm.Admit {
		access, err := a.effectiveAccess(ctx, c, group)
		if err != nil {
			return aggregate.Admission{}, err
		}
		adm.Access = access
	}
	if !adm.Admit && (adm.Reason == aggregate.RefuseUnknown || adm.Reason == aggregate.RefuseGroupNotAdded) {
		now := a.now()
		chat := ""
		if in.Group {
			chat = in.ChatID
		}
		err := a.access.RecordRequest(ctx, valueobject.ContactRequest{Channel: in.Channel, ExternalID: ids[0].ExternalID, ChatID: chat, ChatName: in.ChatName,
			Name: in.SenderName, Group: in.Group, FirstAt: now, LastAt: now, Count: 1})
		if err != nil {
			a.log.Warn("could not record a contact request", "channel", in.Channel, "externalId", ids[0].ExternalID, "error", err)
		}
	}
	return adm, nil
}

// LearnGroupNames renames the channel's registered groups to the titles it
// reports. A group the owner never added is ignored: a title is metadata,
// never admission. One failed rename is logged and the rest still apply.
func (a *App) LearnGroupNames(ctx context.Context, channel string, names []dservice.GroupName) error {
	groups, err := a.access.Groups(ctx)
	if err != nil {
		return err
	}
	registered := make(map[string]*aggregate.ContactGroup, len(groups))
	for _, g := range groups {
		if g.Channel() == channel {
			registered[g.ChatID()] = g
		}
	}
	for _, n := range names {
		g := registered[n.ChatID]
		if g == nil {
			continue
		}
		folded := strings.Join(strings.Fields(n.Name), " ")
		if folded == "" || folded == g.Name() {
			continue
		}
		if rerr := g.Rename(folded); rerr == nil {
			if err := a.access.RenameGroup(ctx, channel, n.ChatID, g.Name()); err != nil {
				a.log.Warn("could not refresh a group name", "channel", channel, "chatId", n.ChatID, "error", err)
			}
		}
	}
	return nil
}

// SpeakerBriefs answers, for each identity that names a contact with a
// non-empty brief, that contact's id and brief. Keys are
// "channel|externalId". A group turn renders each such brief beside that
// speaker's first replayed line; it never feeds admission or access. An
// address on a channel the contact is Off on has none: what an Off contact
// configures never reaches a turn (ADR-0015 §1).
func (a *App) SpeakerBriefs(ctx context.Context, ids []valueobject.ContactIdentity) (map[string]valueobject.SpeakerNote, error) {
	out := map[string]valueobject.SpeakerNote{}
	if len(ids) == 0 {
		return out, nil
	}
	want := make(map[string]bool, len(ids))
	for _, id := range ids {
		want[id.Channel+"|"+id.ExternalID] = true
	}
	found, err := a.contacts.FindByIdentities(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, c := range found {
		if c.Brief() == "" {
			continue
		}
		for _, id := range c.Identities() {
			if !c.AnswersOn(id.Channel) {
				continue
			}
			if key := id.Channel + "|" + id.ExternalID; want[key] {
				out[key] = valueobject.SpeakerNote{ContactID: c.ID(), Brief: c.Brief()}
			}
		}
	}
	return out, nil
}

// effectiveAccess resolves an admitted sender's grant set: the guest
// policy for a sender with no contact, else the contact's policy with its
// overrides applied. In a group the ceiling intersects the result — a
// group only narrows, and no override exempts a member from it. A policy
// that cannot be resolved is an error; the caller refuses the message.
func (a *App) effectiveAccess(ctx context.Context, c *aggregate.Contact, group *aggregate.ContactGroup) (valueobject.AccessRules, error) {
	id := valueobject.ContactPolicyGuest
	var override valueobject.AccessOverride
	if c != nil {
		id = c.Policy()
		override = c.AccessOverride()
	}
	p, err := a.policy(ctx, id)
	if err != nil {
		return valueobject.AccessRules{}, err
	}
	rules := override.Apply(p.Rules())
	if group != nil {
		ceiling, err := a.policy(ctx, group.Ceiling())
		if err != nil {
			return valueobject.AccessRules{}, err
		}
		rules = rules.Intersect(ceiling.Rules())
		// In a group the group's guard toggles decide (ADR-0015 §2);
		// the prompt and sensitive servers stay the sender's.
		rules.Guard.GuardCheckpoints = group.Guard()
	}
	return rules, nil
}
