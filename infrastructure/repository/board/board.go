// Package repoboard keeps project ticket boards in the application database:
// tickets, comments, append-only activity, watches, per-project number
// counters, and the FTS5 indexes the migration's triggers keep in step.
package repoboard

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// Repository is the SQLite board store.
type Repository struct{ db *sql.DB }

// New wraps an opened application database.
func New(db *sql.DB) *Repository { return &Repository{db: db} }

var _ drepo.Board = (*Repository)(nil)

const ticketCols = `t.id, t.project_id, t.number, t.title, t.body, t.kind, t.status, t.priority, t.labels, t.files,
	t.assignee_kind, t.assignee_id, t.assignee_name, t.reporter_kind, t.reporter_id, t.reporter_name,
	t.blocked, t.blocked_reason, t.owner_unread, t.archived_at, t.created_at, t.updated_at`

// CreateTicket assigns the project's next number and commits ticket plus
// activity in one transaction. The description's files ride on the ticket
// row as a JSON array of stored-file records, the same shape comments use.
// A non-nil blockerIDs also writes the whole blocked-by set in that
// transaction.
func (r *Repository) CreateTicket(ctx context.Context, t *aggregate.Ticket, acts []entity.TicketActivity, blockerIDs []string, by valueobject.BoardActor, now time.Time) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var number int
	err = tx.QueryRowContext(ctx, `INSERT INTO board_counters (project_id, next) VALUES (?, 2)
		ON CONFLICT (project_id) DO UPDATE SET next = next + 1
		RETURNING next - 1`, t.ProjectID()).Scan(&number)
	if err != nil {
		return err
	}
	t.SetNumber(number)
	if err := insertTicket(ctx, tx, t); err != nil {
		return err
	}
	if err := insertActivities(ctx, tx, t.ID(), acts); err != nil {
		return err
	}
	if blockerIDs != nil {
		if err := replaceBlockersTx(ctx, tx, t.ID(), blockerIDs, by, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func insertTicket(ctx context.Context, tx *sql.Tx, t *aggregate.Ticket) error {
	labels, err := json.Marshal(t.Labels())
	if err != nil {
		return err
	}
	files, err := encodeFiles(t.Files())
	if err != nil {
		return err
	}
	assignee, reporter := t.Assignee(), t.Reporter()
	_, err = tx.ExecContext(ctx, `INSERT INTO board_tickets
		(id, project_id, number, title, body, kind, status, priority, labels, files,
		 assignee_kind, assignee_id, assignee_name, reporter_kind, reporter_id, reporter_name,
		 blocked, blocked_reason, owner_unread, archived_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.ID(), t.ProjectID(), t.Number(), t.Title(), t.Body(), t.Kind().String(), t.Status().String(), t.Priority().String(), string(labels), files,
		assignee.Kind, assignee.ID, assignee.Name, reporter.Kind, reporter.ID, reporter.Name,
		t.Blocked(), t.BlockedReason(), t.OwnerUnread(), ms(t.ArchivedAt()), ms(t.CreatedAt()), ms(t.UpdatedAt()))
	return err
}

func updateTicket(ctx context.Context, tx *sql.Tx, t *aggregate.Ticket) error {
	labels, err := json.Marshal(t.Labels())
	if err != nil {
		return err
	}
	files, err := encodeFiles(t.Files())
	if err != nil {
		return err
	}
	assignee, reporter := t.Assignee(), t.Reporter()
	res, err := tx.ExecContext(ctx, `UPDATE board_tickets SET
		project_id = ?, number = ?, title = ?, body = ?, kind = ?, status = ?, priority = ?, labels = ?, files = ?,
		assignee_kind = ?, assignee_id = ?, assignee_name = ?, reporter_kind = ?, reporter_id = ?, reporter_name = ?,
		blocked = ?, blocked_reason = ?, owner_unread = ?, archived_at = ?, created_at = ?, updated_at = ?
		WHERE id = ?`,
		t.ProjectID(), t.Number(), t.Title(), t.Body(), t.Kind().String(), t.Status().String(), t.Priority().String(), string(labels), files,
		assignee.Kind, assignee.ID, assignee.Name, reporter.Kind, reporter.ID, reporter.Name,
		t.Blocked(), t.BlockedReason(), t.OwnerUnread(), ms(t.ArchivedAt()), ms(t.CreatedAt()), ms(t.UpdatedAt()), t.ID())
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 0 {
		return nil
	}
	var one int
	err = tx.QueryRowContext(ctx, `SELECT 1 FROM board_tickets WHERE id = ?`, t.ID()).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: %s", aggregate.ErrTicketNotFound, t.ID())
	}
	return err
}

// SaveTicket replaces the stored ticket and appends its new activity atomically.
func (r *Repository) SaveTicket(ctx context.Context, t *aggregate.Ticket, acts []entity.TicketActivity) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := updateTicket(ctx, tx, t); err != nil {
		return err
	}
	if err := insertActivities(ctx, tx, t.ID(), acts); err != nil {
		return err
	}
	return tx.Commit()
}

func insertActivities(ctx context.Context, tx *sql.Tx, ticketID string, acts []entity.TicketActivity) error {
	for _, a := range acts {
		if a.TicketID != ticketID {
			return fmt.Errorf("board activity for %s cannot be stored on ticket %s", a.TicketID, ticketID)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO board_activity
			(ticket_id, actor_kind, actor_id, actor_name, kind, field, from_value, to_value, at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			ticketID, a.Actor.Kind, a.Actor.ID, a.Actor.Name, a.Kind.String(), a.Field, a.From, a.To, ms(a.At)); err != nil {
			return err
		}
	}
	return nil
}

func (r *Repository) GetTicket(ctx context.Context, id string) (*aggregate.Ticket, error) {
	t, err := scanTicket(r.db.QueryRowContext(ctx, `SELECT `+ticketCols+` FROM board_tickets t WHERE t.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: %s", aggregate.ErrTicketNotFound, id)
	}
	return t, err
}

func (r *Repository) TicketByNumber(ctx context.Context, projectID string, number int) (*aggregate.Ticket, error) {
	t, err := scanTicket(r.db.QueryRowContext(ctx, `SELECT `+ticketCols+` FROM board_tickets t WHERE t.project_id = ? AND t.number = ?`, projectID, number))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: %s #%d", aggregate.ErrTicketNotFound, projectID, number)
	}
	return t, err
}

func scanTicket(s interface{ Scan(...any) error }) (*aggregate.Ticket, error) {
	var id, projectID, title, body, kind, status, priority, labelsJSON, filesJSON string
	var assigneeKind, assigneeID, assigneeName, reporterKind, reporterID, reporterName string
	var blockedReason string
	var number int
	var blocked, ownerUnread bool
	var archived, created, updated int64
	if err := s.Scan(&id, &projectID, &number, &title, &body, &kind, &status, &priority, &labelsJSON, &filesJSON,
		&assigneeKind, &assigneeID, &assigneeName, &reporterKind, &reporterID, &reporterName,
		&blocked, &blockedReason, &ownerUnread, &archived, &created, &updated); err != nil {
		return nil, err
	}
	var labels []string
	if err := json.Unmarshal([]byte(labelsJSON), &labels); err != nil {
		return nil, fmt.Errorf("ticket %q corrupt labels: %w", id, err)
	}
	files, err := decodeFiles(filesJSON)
	if err != nil {
		return nil, fmt.Errorf("ticket %q corrupt files: %w", id, err)
	}
	kindValue, ok := enum.ParseTicketKind(kind)
	if !ok {
		return nil, fmt.Errorf("ticket %q corrupt kind %q", id, kind)
	}
	statusValue, ok := enum.ParseTicketStatus(status)
	if !ok {
		return nil, fmt.Errorf("ticket %q corrupt status %q", id, status)
	}
	priorityValue, ok := enum.ParseTicketPriority(priority)
	if !ok {
		return nil, fmt.Errorf("ticket %q corrupt priority %q", id, priority)
	}
	reporter := valueobject.BoardActor{Kind: reporterKind, ID: reporterID, Name: reporterName}
	t, err := aggregate.NewTicket(id, projectID, title, body, kindValue, priorityValue, reporter, at(created))
	if err != nil {
		return nil, fmt.Errorf("ticket %q corrupt: %w", id, err)
	}
	assignee := valueobject.BoardActor{Kind: assigneeKind, ID: assigneeID, Name: assigneeName}
	t.SetNumber(number)
	t.SetStored(statusValue, labels, files, assignee, blocked, blockedReason, ownerUnread, at(archived), at(created), at(updated))
	return t, nil
}

// ListTickets runs the filter once for the page and once for the total. The
// full-text alternatives are OR-ed; every other filter is an AND.
func (r *Repository) ListTickets(ctx context.Context, f drepo.TicketFilter) ([]aggregate.Ticket, int, error) {
	if strings.TrimSpace(f.ProjectID) == "" {
		return nil, 0, errors.New("board list needs a project id")
	}
	// A query that is exactly a ticket ref resolves that one ticket,
	// whatever the other filters say — archived included.
	if number, ok := drepo.TicketQueryRef(f.Query); ok {
		return r.ticketPage(ctx, "t.project_id = ? AND t.number = ?", []any{f.ProjectID, number}, nil, "t.seq ASC", f)
	}
	where := []string{"t.project_id = ?"}
	args := []any{f.ProjectID}
	if f.Archived {
		where = append(where, "t.archived_at <> 0")
	} else {
		where = append(where, "t.archived_at = 0")
	}
	if f.Unread {
		where = append(where, "t.owner_unread <> 0")
	}
	if f.Blocked {
		// Effective blocked: the manual flag or a blocker link whose ticket is
		// still not done. Completed blockers keep their rows but stop matching.
		where = append(where, `(t.blocked <> 0 OR EXISTS (
			SELECT 1 FROM board_ticket_blockers bb
			JOIN board_tickets bt ON bt.id = bb.blocker_ticket_id
			WHERE bb.blocked_ticket_id = t.id AND bt.status <> 'done'))`)
	}
	if len(f.Status) > 0 {
		where = append(where, "t.status IN ("+marks(len(f.Status))+")")
		for _, v := range f.Status {
			args = append(args, v.String())
		}
	}
	if len(f.Kind) > 0 {
		where = append(where, "t.kind IN ("+marks(len(f.Kind))+")")
		for _, v := range f.Kind {
			args = append(args, v.String())
		}
	}
	if len(f.Priority) > 0 {
		where = append(where, "t.priority IN ("+marks(len(f.Priority))+")")
		for _, v := range f.Priority {
			args = append(args, v.String())
		}
	}
	if label := strings.TrimSpace(f.Label); label != "" {
		where = append(where, `EXISTS (SELECT 1 FROM json_each(t.labels) je WHERE je.value = ?)`)
		args = append(args, label)
	}
	switch f.Assignee {
	case "":
	case "owner":
		where = append(where, "t.assignee_kind = 'owner'")
	case "none":
		where = append(where, "t.assignee_kind = ''")
	default:
		where = append(where, "t.assignee_kind = 'thread' AND t.assignee_id = ?")
		args = append(args, f.Assignee)
	}
	if strings.TrimSpace(f.Query) != "" {
		match := ftsQuery(f.Query)
		number, numeric := queryNumber(f.Query)
		var alternatives []string
		if match != "" {
			alternatives = append(alternatives,
				`t.seq IN (SELECT rowid FROM board_tickets_fts WHERE board_tickets_fts MATCH ?)`,
				`EXISTS (SELECT 1 FROM board_comments bc WHERE bc.ticket_id = t.id AND bc.seq IN (SELECT rowid FROM board_comments_fts WHERE board_comments_fts MATCH ?))`)
			args = append(args, match, match)
		}
		if numeric {
			alternatives = append(alternatives, "t.number = ?")
			args = append(args, number)
		}
		if len(alternatives) > 0 {
			where = append(where, "("+strings.Join(alternatives, " OR ")+")")
		}
	}
	whereSQL := strings.Join(where, " AND ")

	order := ""
	switch f.Sort {
	case "", "updated":
		order = "t.updated_at DESC, t.seq DESC"
	case "created":
		order = "t.created_at DESC, t.seq DESC"
	case "priority":
		order = `CASE t.priority WHEN 'urgent' THEN 0 WHEN 'high' THEN 1 WHEN 'medium' THEN 2 ELSE 3 END, t.updated_at DESC, t.seq DESC`
	case "number":
		order = "t.number ASC, t.seq ASC"
	default:
		return nil, 0, fmt.Errorf("unknown board sort %q", f.Sort)
	}
	// A numeric token in a word query ranks the ticket with that number
	// first; the rest keeps the sort order.
	var rankArgs []any
	if nums := drepo.TicketQueryNumbers(f.Query); len(nums) > 0 {
		order = "CASE WHEN t.number IN (" + marks(len(nums)) + ") THEN 0 ELSE 1 END, " + order
		for _, n := range nums {
			rankArgs = append(rankArgs, n)
		}
	}
	return r.ticketPage(ctx, whereSQL, args, rankArgs, order, f)
}

// ticketPage answers one filtered page: the count over the whole match set
// and the ordered, limited rows. rankArgs binds the ORDER BY placeholders,
// which follow the WHERE ones in the statement.
func (r *Repository) ticketPage(ctx context.Context, whereSQL string, args, rankArgs []any, order string, f drepo.TicketFilter) ([]aggregate.Ticket, int, error) {
	var total int
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM board_tickets t WHERE `+whereSQL, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	offset := max(f.Offset, 0)
	queryArgs := make([]any, 0, len(args)+len(rankArgs)+2)
	queryArgs = append(queryArgs, args...)
	queryArgs = append(queryArgs, rankArgs...)
	queryArgs = append(queryArgs, limit, offset)
	rows, err := r.db.QueryContext(ctx, `SELECT `+ticketCols+` FROM board_tickets t WHERE `+whereSQL+` ORDER BY `+order+` LIMIT ? OFFSET ?`, queryArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := make([]aggregate.Ticket, 0, min(limit, total))
	for rows.Next() {
		t, err := scanTicket(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, *t)
	}
	return out, total, rows.Err()
}

func (r *Repository) Counts(ctx context.Context, projectID string) (drepo.TicketCounts, error) {
	var out drepo.TicketCounts
	err := r.db.QueryRowContext(ctx, `SELECT
		COALESCE(SUM(CASE WHEN archived_at = 0 THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN archived_at <> 0 THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN archived_at = 0 AND owner_unread <> 0 THEN 1 ELSE 0 END), 0)
		FROM board_tickets WHERE project_id = ?`, projectID).Scan(&out.Live, &out.Archived, &out.Unread)
	if err != nil {
		return out, err
	}
	out.ByStatus = map[enum.TicketStatus]int{}
	rows, err := r.db.QueryContext(ctx, `SELECT status, COUNT(*) FROM board_tickets WHERE project_id = ? AND archived_at = 0 GROUP BY status`, projectID)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		var n int
		if err := rows.Scan(&raw, &n); err != nil {
			return out, err
		}
		status, ok := enum.ParseTicketStatus(raw)
		if !ok {
			return out, fmt.Errorf("project %q corrupt ticket status %q", projectID, raw)
		}
		out.ByStatus[status] = n
	}
	return out, rows.Err()
}

// AddComment commits the comment, the ticket touch, and its activity together.
func (r *Repository) AddComment(ctx context.Context, t *aggregate.Ticket, c *entity.TicketComment, act entity.TicketActivity) error {
	if c.TicketID() != t.ID() {
		return fmt.Errorf("comment %s belongs to %s, not ticket %s", c.ID(), c.TicketID(), t.ID())
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	files, err := encodeFiles(c.Files())
	if err != nil {
		return err
	}
	author := c.Author()
	if _, err := tx.ExecContext(ctx, `INSERT INTO board_comments
		(id, ticket_id, author_kind, author_id, author_name, body, files, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		c.ID(), c.TicketID(), author.Kind, author.ID, author.Name, c.Body(), files, ms(c.CreatedAt())); err != nil {
		return err
	}
	if err := updateTicket(ctx, tx, t); err != nil {
		return err
	}
	if err := insertActivities(ctx, tx, t.ID(), []entity.TicketActivity{act}); err != nil {
		return err
	}
	return tx.Commit()
}

func (r *Repository) Comments(ctx context.Context, ticketID string, after int64, limit int) ([]entity.TicketComment, drepo.BoardPage, error) {
	var page drepo.BoardPage
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM board_comments WHERE ticket_id = ?`, ticketID).Scan(&page.Total); err != nil {
		return nil, page, err
	}
	query := `SELECT seq, id, ticket_id, author_kind, author_id, author_name, body, files, created_at
		FROM board_comments WHERE ticket_id = ? AND seq > ? ORDER BY seq ASC`
	args := []any{ticketID, after}
	if limit > 0 {
		query += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, page, err
	}
	defer rows.Close()
	var out []entity.TicketComment
	for rows.Next() {
		c, err := scanComment(rows)
		if err != nil {
			return nil, page, err
		}
		out = append(out, *c)
	}
	if err := rows.Err(); err != nil {
		return nil, page, err
	}
	if n := len(out); n > 0 {
		if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM board_comments WHERE ticket_id = ? AND seq > ?`, ticketID, out[n-1].Seq()).Scan(&page.Remaining); err != nil {
			return nil, page, err
		}
	}
	return out, page, nil
}

func (r *Repository) CommentsBefore(ctx context.Context, ticketID string, before int64, limit int) ([]entity.TicketComment, drepo.BoardPage, error) {
	var page drepo.BoardPage
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM board_comments WHERE ticket_id = ?`, ticketID).Scan(&page.Total); err != nil {
		return nil, page, err
	}
	query := `SELECT seq, id, ticket_id, author_kind, author_id, author_name, body, files, created_at
		FROM board_comments WHERE ticket_id = ?`
	args := []any{ticketID}
	if before > 0 {
		query += ` AND seq < ?`
		args = append(args, before)
	}
	query += ` ORDER BY seq DESC`
	if limit > 0 {
		query += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, page, err
	}
	defer rows.Close()
	var out []entity.TicketComment
	for rows.Next() {
		c, err := scanComment(rows)
		if err != nil {
			return nil, page, err
		}
		out = append(out, *c)
	}
	if err := rows.Err(); err != nil {
		return nil, page, err
	}
	// The window asked newest-first; the page answers oldest first.
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	if n := len(out); n > 0 {
		if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM board_comments WHERE ticket_id = ? AND seq < ?`, ticketID, out[0].Seq()).Scan(&page.Remaining); err != nil {
			return nil, page, err
		}
	}
	return out, page, nil
}

func scanComment(s interface{ Scan(...any) error }) (*entity.TicketComment, error) {
	var seq, created int64
	var id, ticketID, authorKind, authorID, authorName, body, filesJSON string
	if err := s.Scan(&seq, &id, &ticketID, &authorKind, &authorID, &authorName, &body, &filesJSON, &created); err != nil {
		return nil, err
	}
	files, err := decodeFiles(filesJSON)
	if err != nil {
		return nil, fmt.Errorf("comment %q corrupt files: %w", id, err)
	}
	author := valueobject.BoardActor{Kind: authorKind, ID: authorID, Name: authorName}
	c, err := entity.NewTicketComment(id, ticketID, author, body, files, at(created))
	if err != nil {
		return nil, fmt.Errorf("comment %q corrupt: %w", id, err)
	}
	c.SetSeq(seq)
	return c, nil
}

// GetComment reads one comment of the ticket. A comment id that belongs to
// another ticket matches nothing, so wrong-ticket reads as not found.
func (r *Repository) GetComment(ctx context.Context, ticketID, commentID string) (*entity.TicketComment, error) {
	c, err := scanComment(r.db.QueryRowContext(ctx, `SELECT seq, id, ticket_id, author_kind, author_id, author_name, body, files, created_at
		FROM board_comments WHERE ticket_id = ? AND id = ?`, ticketID, commentID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: %s", entity.ErrTicketCommentNotFound, commentID)
	}
	return c, err
}

// SaveComment replaces only the body column: seq, author, files, and
// created_at stay as stored, and the body's FTS triggers keep the index in
// step.
func (r *Repository) SaveComment(ctx context.Context, c *entity.TicketComment) error {
	res, err := r.db.ExecContext(ctx, `UPDATE board_comments SET body = ? WHERE ticket_id = ? AND id = ?`,
		c.Body(), c.TicketID(), c.ID())
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: %s", entity.ErrTicketCommentNotFound, c.ID())
	}
	return nil
}

// DeleteComment removes one comment row; the delete trigger drops its FTS
// entries. Missing and wrong-ticket ids answer ErrTicketCommentNotFound.
func (r *Repository) DeleteComment(ctx context.Context, ticketID, commentID string) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM board_comments WHERE ticket_id = ? AND id = ?`, ticketID, commentID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: %s", entity.ErrTicketCommentNotFound, commentID)
	}
	return nil
}

func (r *Repository) Activity(ctx context.Context, ticketID string, before int64, limit int) ([]entity.TicketActivity, drepo.BoardPage, error) {
	var page drepo.BoardPage
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM board_activity WHERE ticket_id = ?`, ticketID).Scan(&page.Total); err != nil {
		return nil, page, err
	}
	query := `SELECT seq, ticket_id, actor_kind, actor_id, actor_name, kind, field, from_value, to_value, at
		FROM board_activity WHERE ticket_id = ?`
	args := []any{ticketID}
	if before > 0 {
		query += ` AND seq < ?`
		args = append(args, before)
	}
	query += ` ORDER BY seq DESC`
	if limit > 0 {
		query += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, page, err
	}
	defer rows.Close()
	var out []entity.TicketActivity
	for rows.Next() {
		var a entity.TicketActivity
		var kind string
		var atMS int64
		if err := rows.Scan(&a.Seq, &a.TicketID, &a.Actor.Kind, &a.Actor.ID, &a.Actor.Name, &kind, &a.Field, &a.From, &a.To, &atMS); err != nil {
			return nil, page, err
		}
		kindValue, ok := enum.ParseTicketActivityKind(kind)
		if !ok {
			return nil, page, fmt.Errorf("ticket %q corrupt activity kind %q", ticketID, kind)
		}
		a.Kind, a.At = kindValue, at(atMS)
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, page, err
	}
	if n := len(out); n > 0 {
		if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM board_activity WHERE ticket_id = ? AND seq < ?`, ticketID, out[n-1].Seq).Scan(&page.Remaining); err != nil {
			return nil, page, err
		}
	}
	return out, page, nil
}

// DeleteTicket removes every row of one ticket and returns the stored files
// its description and comments referenced so the caller can remove their
// bytes too.
func (r *Repository) DeleteTicket(ctx context.Context, id string) ([]string, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	fileIDs, err := storedFileIDs(ctx, tx, `SELECT files FROM board_tickets WHERE id = ?
		UNION ALL SELECT files FROM board_comments WHERE ticket_id = ?`, id, id)
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM board_ticket_blockers WHERE blocked_ticket_id = ? OR blocker_ticket_id = ?`, id, id); err != nil {
		return nil, err
	}
	for _, stmt := range []string{
		`DELETE FROM board_comments WHERE ticket_id = ?`,
		`DELETE FROM board_activity WHERE ticket_id = ?`,
		`DELETE FROM board_watches WHERE ticket_id = ?`,
	} {
		if _, err := tx.ExecContext(ctx, stmt, id); err != nil {
			return nil, err
		}
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM board_tickets WHERE id = ?`, id)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, fmt.Errorf("%w: %s", aggregate.ErrTicketNotFound, id)
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return fileIDs, nil
}

// MarkProjectDeleted records a recoverable project deletion without touching
// tickets, so a restore can bring the board back under the same project id.
func (r *Repository) MarkProjectDeleted(ctx context.Context, projectID string, at time.Time) error {
	_, err := r.db.ExecContext(ctx, `INSERT INTO board_counters (project_id, next, deleted_at) VALUES (?, 1, ?)
		ON CONFLICT (project_id) DO UPDATE SET deleted_at = CASE WHEN board_counters.deleted_at = 0 THEN excluded.deleted_at ELSE board_counters.deleted_at END`,
		projectID, ms(at))
	return err
}

// RestoreProject clears the deletion marker, keeping tickets and numbers.
func (r *Repository) RestoreProject(ctx context.Context, projectID string) error {
	_, err := r.db.ExecContext(ctx, `UPDATE board_counters SET deleted_at = 0 WHERE project_id = ?`, projectID)
	return err
}

// ProjectDeletedAt answers the project's deletion marker. A missing counter
// means the project board was never used and is not marked deleted.
func (r *Repository) ProjectDeletedAt(ctx context.Context, projectID string) (time.Time, bool, error) {
	var raw int64
	err := r.db.QueryRowContext(ctx, `SELECT deleted_at FROM board_counters WHERE project_id = ?`, projectID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) || err == nil && raw == 0 {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, err
	}
	return at(raw), true, nil
}

// PurgeDeletedProjects permanently removes boards whose deletion marker is
// older than before, including their counters, and returns every stored file
// their tickets and comments referenced.
func (r *Repository) PurgeDeletedProjects(ctx context.Context, before time.Time) ([]string, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT project_id FROM board_counters WHERE deleted_at > 0 AND deleted_at < ? ORDER BY project_id`, ms(before))
	if err != nil {
		return nil, err
	}
	var projects []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		projects = append(projects, id)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var fileIDs []string
	for _, projectID := range projects {
		ids, err := deleteProjectTx(ctx, tx, projectID)
		if err != nil {
			return nil, err
		}
		fileIDs = append(fileIDs, ids...)
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return fileIDs, nil
}

func deleteProjectTx(ctx context.Context, tx *sql.Tx, projectID string) ([]string, error) {
	ticketMatch := `ticket_id IN (SELECT id FROM board_tickets WHERE project_id = ?)`
	fileIDs, err := storedFileIDs(ctx, tx, `SELECT files FROM board_tickets WHERE project_id = ?
		UNION ALL SELECT files FROM board_comments WHERE `+ticketMatch, projectID, projectID)
	if err != nil {
		return nil, err
	}
	linkMatch := `blocked_ticket_id IN (SELECT id FROM board_tickets WHERE project_id = ?)
		OR blocker_ticket_id IN (SELECT id FROM board_tickets WHERE project_id = ?)`
	if _, err := tx.ExecContext(ctx, `DELETE FROM board_ticket_blockers WHERE `+linkMatch, projectID, projectID); err != nil {
		return nil, err
	}
	for _, stmt := range []string{
		`DELETE FROM board_comments WHERE ` + ticketMatch,
		`DELETE FROM board_activity WHERE ` + ticketMatch,
		`DELETE FROM board_watches WHERE ` + ticketMatch,
	} {
		if _, err := tx.ExecContext(ctx, stmt, projectID); err != nil {
			return nil, err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM board_tickets WHERE project_id = ?`, projectID); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM board_counters WHERE project_id = ?`, projectID); err != nil {
		return nil, err
	}
	return fileIDs, nil
}

// storedFileIDs reads every stored-file id out of the JSON file arrays query
// selects — ticket rows and comment rows keep the same shape.
func storedFileIDs(ctx context.Context, tx *sql.Tx, query string, args ...any) ([]string, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		files, err := decodeFiles(raw)
		if err != nil {
			return nil, err
		}
		for _, f := range files {
			out = append(out, f.ID)
		}
	}
	return out, rows.Err()
}

func (r *Repository) Watch(ctx context.Context, ticketID, convID string, now time.Time) error {
	_, err := r.db.ExecContext(ctx, `INSERT OR IGNORE INTO board_watches (ticket_id, conversation_id, created_at) VALUES (?, ?, ?)`,
		ticketID, convID, ms(now))
	return err
}

func (r *Repository) Unwatch(ctx context.Context, ticketID, convID string) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM board_watches WHERE ticket_id = ? AND conversation_id = ?`, ticketID, convID)
	return err
}

func (r *Repository) Watchers(ctx context.Context, ticketID string) ([]string, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT conversation_id FROM board_watches WHERE ticket_id = ? ORDER BY created_at, conversation_id`, ticketID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanStrings(rows)
}

func (r *Repository) Watching(ctx context.Context, convID string) ([]string, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT ticket_id FROM board_watches WHERE conversation_id = ? ORDER BY created_at, ticket_id`, convID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanStrings(rows)
}

// ForgetConversation atomically drops every watch of a deleted thread and
// clears its assignee claim on the tickets whose status is in
// unassignStatuses, answering which tickets lost the claim. Statuses,
// activity, and reporter snapshots are never rewritten.
func (r *Repository) ForgetConversation(ctx context.Context, convID string, unassignStatuses []enum.TicketStatus) ([]drepo.TicketLocation, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var cleared []drepo.TicketLocation
	if len(unassignStatuses) > 0 {
		args := make([]any, 0, len(unassignStatuses)+1)
		args = append(args, convID)
		for _, status := range unassignStatuses {
			args = append(args, status.String())
		}
		rows, err := tx.QueryContext(ctx, `UPDATE board_tickets
			SET assignee_kind = '', assignee_id = '', assignee_name = ''
			WHERE assignee_kind = 'thread' AND assignee_id = ? AND status IN (`+marks(len(unassignStatuses))+`)
			RETURNING id, project_id`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var loc drepo.TicketLocation
			if err := rows.Scan(&loc.TicketID, &loc.ProjectID); err != nil {
				rows.Close()
				return nil, err
			}
			cleared = append(cleared, loc)
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM board_watches WHERE conversation_id = ?`, convID); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return cleared, nil
}

// linkCols resolves one link row into the display fields of the ticket on
// the other side: blk is the ticket the edge points at (or, for the reverse
// read, the waiting ticket).
const linkCols = `blk.id, blk.number, blk.title, blk.status, blk.project_id`

func scanBlockerRef(s interface{ Scan(...any) error }) (aggregate.BlockerRef, error) {
	var b aggregate.BlockerRef
	var status string
	if err := s.Scan(&b.ID, &b.Number, &b.Title, &status, &b.ProjectID); err != nil {
		return b, err
	}
	parsed, ok := enum.ParseTicketStatus(status)
	if !ok {
		return b, fmt.Errorf("ticket %q corrupt status %q", b.ID, status)
	}
	b.Status = parsed
	return b, nil
}

// linkQuery is the shared join: b is the link row, blk the ticket it resolves
// to. side selects which endpoint blk stands for.
func linkQuery(side string) string {
	if side == "blockers" {
		return `SELECT ` + linkCols + ` FROM board_ticket_blockers b
			JOIN board_tickets blk ON blk.id = b.blocker_ticket_id
			WHERE b.blocked_ticket_id = ? ORDER BY blk.number`
	}
	return `SELECT ` + linkCols + ` FROM board_ticket_blockers b
		JOIN board_tickets blk ON blk.id = b.blocked_ticket_id
		WHERE b.blocker_ticket_id = ? ORDER BY blk.number`
}

func (r *Repository) links(ctx context.Context, query string, ticketID string) ([]aggregate.BlockerRef, error) {
	rows, err := r.db.QueryContext(ctx, query, ticketID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []aggregate.BlockerRef
	for rows.Next() {
		b, err := scanBlockerRef(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// Blockers returns every blocked-by link of the ticket resolved for display,
// whatever the blocker's status.
func (r *Repository) Blockers(ctx context.Context, ticketID string) ([]aggregate.BlockerRef, error) {
	return r.links(ctx, linkQuery("blockers"), ticketID)
}

// Blocking returns the tickets waiting on this one — the reverse links.
func (r *Repository) Blocking(ctx context.Context, ticketID string) ([]aggregate.BlockerRef, error) {
	return r.links(ctx, linkQuery("blocking"), ticketID)
}

// TicketLinks batch-reads every link touching the project's tickets,
// grouped by the waiting ticket's id and by the blocker's id.
func (r *Repository) TicketLinks(ctx context.Context, projectID string) (map[string][]aggregate.BlockerRef, map[string][]aggregate.BlockerRef, error) {
	waiting := map[string][]aggregate.BlockerRef{}
	blocking := map[string][]aggregate.BlockerRef{}
	const waitingQuery = `SELECT b.blocked_ticket_id, ` + linkCols + ` FROM board_ticket_blockers b
		JOIN board_tickets w ON w.id = b.blocked_ticket_id
		JOIN board_tickets blk ON blk.id = b.blocker_ticket_id
		WHERE w.project_id = ? ORDER BY blk.number`
	// blockingQuery keys by the blocker and resolves the waiting ticket —
	// the edge's other endpoint — filtered to blockers in this project.
	const blockingQuery = `SELECT b.blocker_ticket_id, ` + linkCols + ` FROM board_ticket_blockers b
		JOIN board_tickets blk ON blk.id = b.blocked_ticket_id
		JOIN board_tickets w ON w.id = b.blocker_ticket_id
		WHERE w.project_id = ? ORDER BY blk.number`
	for _, q := range []struct {
		query string
		into  map[string][]aggregate.BlockerRef
	}{{waitingQuery, waiting}, {blockingQuery, blocking}} {
		rows, err := r.db.QueryContext(ctx, q.query, projectID)
		if err != nil {
			return nil, nil, err
		}
		for rows.Next() {
			var owner string
			var b aggregate.BlockerRef
			var status string
			if err := rows.Scan(&owner, &b.ID, &b.Number, &b.Title, &status, &b.ProjectID); err != nil {
				rows.Close()
				return nil, nil, err
			}
			parsed, ok := enum.ParseTicketStatus(status)
			if !ok {
				rows.Close()
				return nil, nil, fmt.Errorf("ticket %q corrupt status %q", b.ID, status)
			}
			b.Status = parsed
			q.into[owner] = append(q.into[owner], b)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, nil, err
		}
		rows.Close()
	}
	return waiting, blocking, nil
}

func replaceBlockersTx(ctx context.Context, tx *sql.Tx, ticketID string, blockerIDs []string, by valueobject.BoardActor, now time.Time) error {
	if len(blockerIDs) == 0 {
		_, err := tx.ExecContext(ctx, `DELETE FROM board_ticket_blockers WHERE blocked_ticket_id = ?`, ticketID)
		return err
	}
	keep := make([]string, len(blockerIDs))
	for i := range blockerIDs {
		keep[i] = "?"
	}
	args := append([]any{ticketID}, stringsToAnys(blockerIDs)...)
	if _, err := tx.ExecContext(ctx, `DELETE FROM board_ticket_blockers
		WHERE blocked_ticket_id = ? AND blocker_ticket_id NOT IN (`+strings.Join(keep, ",")+`)`, args...); err != nil {
		return err
	}
	for _, id := range blockerIDs {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO board_ticket_blockers
			(blocked_ticket_id, blocker_ticket_id, created_by_kind, created_by_id, created_by_name, created_at)
			VALUES (?, ?, ?, ?, ?, ?)`,
			ticketID, id, by.Kind, by.ID, by.Name, ms(now)); err != nil {
			return err
		}
	}
	return nil
}

func stringsToAnys(in []string) []any {
	out := make([]any, len(in))
	for i, v := range in {
		out[i] = v
	}
	return out
}

// SaveTicketBlockers stores the ticket, its activities, and its blocked-by
// set in one transaction so a link change and its activity line commit
// together. blockerIDs nil leaves the link set untouched.
func (r *Repository) SaveTicketBlockers(ctx context.Context, t *aggregate.Ticket, acts []entity.TicketActivity, blockerIDs []string, by valueobject.BoardActor, now time.Time) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := updateTicket(ctx, tx, t); err != nil {
		return err
	}
	if err := insertActivities(ctx, tx, t.ID(), acts); err != nil {
		return err
	}
	if blockerIDs != nil {
		if err := replaceBlockersTx(ctx, tx, t.ID(), blockerIDs, by, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func scanStrings(rows *sql.Rows) ([]string, error) {
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

type storedFile struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	MediaType string `json:"mediaType"`
	SHA256    string `json:"sha256"`
	Size      int64  `json:"size"`
}

func encodeFiles(files []entity.TicketFile) (string, error) {
	out := make([]storedFile, len(files))
	for i, f := range files {
		out[i] = storedFile{ID: f.ID, Name: f.Name, MediaType: f.MediaType, SHA256: f.SHA256, Size: f.Size}
	}
	raw, err := json.Marshal(out)
	return string(raw), err
}

func decodeFiles(raw string) ([]entity.TicketFile, error) {
	var stored []storedFile
	if err := json.Unmarshal([]byte(raw), &stored); err != nil {
		return nil, err
	}
	out := make([]entity.TicketFile, len(stored))
	for i, f := range stored {
		out[i] = entity.TicketFile{ID: f.ID, Name: f.Name, MediaType: f.MediaType, SHA256: f.SHA256, Size: f.Size}
	}
	return out, nil
}

// ftsQuery turns free text into an AND-ed FTS5 prefix query: every quoted
// term must match. Words are letters and digits only, so caller text cannot
// become FTS5 syntax.
func ftsQuery(q string) string {
	words := strings.FieldsFunc(strings.ToLower(q), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	terms := make([]string, 0, len(words))
	seen := map[string]bool{}
	for _, w := range words {
		if seen[w] || len(terms) == 32 {
			continue
		}
		seen[w] = true
		terms = append(terms, `"`+w+`"*`)
	}
	return strings.Join(terms, " ")
}

func queryNumber(q string) (int, bool) {
	q = strings.TrimSpace(q)
	q = strings.TrimPrefix(q, "#")
	if q == "" || strings.IndexFunc(q, unicode.IsSpace) >= 0 {
		return 0, false
	}
	for _, r := range q {
		if !unicode.IsDigit(r) {
			return 0, false
		}
	}
	n, err := strconv.Atoi(q)
	return n, err == nil && n > 0
}

func marks(n int) string {
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

func ms(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

func at(v int64) time.Time {
	if v == 0 {
		return time.Time{}
	}
	return time.UnixMilli(v)
}
