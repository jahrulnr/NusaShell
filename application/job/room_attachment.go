package job

import (
	"context"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// roomAttachmentReader is the turn-scoped dservice.RoomAttachmentReader a
// permitted channel turn binds for its file tools: it answers the exact
// stored bytes of an upload the room's own history references, and
// nothing else. Room membership is the whole authorization — the upload
// store is owner-scoped, so an attachment counts only when this room's
// live messages or steers, or its sealed history, name its canonical URI.
type roomAttachmentReader struct {
	convs  drepo.Conversation
	pinned drepo.PinnedUploadReader
	convID string
	conv   *aggregate.Conversation
}

// roomAttachmentReaderFor answers the reader a turn's file tools may
// consult, or nil when the turn does not qualify for the exception. The
// qualification is a verified current channel authorization, not the
// turn's origin label: the guard scope bindContactAccess bound — which
// names this room and a channel — plus contact rules that allow workspace
// reads, a permitted workspace, no sandbox scope, the local environment,
// and an upload store that can verify pinned bytes. An unrestricted
// grant already reaches every file, so it keeps the ordinary path
// policy; owner turns, automations, and foreign-room scopes bind no
// matching scope and get nothing.
func (d Deps) roomAttachmentReader(ctx context.Context, conv *aggregate.Conversation) dservice.RoomAttachmentReader {
	if conv.Environment() != enum.EnvironmentLocal {
		return nil
	}
	rules, scoped := dservice.ContactAccessFrom(ctx)
	if !scoped || rules.Unrestricted() || !rules.AllowsTool(valueobject.AccessReadWorkspace) {
		return nil
	}
	scope := guardScopeFrom(ctx)
	if scope == nil || scope.base.ConversationID != conv.ID() || scope.base.Channel == "" {
		return nil
	}
	if dservice.WorkspaceDir(ctx) == "" {
		return nil
	}
	if _, sandboxed := dservice.SandboxFrom(ctx); sandboxed {
		return nil
	}
	pinned, ok := d.Uploads.(drepo.PinnedUploadReader)
	if !ok {
		return nil
	}
	if d.Convs == nil {
		return nil
	}
	return &roomAttachmentReader{convs: d.Convs, pinned: pinned, convID: conv.ID(), conv: conv}
}

// ReadRoomAttachment answers the verified bytes of the room attachment
// path names. The candidate URI is the store's canonical file:// form of
// the expanded path. A match must first exist as a room reference — a
// user message's attachment or a steer part's upload in the live tail or
// sealed history — so a path nobody referenced never causes the store to
// open anything, and another room's malformed or linked metadata is never
// read. Only a matched attachment reaches ReadPinnedUpload, whose
// verification of the stored pin and the returned bytes' digest decides
// the answer; a lookup failure is an error, never a silent no-match.
// Nothing is cached: each call reads the room's current live state, so
// an edit or clear revokes at once.
func (r *roomAttachmentReader) ReadRoomAttachment(ctx context.Context, path string) ([]byte, string, bool, error) {
	candidate := "file://" + path
	att, found, err := r.find(ctx, candidate)
	if err != nil {
		return nil, "", false, err
	}
	if !found {
		return nil, "", false, nil
	}
	data, err := r.pinned.ReadPinnedUpload(ctx, att)
	if err != nil {
		return nil, "", false, err
	}
	return data, att.URI(), true, nil
}

// find locates the attachment the room's history names. The live tail is
// scanned first — user-message attachments and every message's steer
// attachments — and a hit never touches storage. On a live miss the full
// history is read and the same forms checked, excluding the live tail's
// own ids so an older stored copy of an edited live message cannot
// resurrect a reference the room already dropped.
func (r *roomAttachmentReader) find(ctx context.Context, uri string) (valueobject.Attachment, bool, error) {
	live := r.conv.Messages()
	liveIDs := make(map[string]bool, len(live))
	for _, m := range live {
		liveIDs[m.ID()] = true
	}
	if att, ok := attachmentInMessages(live, uri); ok {
		return att, true, nil
	}
	hist, err := r.convs.LoadAt(ctx, r.convID, 0, 0)
	if err != nil {
		return valueobject.Attachment{}, false, err
	}
	sealed := make([]entity.Message, 0, len(hist))
	for _, m := range hist {
		if !liveIDs[m.ID()] {
			sealed = append(sealed, m)
		}
	}
	att, ok := attachmentInMessages(sealed, uri)
	return att, ok, nil
}

// attachmentInMessages answers the first attachment naming uri: a user
// message's own attachments, or a steer part's uploads on any message.
// Media in text, tool results, and output attachments never count.
func attachmentInMessages(msgs []entity.Message, uri string) (valueobject.Attachment, bool) {
	for _, m := range msgs {
		if m.Role() == enum.RoleUser {
			for _, a := range m.Attachments() {
				if a.URI() == uri {
					return a, true
				}
			}
		}
		for _, p := range m.Parts() {
			for _, a := range p.SteerAttachments {
				if a.URI() == uri {
					return a, true
				}
			}
		}
	}
	return valueobject.Attachment{}, false
}
