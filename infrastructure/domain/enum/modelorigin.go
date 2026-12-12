package enum

// ModelOrigin records who put a model into a provider's catalog: the
// provider's own listing (api) or the owner typing it in (owner). The
// catalog is the source of truth — a refresh may prune api entries the
// provider stopped listing, while owner entries are never pruned.
type ModelOrigin string

const (
	ModelOriginOwner ModelOrigin = "owner"
	ModelOriginAPI   ModelOrigin = "api"
)

func (o ModelOrigin) String() string {
	return string(o)
}

func ParseModelOrigin(v string) (ModelOrigin, bool) {
	switch o := ModelOrigin(v); o {
	case ModelOriginOwner, ModelOriginAPI:
		return o, true
	}
	return "", false
}
