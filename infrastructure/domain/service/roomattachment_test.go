package service

import (
	"context"
	"testing"
)

type stubRoomAttachmentReader struct{}

func (stubRoomAttachmentReader) ReadRoomAttachment(context.Context, string) ([]byte, string, bool, error) {
	return nil, "", false, nil
}

func TestRoomAttachmentReaderContext(t *testing.T) {
	ctx := context.Background()
	if _, ok := RoomAttachmentReaderFrom(ctx); ok {
		t.Fatal("an unbound context reports a reader")
	}
	if got := WithRoomAttachmentReader(ctx, nil); got != ctx {
		t.Fatal("a nil reader must leave the context unchanged")
	}
	reader := stubRoomAttachmentReader{}
	bound := WithRoomAttachmentReader(ctx, reader)
	got, ok := RoomAttachmentReaderFrom(bound)
	if !ok {
		t.Fatal("a bound reader is not reported")
	}
	if _, isStub := got.(stubRoomAttachmentReader); !isStub {
		t.Fatalf("reader = %T, want the bound stub", got)
	}
}
