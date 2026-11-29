package pathutil

import domain "github.com/jahrulnr/nusashell/infrastructure/domain/migration"

type Adapter struct{}

func NewAdapter() Adapter { return Adapter{} }

var _ domain.MigrationPaths = Adapter{}

func (Adapter) Canonical(path string) (string, error) { return Canonical(path) }
func (Adapter) IsRoot(path string) bool               { return IsRoot(path) }
func (Adapter) PathsEqual(a, b string) bool           { return PathsEqual(a, b) }
func (Adapter) PathsOverlap(a, b string) bool         { return PathsOverlap(a, b) }
