package enum

// TypeSource records who last wrote a model's type: the owner through the
// provider write, or the catalog through a refresh. A stored type with no
// recorded source predates provenance and reads as owner — the conservative
// reading, since an older record may have been edited by hand.
type TypeSource string

const (
	TypeSourceOwner   TypeSource = "owner"
	TypeSourceCatalog TypeSource = "catalog"
)

func (s TypeSource) String() string {
	return string(s)
}

func ParseTypeSource(v string) (TypeSource, bool) {
	switch s := TypeSource(v); s {
	case TypeSourceOwner, TypeSourceCatalog:
		return s, true
	}
	return "", false
}
