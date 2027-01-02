package service

import "context"

// RoomAttachmentReader serves the exact stored bytes of an attachment the
// current room's own history recorded — the read a channel turn's file
// tools get for an upload kept outside the workspace. The provider owns
// room membership and verifying the pinned bytes; the tool only asks, and
// never opens a path because of the answer.
type RoomAttachmentReader interface {
	// ReadRoomAttachment answers the bytes and canonical file:// URI for
	// the room attachment path names, where path is the filesystem path
	// after the workspace's Paths().Expand. ok=false with err=nil means no
	// room attachment matches and the caller continues its usual path
	// policy; ok=true carries verified data and uri; any err aborts the
	// call and no bytes are used.
	ReadRoomAttachment(ctx context.Context, path string) (data []byte, uri string, ok bool, err error)
}

type roomAttachmentReaderCtxKey struct{}

// WithRoomAttachmentReader binds the turn's room-attachment reader. A nil
// reader binds nothing: the turn reads files exactly as it always has.
func WithRoomAttachmentReader(ctx context.Context, reader RoomAttachmentReader) context.Context {
	if reader == nil {
		return ctx
	}
	return context.WithValue(ctx, roomAttachmentReaderCtxKey{}, reader)
}

// RoomAttachmentReaderFrom returns the reader bound to this turn, if any.
func RoomAttachmentReaderFrom(ctx context.Context) (RoomAttachmentReader, bool) {
	reader, ok := ctx.Value(roomAttachmentReaderCtxKey{}).(RoomAttachmentReader)
	return reader, ok
}
