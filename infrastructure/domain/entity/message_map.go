package entity

import (
	"encoding/json"
	"slices"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// MapAttachmentReferences returns a copy of the message with every
// attachment reference passed through fn: the message's own attachments,
// the files a reply sent to a chat, each tool call's output attachments,
// the uploads a steer part carried, and the file a media part records.
// The receiver is never mutated — slices are cloned before they are
// rewritten — and history order is preserved. fn sees each attachment by
// value; whatever it returns is stored as-is, so the caller owns validity.
func (m Message) MapAttachmentReferences(fn func(valueobject.Attachment) valueobject.Attachment) Message {
	if fn == nil {
		return m
	}
	out := m.clone()
	if len(m.attachments) > 0 {
		out.attachments = make([]valueobject.Attachment, len(m.attachments))
		for i, a := range m.attachments {
			out.attachments[i] = fn(a)
		}
	}
	if len(m.sentFiles) > 0 {
		out.sentFiles = make([]valueobject.Attachment, len(m.sentFiles))
		for i, a := range m.sentFiles {
			out.sentFiles[i] = fn(a)
		}
	}
	if len(m.toolCalls) > 0 {
		out.toolCalls = slices.Clone(m.toolCalls)
		for i := range out.toolCalls {
			atts := out.toolCalls[i].OutputAttachments()
			if len(atts) == 0 {
				continue
			}
			mapped := make([]valueobject.Attachment, len(atts))
			for j, a := range atts {
				mapped[j] = fn(a)
			}
			out.toolCalls[i].SetOutputAttachments(mapped)
		}
	}
	if len(m.parts) > 0 {
		out.parts = make([]MessagePart, len(m.parts))
		for i, p := range m.parts {
			np := p
			if len(p.SteerAttachments) > 0 {
				np.SteerAttachments = make([]valueobject.Attachment, len(p.SteerAttachments))
				for j, a := range p.SteerAttachments {
					np.SteerAttachments[j] = fn(a)
				}
			}
			if p.Kind == MessagePartMedia {
				if a, ok := p.Media(); ok {
					mapped := fn(a)
					if raw, err := json.Marshal(mediaPartRecord{
						URI: mapped.URI(), MediaType: mapped.MediaType(),
						Name: mapped.Name(), SHA256: mapped.SHA256(),
					}); err == nil {
						np.Text = string(raw)
					}
				}
			}
			out.parts[i] = np
		}
	}
	return out
}
