package entity

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// ErrTicketCommentNotFound is a comment id that matches no row of its
// ticket — unknown, or belonging to another ticket.
var ErrTicketCommentNotFound = errors.New("ticket comment not found")

const (
	// MaxCommentBody bounds one comment body in bytes.
	MaxCommentBody = 65536
	// MaxCommentFiles bounds how many attachments one comment carries.
	MaxCommentFiles = 10
	// MaxTicketFileBytes bounds one attachment before storage.
	MaxTicketFileBytes = 25 << 20
)

// TicketFile is one attachment stored for a ticket's description or for a
// comment. ID names the object in the upload store; SHA256 pins the bytes it
// had when attached.
type TicketFile struct {
	ID        string
	Name      string
	MediaType string
	SHA256    string
	Size      int64
}

// TicketComment is one comment on a ticket. A comment may be evidence alone:
// files without text are still a comment.
type TicketComment struct {
	id        string
	ticketID  string
	author    valueobject.BoardActor
	body      string
	files     []TicketFile
	createdAt time.Time
	seq       int64
}

// NewTicketComment builds a comment. An empty id mints one. The body is
// trimmed; either text or at least one file is required.
func NewTicketComment(id, ticketID string, author valueobject.BoardActor, body string, files []TicketFile, now time.Time) (*TicketComment, error) {
	vo, err := valueobject.NewID("cm", id)
	if err != nil {
		return nil, err
	}
	if err := valueobject.ValidID(ticketID); err != nil {
		return nil, fmt.Errorf("comment ticket id: %w", err)
	}
	if author.IsZero() {
		return nil, errors.New("a ticket comment needs an author")
	}
	body = strings.TrimSpace(body)
	if len(body) > MaxCommentBody {
		return nil, fmt.Errorf("a ticket comment body is at most %d bytes", MaxCommentBody)
	}
	if len(files) > MaxCommentFiles {
		return nil, fmt.Errorf("a ticket comment carries at most %d files", MaxCommentFiles)
	}
	if err := ValidTicketFiles(files); err != nil {
		return nil, err
	}
	if body == "" && len(files) == 0 {
		return nil, errors.New("a ticket comment needs text or at least one file")
	}
	return &TicketComment{id: vo.String(), ticketID: ticketID, author: author, body: body, files: files, createdAt: now}, nil
}

// EditBody replaces the comment's text under the body rules
// NewTicketComment applies: trimmed, bounded, and empty only while files
// remain. Attachments and every other field are preserved.
func (c *TicketComment) EditBody(body string) error {
	body = strings.TrimSpace(body)
	if len(body) > MaxCommentBody {
		return fmt.Errorf("a ticket comment body is at most %d bytes", MaxCommentBody)
	}
	if body == "" && len(c.files) == 0 {
		return errors.New("a ticket comment needs text or at least one file")
	}
	c.body = body
	return nil
}

// ValidTicketFiles checks the stored records of attachments — a ticket's or a
// comment's: each names its stored object and fits the per-file cap.
func ValidTicketFiles(files []TicketFile) error {
	for i, f := range files {
		if strings.TrimSpace(f.ID) == "" {
			return fmt.Errorf("file %d has no stored file id", i+1)
		}
		if f.Size < 0 || f.Size > MaxTicketFileBytes {
			return fmt.Errorf("file %q is over the %d MiB limit", f.Name, MaxTicketFileBytes/(1<<20))
		}
	}
	return nil
}

func (c TicketComment) ID() string                     { return c.id }
func (c TicketComment) TicketID() string               { return c.ticketID }
func (c TicketComment) Author() valueobject.BoardActor { return c.author }
func (c TicketComment) Body() string                   { return c.body }
func (c TicketComment) Files() []TicketFile            { return c.files }
func (c TicketComment) CreatedAt() time.Time           { return c.createdAt }

// Seq is the storage row's sequence — the paging cursor comment pages hand
// back. Repository hydration only; zero on a comment the domain just made.
func (c TicketComment) Seq() int64 { return c.seq }

// SetSeq restores the persisted row sequence. Repository hydration only.
func (c *TicketComment) SetSeq(v int64) { c.seq = v }
