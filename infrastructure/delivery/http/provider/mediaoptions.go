package provider

import (
	"context"
	"time"

	"github.com/gin-gonic/gin"

	apperror "github.com/jahrulnr/nusashell/infrastructure/error"

	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// MediaOptions reports which generation options a provider's image or
// video model takes. *appmedia.App satisfies it.
type MediaOptions interface {
	Capabilities(ctx context.Context, providerID, modelID string, refresh bool) (enum.ModelType, valueobject.MediaCapabilities, error)
}

type mediaDescriptorDTO struct {
	Key         string   `json:"key"`
	Label       string   `json:"label"`
	Description string   `json:"description,omitempty"`
	Warning     string   `json:"warning,omitempty"`
	Type        string   `json:"type"`
	Values      []string `json:"values,omitempty"`
	Min         *float64 `json:"min,omitempty"`
	Max         *float64 `json:"max,omitempty"`
	MaxLength   int      `json:"maxLength,omitempty"`
}

type mediaUnavailableDTO struct {
	Key    string `json:"key"`
	Reason string `json:"reason"`
}

type mediaEndpointDTO struct {
	Slug     string `json:"slug"`
	Name     string `json:"name"`
	Pinnable bool   `json:"pinnable"`
}

// studioParameterDTO carries the descriptor only for a supported
// capability — under any other status it is not permission to show or
// submit the control.
type studioParameterDTO struct {
	Status     string              `json:"status"`
	Descriptor *mediaDescriptorDTO `json:"descriptor,omitempty"`
}

// studioReferenceDTO carries maxCount only for a supported reference; a
// supported 0 means the reference has no declared maximum.
type studioReferenceDTO struct {
	Status   string `json:"status"`
	MaxCount *int   `json:"maxCount,omitempty"`
}

type studioCapabilitiesDTO struct {
	Parameters map[string]studioParameterDTO `json:"parameters"`
	References map[string]studioReferenceDTO `json:"references"`
}

// mediaCapabilitiesDTO answers for one endpoint selection: the exact
// upstream when ?endpoint= names one, else the options every upstream
// takes. Provider options exist only for a selected upstream.
type mediaCapabilitiesDTO struct {
	Media           string                `json:"media"`
	Status          string                `json:"status"` // ready | unsupported | endpoint_unavailable
	Reason          string                `json:"reason,omitempty"`
	Aggregated      bool                  `json:"aggregated"`
	Endpoint        string                `json:"endpoint"`
	Endpoints       []mediaEndpointDTO    `json:"endpoints"`
	Options         []mediaDescriptorDTO  `json:"options"`
	ProviderOptions []mediaDescriptorDTO  `json:"providerOptions"`
	Unavailable     []mediaUnavailableDTO `json:"unavailable"`
	Studio          studioCapabilitiesDTO `json:"studio"`
	FetchedAt       string                `json:"fetchedAt"`
}

func toDescriptor(d valueobject.MediaOptionDescriptor) mediaDescriptorDTO {
	return mediaDescriptorDTO{
		Key: d.Key, Label: d.Label, Description: d.Description, Warning: d.Warning,
		Type: string(d.Kind), Values: d.Values, Min: d.Min, Max: d.Max, MaxLength: d.MaxLength,
	}
}

func toDescriptors(in []valueobject.MediaOptionDescriptor) []mediaDescriptorDTO {
	out := make([]mediaDescriptorDTO, 0, len(in))
	for _, d := range in {
		out = append(out, toDescriptor(d))
	}
	return out
}

// toStudioCapabilities emits every call-owned parameter and reference key —
// unknown entries carry only their status. The accessors normalize absent,
// zero, and unrecognized reports to unknown, so a sparse or malformed
// report can never smuggle a claim into the answer.
func toStudioCapabilities(c valueobject.StudioCapabilities) studioCapabilitiesDTO {
	out := studioCapabilitiesDTO{
		Parameters: map[string]studioParameterDTO{},
		References: map[string]studioReferenceDTO{},
	}
	for _, key := range []string{"aspectRatio", "size", "resolution", "count", "duration", "generateAudio"} {
		p := c.Parameter(key)
		dto := studioParameterDTO{Status: string(p.Status)}
		if p.Status == valueobject.StudioCapabilitySupported {
			d := toDescriptor(p.Descriptor)
			dto.Descriptor = &d
		}
		out.Parameters[key] = dto
	}
	for _, key := range []string{"image", "firstFrame", "lastFrame", "audio"} {
		r := c.Reference(key)
		dto := studioReferenceDTO{Status: string(r.Status)}
		if r.Status == valueobject.StudioCapabilitySupported {
			max := r.MaxCount
			dto.MaxCount = &max
		}
		out.References[key] = dto
	}
	return out
}

// mediaCapabilities answers the options ?model= takes on ?endpoint=
// (absent = the provider routes); ?refresh=true rereads the provider.
func (s *server) mediaCapabilities(c *gin.Context) {
	id, ok := transport.PathID(c)
	if !ok {
		return
	}
	modelID := c.Query("model")
	if modelID == "" {
		transport.WriteProblem(c, 400, "invalid_argument", "query parameter model is required")
		return
	}
	endpoint := c.Query("endpoint")
	media, caps, err := s.media.Capabilities(c.Request.Context(), id, modelID, c.Query("refresh") == "true")
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	out := mediaCapabilitiesDTO{
		Media: media.String(), Status: "ready", Aggregated: caps.Aggregated, Endpoint: endpoint,
		Endpoints: []mediaEndpointDTO{}, Options: []mediaDescriptorDTO{}, ProviderOptions: []mediaDescriptorDTO{},
		Unavailable: []mediaUnavailableDTO{}, FetchedAt: caps.FetchedAt.UTC().Format(time.RFC3339),
	}
	for _, e := range caps.Endpoints {
		if e.Slug != "" {
			out.Endpoints = append(out.Endpoints, mediaEndpointDTO{Slug: e.Slug, Name: e.Name, Pinnable: e.Tag != ""})
		}
	}
	var selected *valueobject.MediaEndpoint
	switch {
	case len(caps.Endpoints) == 0:
		out.Status, out.Reason = "unsupported", caps.Reason
	case endpoint != "":
		e, found := caps.Endpoint(endpoint)
		if !found {
			out.Status, out.Reason = "endpoint_unavailable", "this upstream no longer serves the model"
			break
		}
		selected = &e
	case !caps.Aggregated && len(caps.Endpoints) == 1:
		selected = &caps.Endpoints[0]
	default:
		out.Options = toDescriptors(caps.Common())
	}
	if selected != nil {
		out.Options = toDescriptors(selected.Options)
		out.ProviderOptions = toDescriptors(selected.ProviderOptions)
		for _, u := range selected.Unavailable {
			out.Unavailable = append(out.Unavailable, mediaUnavailableDTO{Key: u.Key, Reason: u.Reason})
		}
	}
	// Studio evidence is per-selection: the domain selector answers the
	// endpoint's own report for a named or single endpoint, the safe
	// common report for an automatic route, and the zero report for an
	// unserved model or an endpoint that no longer resolves.
	out.Studio = toStudioCapabilities(caps.StudioForEndpoint(endpoint))
	c.JSON(200, out)
}

// putMediaOptions replaces ?model='s generation defaults alone — the
// options a media role edits in place. The body is the mediaOptions object
// a model carries; an empty one clears them. A model id may hold "/", so
// it rides the query, as on media-capabilities.
func (s *server) putMediaOptions(c *gin.Context) {
	id, ok := transport.PathID(c)
	if !ok {
		return
	}
	modelID := c.Query("model")
	if modelID == "" {
		transport.WriteProblem(c, 400, "invalid_argument", "query parameter model is required")
		return
	}
	var body mediaOptionsDTO
	if !transport.DecodeJSON(c, &body) {
		return
	}
	mo, err := valueobject.NewMediaOptions(body.Endpoint, body.Options, body.ProviderOptions)
	if err != nil {
		transport.RespondError(c, apperror.New(400, "invalid mediaOptions: "+err.Error(), err))
		return
	}
	if err := s.writes.SetMediaOptions(c.Request.Context(), id, modelID, mo); err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(200, gin.H{"mediaOptions": toMediaOptions(mo)})
}
