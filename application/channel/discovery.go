// Discovery for the contacts directory (ADR-0015 §1): what each registered
// channel can list live, what its archive has seen, and which serving models
// the catalog still offers. Visibility is not permission — nothing here
// writes a record.
package appchannel

import (
	"context"
	"slices"
	"strings"

	appcontact "github.com/jahrulnr/nusashell/application/contact"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// discoveryArchiveLimit is how many archived chats one channel contributes:
// recent enough to name the people and groups the owner actually meets. The
// chat index caps one read at 500, so that is the most a discovery can ask.
const discoveryArchiveLimit = 500

var _ appcontact.DirectorySources = (*App)(nil)

// Discover answers, per registered channel, what it can list live and the
// chats the archive has seen. One read per channel: the directory is never a
// per-entry query.
func (a *App) Discover(ctx context.Context) []appcontact.ChannelDiscovery {
	a.mu.Lock()
	channels := make(map[string]dservice.Channel, len(a.channels))
	for name, ch := range a.channels {
		channels[name] = ch
	}
	index := a.index
	a.mu.Unlock()
	out := make([]appcontact.ChannelDiscovery, 0, len(channels))
	for name, ch := range channels {
		d := appcontact.ChannelDiscovery{Channel: name}
		if ch != nil {
			d.Connected = ch.Status().Connected
			if src, ok := ch.(dservice.DirectorySource); ok {
				d.Offered = true
				d.Live = src.Directory(ctx)
			}
		}
		if index != nil {
			// A channel whose archive cannot be read still contributes its
			// live list; the rows it would have added are simply absent.
			if seen, err := index.Chats(ctx, name, discoveryArchiveLimit); err == nil {
				d.Seen = seen
			}
		}
		out = append(out, d)
	}
	slices.SortFunc(out, func(x, y appcontact.ChannelDiscovery) int { return strings.Compare(x.Channel, y.Channel) })
	return out
}

// ServingModels answers the models and agents the catalog offers now, so the
// directory can flag a contact's or group's missing model.
func (a *App) ServingModels(ctx context.Context) ([]valueobject.ServingModel, error) {
	if a.catalog == nil {
		return nil, nil
	}
	choices, err := a.catalog.Choices(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]valueobject.ServingModel, 0, len(choices))
	for _, c := range choices {
		switch c.Runtime.Kind {
		case enum.RuntimeAgent:
			out = append(out, valueobject.ServingModel{Agent: c.Runtime.AgentID, Model: c.Runtime.ModelID})
		case enum.RuntimeHarness:
			out = append(out, valueobject.ServingModel{Provider: c.Runtime.ProviderID, Model: c.Runtime.ModelID})
		}
	}
	return out, nil
}
