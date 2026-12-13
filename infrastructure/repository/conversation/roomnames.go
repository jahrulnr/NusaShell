package repoconversation

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// roomNamesRecord is the narrow slice of meta.json the restore use case
// needs — id, label, title — without dragging the whole record shape
// into application code. The store still owns the format: this file is
// the only place outside record.go that names its fields.
type roomNamesRecord struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Title string `json:"title"`
}

// ReadRoomNames parses the naming fields of one meta.json document.
// Callers supply the room id when the directory name is authoritative —
// the record's own id field is returned as stored.
func ReadRoomNames(r io.Reader) (valueobject.RoomName, error) {
	var rec roomNamesRecord
	if err := json.NewDecoder(r).Decode(&rec); err != nil {
		return valueobject.RoomName{}, fmt.Errorf("meta.json is not valid JSON: %w", err)
	}
	return valueobject.RoomName{ID: rec.ID, Label: rec.Label, Title: rec.Title}, nil
}

// RenameRoomFiles rewrites a staged room copy's meta.json label and
// title — the extend apply patches names before the room takes its
// place in the live tree. dir is the room directory itself (the parent
// a ConversationRepository would serve), not the conversations root.
// An empty label or title clears the field, matching metaRecord's
// omitempty encoding.
func RenameRoomFiles(dir, label, title string) error {
	m, err := readMetaDir(dir)
	if err != nil {
		return err
	}
	m.Label = label
	m.Title = title
	return writeMetaFile(dir, m)
}
