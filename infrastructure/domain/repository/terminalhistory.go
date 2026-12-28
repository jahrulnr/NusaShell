package repository

import "github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"

// TerminalHistory keeps the owner's typed commands on disk, one history per
// project or folder.
type TerminalHistory interface {
	// Open readies the history named key and says where a shell finds it.
	Open(key string) (valueobject.TerminalHistory, error)
	// PruneProjects deletes the histories of projects that are not in keep.
	// Histories that belong to a folder stay.
	PruneProjects(keep map[string]bool) error
}
