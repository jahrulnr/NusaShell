package transport

// ModelCatalog is the ModelCatalog document, shared by the agent and the
// provider catalog routes. KnownCatalog and UnknownCatalog are the only ways
// to build one: data is present on a known catalog alone, where an empty list
// means the runtime offers no models, and a default on an unknown one alone.
type ModelCatalog[Row any] struct {
	Status  string               `json:"status"`
	Source  string               `json:"source"`
	Data    *[]Row               `json:"data,omitempty"`
	Default *ModelCatalogDefault `json:"default,omitempty"`
	// Broken marks a known provider catalog whose credential does not
	// resolve: the models are listed, and a turn on them would fail.
	Broken bool   `json:"broken,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// ModelCatalogDefault is the model a turn uses when the catalog is unknown,
// and who supplies it.
type ModelCatalogDefault struct {
	ID string `json:"id"`
	By string `json:"by"`
}

// KnownCatalog is a catalog that was read.
func KnownCatalog[Row any](source string, rows []Row) ModelCatalog[Row] {
	if rows == nil {
		rows = []Row{}
	}
	return ModelCatalog[Row]{Status: "known", Source: source, Data: &rows}
}

// UnknownCatalog is a catalog that could not be read, and why.
func UnknownCatalog[Row any](source, defaultID, defaultBy, reason string) ModelCatalog[Row] {
	return ModelCatalog[Row]{
		Status: "unknown", Source: source,
		Default: &ModelCatalogDefault{ID: defaultID, By: defaultBy},
		Reason:  reason,
	}
}
