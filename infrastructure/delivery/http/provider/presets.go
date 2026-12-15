package provider

import (
	"github.com/gin-gonic/gin"

	"github.com/jahrulnr/nusashell/application/modelpreset"
)

// presetView is the wire shape of one role's free-or-local connection preset.
type presetView struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Why      string `json:"why"`
	Endpoint string `json:"endpoint"`
	Style    string `json:"style"`
	NeedsKey bool   `json:"needsKey"`
	Local    bool   `json:"local"`
	Custom   bool   `json:"custom"`
	// Connection is api_key or oauth — how the provider authenticates,
	// the same classification the provider projection carries.
	Connection string `json:"connection"`
}

// presets answers the free-or-local connection presets the Models role
// cards offer. They are app knowledge, not owner state: nothing here reads
// a record or writes one.
func (s *server) presets(c *gin.Context) {
	data := make([]presetView, 0, len(modelpreset.List()))
	for _, p := range modelpreset.List() {
		data = append(data, presetView{ID: p.ID, Title: p.Title, Why: p.Why, Endpoint: p.Endpoint, Style: string(p.Style), NeedsKey: p.NeedsKey, Local: p.Local, Custom: p.Custom, Connection: string(p.Connection)})
	}
	c.JSON(200, gin.H{"data": data})
}
