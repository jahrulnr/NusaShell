// Package repocontact implements the Contact and ContactAccess ports on the
// application database (see infrastructure/repository/store).
package repocontact

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoguard "github.com/jahrulnr/nusashell/infrastructure/repository/guard"
)

// Repository is the SQLite contact store.
type Repository struct {
	db       *sql.DB
	onChange func(id string, deleted bool)
}

// New wraps an opened application database.
func New(db *sql.DB) *Repository { return &Repository{db: db} }

// OnChange registers the write notice; a nil fn leaves writes silent.
func (r *Repository) OnChange(fn func(string, bool)) { r.onChange = fn }

func (r *Repository) changed(id string, deleted bool) {
	if r.onChange != nil {
		r.onChange(id, deleted)
	}
}

var (
	_ drepo.Contact       = (*Repository)(nil)
	_ drepo.ContactAccess = (*Repository)(nil)
)

func unix(t time.Time) int64 { return t.Unix() }
func at(sec int64) time.Time { return time.Unix(sec, 0).UTC() }

func constraint(err error) error {
	if err == nil || !strings.Contains(err.Error(), "UNIQUE constraint failed") {
		return err
	}
	if strings.Contains(err.Error(), "contacts_one_owner") || strings.Contains(err.Error(), "contacts.policy") {
		return apperror.NewCoded(apperror.StatusConflict, "owner_exists", "there is already an owner contact", err)
	}
	return err
}

func insertIDs(ctx context.Context, tx *sql.Tx, c *aggregate.Contact) error {
	for _, id := range c.Identities() {
		if _, err := tx.ExecContext(ctx, `INSERT INTO contact_identities(channel,external_id,contact_id) VALUES(?,?,?)`, id.Channel, id.ExternalID, c.ID()); err != nil {
			if strings.Contains(err.Error(), "UNIQUE constraint failed") {
				return apperror.NewCoded(apperror.StatusConflict, "identity_taken", fmt.Sprintf("identity %s:%s belongs to another contact", id.Channel, id.ExternalID), err)
			}
			return err
		}
	}
	return nil
}

func modelJSON(m valueobject.ServingModel) (string, error) {
	b, err := json.Marshal(m)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// auditTx writes the optional guard change row inside tx, so the
// mutation and its audit commit or roll back together.
func auditTx(ctx context.Context, tx *sql.Tx, audit *valueobject.GuardRecord) error {
	if audit == nil {
		return nil
	}
	return repoguard.Insert(ctx, tx, *audit)
}

// Create implements the repository port.
func (r *Repository) Create(ctx context.Context, c *aggregate.Contact, audit *valueobject.GuardRecord) error {
	override, err := json.Marshal(c.AccessOverride())
	if err != nil {
		return err
	}
	model, err := modelJSON(c.Model())
	if err != nil {
		return err
	}
	offChannels, err := json.Marshal(c.OffChannels())
	if err != nil {
		return err
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `INSERT INTO contacts(id,name,notes,brief,model,policy,access_override,enabled,off_channels,configured,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
		c.ID(), c.Name(), c.Notes(), c.Brief(), model, c.Policy().String(), string(override), c.Enabled(), string(offChannels), c.Configured(), unix(c.CreatedAt()), unix(c.UpdatedAt()))
	if err != nil {
		return constraint(err)
	}
	if err := insertIDs(ctx, tx, c); err != nil {
		return err
	}
	if err := auditTx(ctx, tx, audit); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	r.changed(c.ID(), false)
	return nil
}

// saveTx rewrites the contact row and replaces its identity set in tx.
func saveTx(ctx context.Context, tx *sql.Tx, c *aggregate.Contact) error {
	override, err := json.Marshal(c.AccessOverride())
	if err != nil {
		return err
	}
	model, err := modelJSON(c.Model())
	if err != nil {
		return err
	}
	offChannels, err := json.Marshal(c.OffChannels())
	if err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE contacts SET name=?,notes=?,brief=?,model=?,policy=?,access_override=?,enabled=?,off_channels=?,configured=?,updated_at=? WHERE id=?`,
		c.Name(), c.Notes(), c.Brief(), model, c.Policy().String(), string(override), c.Enabled(), string(offChannels), c.Configured(), unix(c.UpdatedAt()), c.ID())
	if err != nil {
		return constraint(err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return apperror.NewNotFoundError("contact "+c.ID(), nil)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM contact_identities WHERE contact_id=?`, c.ID()); err != nil {
		return err
	}
	return insertIDs(ctx, tx, c)
}

// Save implements the repository port.
func (r *Repository) Save(ctx context.Context, c *aggregate.Contact, audit *valueobject.GuardRecord) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := saveTx(ctx, tx, c); err != nil {
		return err
	}
	if err := auditTx(ctx, tx, audit); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	r.changed(c.ID(), false)
	return nil
}

func scanContact(row interface{ Scan(...any) error }, ids []valueobject.ContactIdentity) (*aggregate.Contact, error) {
	var id, name, notes, brief, policy, overrideJSON, modelText, offJSON string
	var enabled, configured bool
	var ca, ua int64
	if err := row.Scan(&id, &name, &notes, &brief, &modelText, &policy, &overrideJSON, &enabled, &offJSON, &configured, &ca, &ua); err != nil {
		return nil, err
	}
	p, _ := valueobject.ParseContactPolicy(policy)
	var override valueobject.AccessOverride
	if err := json.Unmarshal([]byte(overrideJSON), &override); err != nil {
		return nil, err
	}
	var model valueobject.ServingModel
	if err := json.Unmarshal([]byte(modelText), &model); err != nil {
		return nil, err
	}
	var offChannels []string
	if err := json.Unmarshal([]byte(offJSON), &offChannels); err != nil {
		return nil, err
	}
	return aggregate.HydrateContact(id, name, notes, brief, model, p, override, ids, enabled, offChannels, configured, at(ca), at(ua))
}

const contactColumns = `id,name,notes,brief,model,policy,access_override,enabled,off_channels,configured,created_at,updated_at`

func (r *Repository) identities(ctx context.Context, contactID string) ([]valueobject.ContactIdentity, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT channel,external_id FROM contact_identities WHERE contact_id=? ORDER BY channel,external_id`, contactID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []valueobject.ContactIdentity{}
	for rows.Next() {
		var x valueobject.ContactIdentity
		if err := rows.Scan(&x.Channel, &x.ExternalID); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func (r *Repository) load(ctx context.Context, where, arg string) (*aggregate.Contact, error) {
	var id string
	err := r.db.QueryRowContext(ctx, `SELECT id FROM contacts WHERE `+where, arg).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperror.NewNotFoundError("contact "+arg, err)
	}
	if err != nil {
		return nil, err
	}
	ids, err := r.identities(ctx, id)
	if err != nil {
		return nil, err
	}
	return scanContact(r.db.QueryRowContext(ctx, `SELECT `+contactColumns+` FROM contacts WHERE id=?`, id), ids)
}

// Get implements the repository port.
func (r *Repository) Get(ctx context.Context, id string) (*aggregate.Contact, error) {
	return r.load(ctx, `id=?`, id)
}

// List implements the repository port.
func (r *Repository) List(ctx context.Context) ([]*aggregate.Contact, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id FROM contacts ORDER BY lower(name), id`)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	out := make([]*aggregate.Contact, 0, len(ids))
	for _, id := range ids {
		c, err := r.Get(ctx, id)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}

// Delete implements the repository port.
func (r *Repository) Delete(ctx context.Context, id string) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM contacts WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return apperror.NewNotFoundError("contact "+id, nil)
	}
	r.changed(id, true)
	return nil
}

// FindByIdentities implements the repository port.
func (r *Repository) FindByIdentities(ctx context.Context, ids []valueobject.ContactIdentity) ([]*aggregate.Contact, error) {
	seen := map[string]bool{}
	var out []*aggregate.Contact
	for _, x := range ids {
		var id string
		err := r.db.QueryRowContext(ctx, `SELECT contact_id FROM contact_identities WHERE channel=? AND external_id=?`, x.Channel, x.ExternalID).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		c, err := r.Get(ctx, id)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}

// Merge implements the repository port.
func (r *Repository) Merge(ctx context.Context, into *aggregate.Contact, fromID string) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `DELETE FROM contacts WHERE id=?`, fromID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return apperror.NewNotFoundError("contact "+fromID, nil)
	}
	if err := saveTx(ctx, tx, into); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	r.changed("", false)
	return nil
}

const groupColumns = `channel,chat_id,name,brief,model,guard,ceiling,member_default,enabled,configured,created_at,updated_at`

func scanGroup(row interface{ Scan(...any) error }) (*aggregate.ContactGroup, error) {
	var ch, chat, name, brief, modelText, guardText, ceiling, def string
	var enabled, configured bool
	var ca, ua int64
	if err := row.Scan(&ch, &chat, &name, &brief, &modelText, &guardText, &ceiling, &def, &enabled, &configured, &ca, &ua); err != nil {
		return nil, err
	}
	p, ok := valueobject.ParseContactPolicy(ceiling)
	if !ok {
		return nil, errors.New("unknown contact group ceiling")
	}
	r, _ := enum.ParseUnknownSenderRule(def)
	var model valueobject.ServingModel
	if err := json.Unmarshal([]byte(modelText), &model); err != nil {
		return nil, err
	}
	// An empty stored guard reads as the opt-in default — every checkpoint
	// off, the same value a new group starts with (#127).
	guard := valueobject.NoGuardCheckpoints
	if strings.TrimSpace(guardText) != "" {
		if err := json.Unmarshal([]byte(guardText), &guard); err != nil {
			return nil, err
		}
	}
	return aggregate.HydrateContactGroup(ch, chat, name, brief, model, guard, p, r, enabled, configured, at(ca), at(ua))
}

// Group implements the repository port.
func (r *Repository) Group(ctx context.Context, channel, chatID string) (*aggregate.ContactGroup, error) {
	g, err := scanGroup(r.db.QueryRowContext(ctx, `SELECT `+groupColumns+` FROM contact_groups WHERE channel=? AND chat_id=?`, channel, chatID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperror.NewNotFoundError("contact group "+channel+":"+chatID, err)
	}
	return g, err
}

// Groups implements the repository port.
func (r *Repository) Groups(ctx context.Context) ([]*aggregate.ContactGroup, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+groupColumns+` FROM contact_groups ORDER BY channel,chat_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*aggregate.ContactGroup{}
	for rows.Next() {
		g, err := scanGroup(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// SaveGroup implements the repository port.
func (r *Repository) SaveGroup(ctx context.Context, g *aggregate.ContactGroup, audit *valueobject.GuardRecord) error {
	model, err := modelJSON(g.Model())
	if err != nil {
		return err
	}
	guardRaw, err := json.Marshal(g.Guard())
	if err != nil {
		return err
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `INSERT INTO contact_groups(channel,chat_id,name,brief,model,guard,ceiling,member_default,enabled,configured,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(channel,chat_id) DO UPDATE SET name=excluded.name,brief=excluded.brief,model=excluded.model,guard=excluded.guard,ceiling=excluded.ceiling,member_default=excluded.member_default,enabled=excluded.enabled,configured=excluded.configured,updated_at=excluded.updated_at`,
		g.Channel(), g.ChatID(), g.Name(), g.Brief(), model, string(guardRaw), string(g.Ceiling()), string(g.MemberDefault()), g.Enabled(), g.Configured(), unix(g.CreatedAt()), unix(g.UpdatedAt()))
	if err != nil {
		return err
	}
	if err := auditTx(ctx, tx, audit); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	r.changed("", false)
	return nil
}

// RenameGroup implements the repository port: only the name column
// moves, so a concurrent ceiling edit by the owner is never reverted by
// a name learned on the inbound path.
func (r *Repository) RenameGroup(ctx context.Context, channel, chatID, name string) error {
	res, err := r.db.ExecContext(ctx, `UPDATE contact_groups SET name=? WHERE channel=? AND chat_id=?`, name, channel, chatID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		r.changed("", false)
	}
	return nil
}

// DeleteGroup implements the repository port.
func (r *Repository) DeleteGroup(ctx context.Context, channel, chatID string) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM contact_groups WHERE channel=? AND chat_id=?`, channel, chatID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		r.changed("", false)
	}
	return nil
}

// UnknownRule implements the repository port.
func (r *Repository) UnknownRule(ctx context.Context, channel string) (enum.UnknownSenderRule, error) {
	var v string
	err := r.db.QueryRowContext(ctx, `SELECT unknown_sender FROM contact_channel_rules WHERE channel=?`, channel).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return enum.UnknownSenderRefuse, nil
	}
	if err != nil {
		return "", err
	}
	rule, ok := enum.ParseUnknownSenderRule(v)
	if !ok {
		return enum.UnknownSenderRefuse, nil
	}
	return rule, nil
}

// SetUnknownRule implements the repository port.
func (r *Repository) SetUnknownRule(ctx context.Context, channel string, rule enum.UnknownSenderRule) error {
	_, err := r.db.ExecContext(ctx, `INSERT INTO contact_channel_rules(channel,unknown_sender) VALUES(?,?)
		ON CONFLICT(channel) DO UPDATE SET unknown_sender=excluded.unknown_sender`, channel, string(rule))
	if err != nil {
		return err
	}
	r.changed("", false)
	return nil
}

// Intake implements the repository port.
func (r *Repository) Intake(ctx context.Context, channel string) (enum.ChannelIntake, error) {
	var v string
	err := r.db.QueryRowContext(ctx, `SELECT intake FROM contact_channel_rules WHERE channel=?`, channel).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return enum.ChannelIntakeQueue, nil
	}
	if err != nil {
		return "", err
	}
	intake, ok := enum.ParseChannelIntake(v)
	if !ok {
		return enum.ChannelIntakeQueue, nil
	}
	return intake, nil
}

// SetIntake implements the repository port.
func (r *Repository) SetIntake(ctx context.Context, channel string, intake enum.ChannelIntake) error {
	_, err := r.db.ExecContext(ctx, `INSERT INTO contact_channel_rules(channel,unknown_sender,intake) VALUES(?,?,?)
		ON CONFLICT(channel) DO UPDATE SET intake=excluded.intake`, channel, string(enum.UnknownSenderRefuse), string(intake))
	if err != nil {
		return err
	}
	r.changed("", false)
	return nil
}

// Replies implements the repository port.
func (r *Repository) Replies(ctx context.Context, channel string) (enum.ChannelReplies, error) {
	var v string
	err := r.db.QueryRowContext(ctx, `SELECT replies FROM contact_channel_rules WHERE channel=?`, channel).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return enum.ChannelRepliesFinal, nil
	}
	if err != nil {
		return "", err
	}
	replies, ok := enum.ParseChannelReplies(v)
	if !ok {
		return enum.ChannelRepliesFinal, nil
	}
	return replies, nil
}

// SetReplies implements the repository port.
func (r *Repository) SetReplies(ctx context.Context, channel string, replies enum.ChannelReplies) error {
	_, err := r.db.ExecContext(ctx, `INSERT INTO contact_channel_rules(channel,unknown_sender,replies) VALUES(?,?,?)
		ON CONFLICT(channel) DO UPDATE SET replies=excluded.replies`, channel, string(enum.UnknownSenderRefuse), string(replies))
	if err != nil {
		return err
	}
	r.changed("", false)
	return nil
}

// RecordRequest implements the repository port.
func (r *Repository) RecordRequest(ctx context.Context, q valueobject.ContactRequest) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `INSERT INTO contact_requests(channel,external_id,chat_id,name,chat_name,is_group,first_at,last_at,count) VALUES(?,?,?,?,?,?,?,?,1)
		ON CONFLICT(channel,external_id,chat_id) DO UPDATE SET count=count+1,last_at=excluded.last_at,
		name=CASE WHEN excluded.name <> '' THEN excluded.name ELSE contact_requests.name END,
		chat_name=CASE WHEN excluded.chat_name <> '' THEN excluded.chat_name ELSE contact_requests.chat_name END`,
		q.Channel, q.ExternalID, q.ChatID, q.Name, q.ChatName, q.Group, unix(q.FirstAt), unix(q.LastAt))
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM contact_requests WHERE rowid NOT IN (SELECT rowid FROM contact_requests ORDER BY last_at DESC LIMIT 200)`); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	r.changed("", false)
	return nil
}

// Requests implements the repository port.
func (r *Repository) Requests(ctx context.Context) ([]valueobject.ContactRequest, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT channel,external_id,chat_id,name,chat_name,is_group,first_at,last_at,count FROM contact_requests ORDER BY last_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []valueobject.ContactRequest{}
	for rows.Next() {
		var q valueobject.ContactRequest
		var fa, la int64
		if err := rows.Scan(&q.Channel, &q.ExternalID, &q.ChatID, &q.Name, &q.ChatName, &q.Group, &fa, &la, &q.Count); err != nil {
			return nil, err
		}
		q.FirstAt, q.LastAt = at(fa), at(la)
		out = append(out, q)
	}
	return out, rows.Err()
}

// DeleteRequests implements the repository port.
func (r *Repository) DeleteRequests(ctx context.Context, channel, externalID string) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM contact_requests WHERE channel=? AND external_id=?`, channel, externalID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		r.changed("", false)
	}
	return nil
}

// DeleteRequest implements the repository port: one row, named by its full
// (channel, external_id, chat_id) key.
func (r *Repository) DeleteRequest(ctx context.Context, channel, externalID, chatID string) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM contact_requests WHERE channel=? AND external_id=? AND chat_id=?`, channel, externalID, chatID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		r.changed("", false)
	}
	return nil
}
