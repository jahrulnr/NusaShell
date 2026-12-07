package entity

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

const (
	// MaxCommentBody bounds one comment body in bytes.
	MaxCommentBody = 65536
	// MaxCommentFiles bounds how many attachments one comment carries.
	MaxCommentFiles = 10
	// MaxTicketFileBytes bounds one attachment before storage.
	MaxTicketFileBytes = 25 << 20
)

// TicketFile is one attachment stored for a comment. ID names the object in
// the upload store; SHA256 pins the bytes it had when attached.
type TicketFile struct {
	ID        string
	Name      string
	MediaType string
	SHA256    string
	Size      int64
}

// TicketComment is one comment on a ticket. Attachments live only here, so
// evidence without text is still a comment.
type TicketComment struct {
	id        string
	ticketID  string
	author    valueobject.BoardActor
	body      string
	files     []TicketFile
	createdAt time.Time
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
	for i, f := range files {
		if strings.TrimSpace(f.ID) == "" {
			return nil, fmt.Errorf("comment file %d has no stored file id", i+1)
		}
		if f.Size < 0 || f.Size > MaxTicketFileBytes {
			return nil, fmt.Errorf("comment file %q is over the %d MiB limit", f.Name, MaxTicketFileBytes/(1<<20))
		}
	}
	if body == "" && len(files) == 0 {
		return nil, errors.New("a ticket comment needs text or at least one file")
	}
	return &TicketComment{id: vo.String(), ticketID: ticketID, author: author, body: body, files: files, createdAt: now}, nil
}

func (c TicketComment) ID() string                     { return c.id }
func (c TicketComment) TicketID() string               { return c.ticketID }
func (c TicketComment) Author() valueobject.BoardActor { return c.author }
func (c TicketComment) Body() string                   { return c.body }
func (c TicketComment) Files() []TicketFile            { return c.files }
func (c TicketComment) CreatedAt() time.Time           { return c.createdAt }
