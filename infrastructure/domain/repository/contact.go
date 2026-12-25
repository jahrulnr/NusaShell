package repository

import (
	"context"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// Contact stores people and their channel identities. The audit argument
// on the writes is the optional guard configuration-change row (kind
// change) committed in the same transaction as the mutation it records;
// nil writes none.
type Contact interface {
	Create(ctx context.Context, c *aggregate.Contact, audit *valueobject.GuardRecord) error
	Save(ctx context.Context, c *aggregate.Contact, audit *valueobject.GuardRecord) error
	Get(ctx context.Context, id string) (*aggregate.Contact, error)
	List(ctx context.Context) ([]*aggregate.Contact, error)
	Delete(ctx context.Context, id string) error
	// FindByIdentities answers every distinct contact holding any of ids.
	FindByIdentities(ctx context.Context, ids []valueobject.ContactIdentity) ([]*aggregate.Contact, error)
	// Merge saves into and deletes fromID in one transaction.
	Merge(ctx context.Context, into *aggregate.Contact, fromID string) error
}

// ContactAccess stores group admission, access policies, per-channel
// unknown-sender rules, and requests from senders recently turned away.
// SaveGroup and SavePolicy take the same optional guard audit row as
// Contact's writes.
type ContactAccess interface {
	Group(ctx context.Context, channel, chatID string) (*aggregate.ContactGroup, error)
	Groups(ctx context.Context) ([]*aggregate.ContactGroup, error)
	SaveGroup(ctx context.Context, g *aggregate.ContactGroup, audit *valueobject.GuardRecord) error
	// RenameGroup sets only a stored group's name; a missing group is not an error.
	RenameGroup(ctx context.Context, channel, chatID, name string) error
	DeleteGroup(ctx context.Context, channel, chatID string) error
	// Policy answers a stored access policy; built-ins never reach storage.
	Policy(ctx context.Context, id valueobject.PolicyID) (aggregate.AccessPolicy, error)
	// Policies lists every stored access policy by id.
	Policies(ctx context.Context) ([]aggregate.AccessPolicy, error)
	SavePolicy(ctx context.Context, p aggregate.AccessPolicy, audit *valueobject.GuardRecord) error
	// ClaimTurn spends one turn of actor's daily quota for day ("2006-01-02"
	// local) and reports whether the claim fit under limit; a zero limit is
	// unbounded but still counted, so a lowered limit applies the same day.
	// Exactly one claim per started job — provider retries never reach it.
	ClaimTurn(ctx context.Context, actor, day string, limit int) (bool, error)
	UnknownRule(ctx context.Context, channel string) (enum.UnknownSenderRule, error)
	SetUnknownRule(ctx context.Context, channel string, rule enum.UnknownSenderRule) error
	// Intake answers a channel's mid-turn rule (ADR-0015 §7); a channel
	// with no row, or a stored value that no longer parses, is queue.
	Intake(ctx context.Context, channel string) (enum.ChannelIntake, error)
	// SetIntake stores a channel's mid-turn rule, creating the row with the
	// default unknown-sender rule when it has none; an existing row keeps
	// its unknown_sender.
	SetIntake(ctx context.Context, channel string, intake enum.ChannelIntake) error
	// Replies answers what a channel's chats get back from a turn (ADR-0015
	// §9); a channel with no row, or a stored value that no longer parses,
	// is final.
	Replies(ctx context.Context, channel string) (enum.ChannelReplies, error)
	// SetReplies stores a channel's replies mode, creating the row with the
	// default unknown-sender rule when it has none; an existing row keeps
	// its other fields.
	SetReplies(ctx context.Context, channel string, replies enum.ChannelReplies) error
	// RecordRequest upserts by (channel, externalId, chatId): count+1,
	// last_at, name refreshed when non-empty; keeps the newest 200 rows overall.
	RecordRequest(ctx context.Context, r valueobject.ContactRequest) error
	Requests(ctx context.Context) ([]valueobject.ContactRequest, error)
	DeleteRequests(ctx context.Context, channel, externalID string) error
	// DeleteRequest removes one stored request row; DeleteRequests remains
	// the identity-wide dismissal the owner's Dismiss uses.
	DeleteRequest(ctx context.Context, channel, externalID, chatID string) error
}
