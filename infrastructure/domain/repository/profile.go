package repository

import "context"

// OwnerProfile stores what the owner wrote about themselves (user.md) and
// about the assistant they want (soul.md), one file each.
type OwnerProfile interface {
	// Read answers both files exactly as written — never clipped, so an edit
	// of one never shortens the other. A file never written reads as "".
	Read(ctx context.Context) (user, soul string, err error)
	// Write replaces the one named file atomically and touches nothing else;
	// "" removes it.
	Write(ctx context.Context, name, text string) error
	// WriteIfUnchanged replaces the one named file atomically only while it
	// still holds expected — the raw content a Read answered. It reports
	// false and writes nothing when the file moved.
	WriteIfUnchanged(ctx context.Context, name, expected, text string) (bool, error)
}
