package coremediaoption

import (
	"encoding/json"
	"math"
	"slices"
	"strconv"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// This file turns provider-published metadata into the endpoint's studio
// evidence report. OpenRouter documents its endpoint records as
// authoritative: a call-owned key the record does not list is unsupported
// there, while a listed entry that cannot produce the call-owned
// parameter's fixed type stays unknown rather than guessed.

// imageStudio builds one image endpoint's report from its own
// supported_parameters and input_modalities. Only the fields an image
// request can send are mapped — aspectRatio, size, and count; resolution,
// duration, and generateAudio stay absent, and every reference role but
// image stays unknown.
func imageStudio(supported map[string]parameter, inputs []inputModality) valueobject.StudioCapabilities {
	out := valueobject.StudioCapabilities{
		Parameters: map[string]valueobject.StudioParameterCapability{},
		References: map[string]valueobject.StudioReferenceCapability{
			"image": imageReferenceCapability(supported, inputs),
		},
	}
	for _, m := range []struct {
		key       string
		published string
		convert   func(parameter) (valueobject.MediaOptionDescriptor, bool)
	}{
		{"aspectRatio", "aspect_ratio", func(p parameter) (valueobject.MediaOptionDescriptor, bool) {
			return imageTextParam(p, "aspect_ratio", "Aspect ratio")
		}},
		{"size", "size", func(p parameter) (valueobject.MediaOptionDescriptor, bool) {
			return imageTextParam(p, "size", "Size")
		}},
		{"count", "n", imageCountParam},
	} {
		p, ok := supported[m.published]
		switch {
		case !ok:
			out.Parameters[m.key] = valueobject.StudioParameterCapability{Status: valueobject.StudioCapabilityUnsupported}
		default:
			if d, good := m.convert(p); good {
				out.Parameters[m.key] = valueobject.StudioParameterCapability{Status: valueobject.StudioCapabilitySupported, Descriptor: d}
			} else {
				out.Parameters[m.key] = valueobject.StudioParameterCapability{Status: valueobject.StudioCapabilityUnknown}
			}
		}
	}
	return out
}

// imageTextParam converts a string-like call-owned parameter: an enum of
// strings becomes an enum descriptor, a string type a string descriptor,
// and a boolean support marker means the parameter is accepted, so it
// takes the fixed broad string descriptor. Anything else cannot describe
// the value.
func imageTextParam(p parameter, key, label string) (valueobject.MediaOptionDescriptor, bool) {
	d := valueobject.MediaOptionDescriptor{Key: key, Label: label}
	switch p.Type {
	case "enum":
		d.Kind = valueobject.MediaOptionEnum
		for _, raw := range p.Values {
			var v string
			if json.Unmarshal(raw, &v) != nil {
				return d, false
			}
			d.Values = append(d.Values, v)
		}
		return d, len(d.Values) > 0
	case "string", "boolean":
		d.Kind = valueobject.MediaOptionString
		return d, true
	}
	return d, false
}

// imageCountParam converts the integer-like count parameter and clamps it
// to what StudioParams can send — a count is at least 1 and at most 4.
// Range metadata keeps its bounds; a numeric enum yields the exact listed
// values inside that domain, sparse sets included; a boolean support
// marker takes the broad descriptor. No positive count that fits means
// the entry cannot describe the value.
func imageCountParam(p parameter) (valueobject.MediaOptionDescriptor, bool) {
	d := valueobject.MediaOptionDescriptor{Key: "n", Label: "Count", Kind: valueobject.MediaOptionInteger}
	switch p.Type {
	case "integer", "range", "number":
		d.Min, d.Max = p.Min, p.Max
	case "enum":
		var vals []int64
		for _, raw := range p.Values {
			var v float64
			if json.Unmarshal(raw, &v) != nil {
				return d, false
			}
			if v > 0 && v <= 4 && v == math.Trunc(v) {
				vals = append(vals, int64(v))
			}
		}
		slices.Sort(vals)
		vals = slices.Compact(vals)
		if len(vals) == 0 {
			return d, false
		}
		d.Values = make([]string, len(vals))
		for i, v := range vals {
			d.Values[i] = strconv.FormatInt(v, 10)
		}
		return d, true
	case "boolean":
	default:
		return d, false
	}
	lo, hi := 1.0, 4.0
	if d.Min != nil && *d.Min > lo {
		lo = *d.Min
	}
	if d.Max != nil && *d.Max < hi {
		hi = *d.Max
	}
	if lo > hi {
		return d, false
	}
	d.Min, d.Max = &lo, &hi
	return d, true
}

// imageReferenceCapability reads the endpoint's image-reference evidence:
// the image input modality's supported_inputs.references first, then the
// supported_parameters.input_references fallback. An absent max declares
// no bound; a non-integral one cannot be honored; with neither object the
// authoritative record says the endpoint takes no references.
func imageReferenceCapability(supported map[string]parameter, inputs []inputModality) valueobject.StudioReferenceCapability {
	var p parameter
	found := false
	for _, in := range inputs {
		if in.Type != "image" {
			continue
		}
		if ref, ok := in.SupportedInputs["references"]; ok {
			p, found = ref, true
			break
		}
	}
	if !found {
		p, found = supported["input_references"]
	}
	if !found {
		return valueobject.StudioReferenceCapability{Status: valueobject.StudioCapabilityUnsupported}
	}
	if p.Max == nil {
		return valueobject.StudioReferenceCapability{Status: valueobject.StudioCapabilitySupported}
	}
	switch max := *p.Max; {
	case max <= 0:
		return valueobject.StudioReferenceCapability{Status: valueobject.StudioCapabilityUnsupported}
	case max != math.Trunc(max):
		return valueobject.StudioReferenceCapability{Status: valueobject.StudioCapabilityUnknown}
	default:
		return valueobject.StudioReferenceCapability{Status: valueobject.StudioCapabilitySupported, MaxCount: int(max)}
	}
}

// videoStudio builds the report OpenRouter's per-model video metadata
// supports; the same evidence applies to every upstream the model lists.
// The typed output_modalities entry is preferred per key, the flat
// supported_* lists answer only where no typed key exists, size and
// count stay absent — a video request cannot send them — and the image
// reference stays unknown: video references are frames and audio.
func videoStudio(vm videoModel) valueobject.StudioCapabilities {
	typed := videoTypedOutput(vm.OutputModalities)
	firstFrame, lastFrame := videoFrameRefs(vm.InputModalities, vm.SupportedFrameImages)
	return valueobject.StudioCapabilities{
		Parameters: map[string]valueobject.StudioParameterCapability{
			"aspectRatio":   videoStringParam(typed, "aspect_ratio", vm.SupportedAspectRatios, "Aspect ratio"),
			"resolution":    videoStringParam(typed, "resolution", vm.SupportedResolutions, "Resolution"),
			"duration":      videoDurationParam(typed, vm.SupportedDurations),
			"generateAudio": videoGenerateAudioParam(typed),
		},
		References: map[string]valueobject.StudioReferenceCapability{
			"firstFrame": firstFrame,
			"lastFrame":  lastFrame,
			"audio":      videoAudioRefParam(vm.InputModalities),
		},
	}
}

// videoTypedOutput finds the video output modality's typed parameter
// evidence; nil when the model publishes no video output object.
func videoTypedOutput(mods []outputModality) map[string]parameter {
	for _, m := range mods {
		if m.Type == "video" {
			return m.SupportedParameters
		}
	}
	return nil
}

// videoStringParam maps a string-like video parameter: the typed output
// entry wins when its key is present — a shape that cannot describe the
// value is unknown — and the flat supported_* list answers only when the
// typed key is absent.
func videoStringParam(typed map[string]parameter, name string, flat []string, label string) valueobject.StudioParameterCapability {
	if p, ok := typed[name]; ok {
		if d, good := imageTextParam(p, name, label); good {
			return valueobject.StudioParameterCapability{Status: valueobject.StudioCapabilitySupported, Descriptor: d}
		}
		return valueobject.StudioParameterCapability{Status: valueobject.StudioCapabilityUnknown}
	}
	return videoEnumParam(flat, name, label)
}

// videoEnumParam maps a supported_* string list: unpublished is unknown,
// an explicit empty list is unsupported, and a populated list is an enum
// of exactly the published values.
func videoEnumParam(values []string, key, label string) valueobject.StudioParameterCapability {
	switch {
	case values == nil:
		return valueobject.StudioParameterCapability{Status: valueobject.StudioCapabilityUnknown}
	case len(values) == 0:
		return valueobject.StudioParameterCapability{Status: valueobject.StudioCapabilityUnsupported}
	default:
		return valueobject.StudioParameterCapability{Status: valueobject.StudioCapabilitySupported,
			Descriptor: valueobject.MediaOptionDescriptor{
				Key: key, Label: label, Kind: valueobject.MediaOptionEnum, Values: slices.Clone(values),
			}}
	}
}

// videoDurationParam maps duration to the seconds a call can send: the
// typed output entry wins when its key is present — an enum's values as
// an exact allowlist, a continuous numeric shape clipped to the positive
// integral domain — and the flat supported_durations list answers only
// when the typed key is absent. A typed entry of any other shape is
// unknown.
func videoDurationParam(typed map[string]parameter, flat []float64) valueobject.StudioParameterCapability {
	if p, ok := typed["duration"]; ok {
		switch p.Type {
		case "enum":
			var vals []float64
			for _, raw := range p.Values {
				var v *float64
				if json.Unmarshal(raw, &v) != nil || v == nil {
					return valueobject.StudioParameterCapability{Status: valueobject.StudioCapabilityUnknown}
				}
				vals = append(vals, *v)
			}
			return videoDurationValues(vals)
		case "range", "integer", "number":
			return videoDurationRange(p)
		default:
			return valueobject.StudioParameterCapability{Status: valueobject.StudioCapabilityUnknown}
		}
	}
	if flat == nil {
		return valueobject.StudioParameterCapability{Status: valueobject.StudioCapabilityUnknown}
	}
	return videoDurationValues(flat)
}

// videoDurationRange maps a continuous typed duration — a range or a
// number-like bound pair — into the seconds a call can send: positive
// whole seconds 1 through 600. The published bounds clip to that domain,
// and the interval survives only while it still holds a whole second;
// evidence that leaves none is unsupported, and a values list on a
// continuous shape is a foreign form — unknown.
func videoDurationRange(p parameter) valueobject.StudioParameterCapability {
	if len(p.Values) > 0 {
		return valueobject.StudioParameterCapability{Status: valueobject.StudioCapabilityUnknown}
	}
	lo, hi := 1.0, 600.0
	if p.Min != nil && *p.Min > lo {
		lo = *p.Min
	}
	if p.Max != nil && *p.Max < hi {
		hi = *p.Max
	}
	if lo > hi || math.Ceil(lo) > math.Floor(hi) {
		return valueobject.StudioParameterCapability{Status: valueobject.StudioCapabilityUnsupported}
	}
	return valueobject.StudioParameterCapability{Status: valueobject.StudioCapabilitySupported,
		Descriptor: valueobject.MediaOptionDescriptor{
			Key: "duration", Label: "Duration", Kind: valueobject.MediaOptionInteger, Min: &lo, Max: &hi,
		}}
}

// videoDurationValues filters candidate seconds to the positive integral
// domain a call can send — -1 is the provider-automatic sentinel
// StudioParams cannot represent — and reports them as a discrete
// allowlist, so sparse sets like 4/6/8 stay exact rather than widening.
// Nothing left in domain is unsupported.
func videoDurationValues(vals []float64) valueobject.StudioParameterCapability {
	var secs []int64
	for _, v := range vals {
		if v == -1 || v <= 0 || v != math.Trunc(v) || v > 600 {
			continue
		}
		secs = append(secs, int64(v))
	}
	if len(secs) == 0 {
		return valueobject.StudioParameterCapability{Status: valueobject.StudioCapabilityUnsupported}
	}
	slices.Sort(secs)
	secs = slices.Compact(secs)
	listed := make([]string, len(secs))
	for i, s := range secs {
		listed[i] = strconv.FormatInt(s, 10)
	}
	return valueobject.StudioParameterCapability{Status: valueobject.StudioCapabilitySupported,
		Descriptor: valueobject.MediaOptionDescriptor{
			Key: "duration", Label: "Duration", Kind: valueobject.MediaOptionInteger, Values: listed,
		}}
}

// videoGenerateAudioParam maps generate_audio from the typed output
// entry alone: the flat field is the advertised default, not toggle
// evidence. A boolean descriptor supports the parameter; anything else —
// including an absent typed key — is unknown, never a refusal.
func videoGenerateAudioParam(typed map[string]parameter) valueobject.StudioParameterCapability {
	p, ok := typed["generate_audio"]
	if !ok || p.Type != "boolean" {
		return valueobject.StudioParameterCapability{Status: valueobject.StudioCapabilityUnknown}
	}
	return valueobject.StudioParameterCapability{Status: valueobject.StudioCapabilitySupported,
		Descriptor: valueobject.MediaOptionDescriptor{Key: "generate_audio", Label: "Audio", Kind: valueobject.MediaOptionBoolean}}
}

// videoFrameRefs answers the two frame roles: a typed input_modalities
// list is authoritative — the image modality's role enum names the roles
// it accepts — while an absent list falls back to the flat
// supported_frame_images entries.
func videoFrameRefs(inputs []inputModality, flat []string) (firstFrame, lastFrame valueobject.StudioReferenceCapability) {
	if inputs != nil {
		return videoRoleRefs(inputs)
	}
	return videoFrameParam(flat, "first_frame"), videoFrameParam(flat, "last_frame")
}

// videoRoleRefs reads frame support from the image input modality's
// supported_inputs.role enum: each listed role accepts one frame, a role
// the enum does not list is refused, and malformed evidence is unknown.
// An image modality that declares no role evidence — a bare
// {"type":"image"} — leaves both roles unverified; only an explicit input
// list with no image modality refuses them.
func videoRoleRefs(inputs []inputModality) (firstFrame, lastFrame valueobject.StudioReferenceCapability) {
	unknown := valueobject.StudioReferenceCapability{Status: valueobject.StudioCapabilityUnknown}
	firstFrame = valueobject.StudioReferenceCapability{Status: valueobject.StudioCapabilityUnsupported}
	lastFrame = valueobject.StudioReferenceCapability{Status: valueobject.StudioCapabilityUnsupported}
	for _, m := range inputs {
		if m.Type != "image" {
			continue
		}
		p, ok := m.SupportedInputs["role"]
		if !ok {
			return unknown, unknown
		}
		if p.Type != "enum" {
			return unknown, unknown
		}
		var roles []string
		for _, raw := range p.Values {
			var s string
			if json.Unmarshal(raw, &s) != nil {
				return unknown, unknown
			}
			roles = append(roles, s)
		}
		if slices.Contains(roles, "first_frame") {
			firstFrame = valueobject.StudioReferenceCapability{Status: valueobject.StudioCapabilitySupported, MaxCount: 1}
		}
		if slices.Contains(roles, "last_frame") {
			lastFrame = valueobject.StudioReferenceCapability{Status: valueobject.StudioCapabilitySupported, MaxCount: 1}
		}
		return firstFrame, lastFrame
	}
	return firstFrame, lastFrame
}

// videoFrameParam maps one frame role from the flat
// supported_frame_images list: unpublished is unknown, an explicit list
// supports the role at one frame when it names it and refuses it
// otherwise.
func videoFrameParam(values []string, role string) valueobject.StudioReferenceCapability {
	if values == nil {
		return valueobject.StudioReferenceCapability{Status: valueobject.StudioCapabilityUnknown}
	}
	if slices.Contains(values, role) {
		return valueobject.StudioReferenceCapability{Status: valueobject.StudioCapabilitySupported, MaxCount: 1}
	}
	return valueobject.StudioReferenceCapability{Status: valueobject.StudioCapabilityUnsupported}
}

// videoAudioRefParam maps the audio input modality: an unpublished list
// is unknown, any audio entry supports unbounded audio references, and an
// explicit list without one refuses them.
func videoAudioRefParam(inputs []inputModality) valueobject.StudioReferenceCapability {
	if inputs == nil {
		return valueobject.StudioReferenceCapability{Status: valueobject.StudioCapabilityUnknown}
	}
	for _, in := range inputs {
		if in.Type == "audio" {
			return valueobject.StudioReferenceCapability{Status: valueobject.StudioCapabilitySupported}
		}
	}
	return valueobject.StudioReferenceCapability{Status: valueobject.StudioCapabilityUnsupported}
}
