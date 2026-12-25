package valueobject

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
)

// StudioCapabilityStatus is what the evidence behind one studio capability
// says. Supported and unsupported are claims only positive evidence makes;
// unknown is the honest answer when there is none — an absent report, a
// missing key, or a status this build does not know. Nothing here infers a
// provider's behavior from a name or a guess.
type StudioCapabilityStatus string

const (
	StudioCapabilityUnknown     StudioCapabilityStatus = "unknown"
	StudioCapabilitySupported   StudioCapabilityStatus = "supported"
	StudioCapabilityUnsupported StudioCapabilityStatus = "unsupported"
)

// StudioParameterCapability is the report for one call-owned studio request
// field — the fields StudioParams carries. A supported entry's Descriptor is
// the same server-owned descriptor media options already use, so a value is
// checked against it rather than guessed at. An unsupported entry's
// descriptor is inert: it must never be read as permission.
type StudioParameterCapability struct {
	Status     StudioCapabilityStatus
	Descriptor MediaOptionDescriptor
}

// StudioReferenceCapability is the report for one studio reference input —
// image, firstFrame, lastFrame, audio. MaxCount is a positive explicit upper
// bound and only meaningful while Status is supported; 0 means no known
// bound, never "zero permitted". An unsupported entry's MaxCount is inert.
type StudioReferenceCapability struct {
	Status   StudioCapabilityStatus
	MaxCount int
}

// StudioCapabilities is the provider-evidence report for one studio model:
// which call-owned parameters it takes and which references it accepts, per
// key. A missing key and a zero status both read as unknown — the report
// never upgrades silence into a claim.
type StudioCapabilities struct {
	Parameters map[string]StudioParameterCapability
	References map[string]StudioReferenceCapability
}

// Parameter answers the capability reported for one call-owned parameter
// key. Only the accepted keys resolve; anything else, a missing entry, a
// zero or unrecognized status, and a supported entry whose descriptor cannot
// describe a value all answer unknown. An unsupported entry is preserved
// whole — its descriptor stays data, not permission.
func (c StudioCapabilities) Parameter(key string) StudioParameterCapability {
	if !studioParameterKey(key) {
		return StudioParameterCapability{Status: StudioCapabilityUnknown}
	}
	capability, ok := c.Parameters[key]
	if !ok {
		return StudioParameterCapability{Status: StudioCapabilityUnknown}
	}
	switch capability.Status {
	case StudioCapabilitySupported:
		if !studioParameterDescriptorUsable(capability.Descriptor) {
			return StudioParameterCapability{Status: StudioCapabilityUnknown}
		}
		return capability
	case StudioCapabilityUnsupported:
		return capability
	default:
		return StudioParameterCapability{Status: StudioCapabilityUnknown}
	}
}

// Reference answers the capability reported for one reference input key.
// The same unknown rules apply; a supported entry additionally needs a
// non-negative MaxCount — a negative bound is not a bound, so the entry
// answers unknown rather than carrying a count nobody can honor.
func (c StudioCapabilities) Reference(key string) StudioReferenceCapability {
	if !studioReferenceKey(key) {
		return StudioReferenceCapability{Status: StudioCapabilityUnknown}
	}
	capability, ok := c.References[key]
	if !ok {
		return StudioReferenceCapability{Status: StudioCapabilityUnknown}
	}
	switch capability.Status {
	case StudioCapabilitySupported:
		if capability.MaxCount < 0 {
			return StudioReferenceCapability{Status: StudioCapabilityUnknown}
		}
		return capability
	case StudioCapabilityUnsupported:
		return capability
	default:
		return StudioReferenceCapability{Status: StudioCapabilityUnknown}
	}
}

// StudioForEndpoint answers the studio report one endpoint selection can
// claim — the same selection the options answer makes: nothing while the
// provider serves no endpoint at all or a named endpoint no longer
// resolves, the endpoint's own evidence for a named selection or the
// only endpoint there is, and the safe common report across every
// endpoint while the provider routes automatically. Routing never
// upgrades one upstream's evidence into a claim about the route.
func (c MediaCapabilities) StudioForEndpoint(endpoint string) StudioCapabilities {
	if len(c.Endpoints) == 0 {
		return StudioCapabilities{}
	}
	if endpoint != "" {
		e, ok := c.Endpoint(endpoint)
		if !ok {
			return StudioCapabilities{}
		}
		return e.Studio
	}
	if len(c.Endpoints) == 1 {
		return c.Endpoints[0].Studio
	}
	return commonStudio(c.Endpoints)
}

// studioParameterKeys and studioReferenceKeys are the accepted call-owned
// keys, in report order.
var (
	studioParameterKeys = []string{"aspectRatio", "size", "resolution", "count", "duration", "generateAudio"}
	studioReferenceKeys = []string{"image", "firstFrame", "lastFrame", "audio"}
)

// commonStudio is the report an automatic route may claim. A parameter or
// reference is supported only when every endpoint supports it with
// evidence that intersects, unsupported only when every endpoint refuses
// it, and unknown for any other mixture — an unknown participant or a
// failed intersection never upgrades into a claim.
func commonStudio(endpoints []MediaEndpoint) StudioCapabilities {
	var out StudioCapabilities
	for _, key := range studioParameterKeys {
		caps := make([]StudioParameterCapability, len(endpoints))
		for i, e := range endpoints {
			caps[i] = e.Studio.Parameter(key)
		}
		switch status, same := studioCommonStatus(studioParamStatuses(caps)); {
		case !same:
		case status == StudioCapabilityUnsupported:
			if out.Parameters == nil {
				out.Parameters = map[string]StudioParameterCapability{}
			}
			out.Parameters[key] = StudioParameterCapability{Status: StudioCapabilityUnsupported}
		case status == StudioCapabilitySupported:
			descs := make([]MediaOptionDescriptor, len(caps))
			for i, c := range caps {
				descs[i] = c.Descriptor
			}
			if d, ok := intersectDescriptors(descs[0], descs[1:]...); ok {
				if out.Parameters == nil {
					out.Parameters = map[string]StudioParameterCapability{}
				}
				out.Parameters[key] = StudioParameterCapability{Status: StudioCapabilitySupported, Descriptor: d}
			}
		}
	}
	for _, key := range studioReferenceKeys {
		caps := make([]StudioReferenceCapability, len(endpoints))
		for i, e := range endpoints {
			caps[i] = e.Studio.Reference(key)
		}
		switch status, same := studioCommonStatus(studioRefStatuses(caps)); {
		case !same:
		case status == StudioCapabilityUnsupported:
			if out.References == nil {
				out.References = map[string]StudioReferenceCapability{}
			}
			out.References[key] = StudioReferenceCapability{Status: StudioCapabilityUnsupported}
		case status == StudioCapabilitySupported:
			// The common bound is the tightest declared one: the minimum
			// positive maxCount, or 0 — no declared bound — only when
			// every endpoint leaves it undeclared.
			max := 0
			for _, c := range caps {
				if c.MaxCount > 0 && (max == 0 || c.MaxCount < max) {
					max = c.MaxCount
				}
			}
			if out.References == nil {
				out.References = map[string]StudioReferenceCapability{}
			}
			out.References[key] = StudioReferenceCapability{Status: StudioCapabilitySupported, MaxCount: max}
		}
	}
	return out
}

func studioParamStatuses(caps []StudioParameterCapability) []StudioCapabilityStatus {
	out := make([]StudioCapabilityStatus, len(caps))
	for i, c := range caps {
		out[i] = c.Status
	}
	return out
}

func studioRefStatuses(caps []StudioReferenceCapability) []StudioCapabilityStatus {
	out := make([]StudioCapabilityStatus, len(caps))
	for i, c := range caps {
		out[i] = c.Status
	}
	return out
}

// studioCommonStatus reports the status every endpoint agreed on; same is
// false the moment one differs.
func studioCommonStatus(statuses []StudioCapabilityStatus) (StudioCapabilityStatus, bool) {
	for _, s := range statuses[1:] {
		if s != statuses[0] {
			return "", false
		}
	}
	return statuses[0], true
}

// Validate checks one studio request against the report. Only positive
// evidence refuses: an unsupported parameter or reference, a supported
// parameter whose descriptor rejects the value, a supported reference
// count above a positive bound, a negative count, or a key the report
// does not know. Unknown — an absent report, a missing key, or a status
// this build does not know — is unverified, not denied: the explicitly
// supplied value passes through to the provider, which stays the
// authority on whether it can honor it. Failures name the field and
// accumulate in a fixed order; the request itself is never rewritten —
// an invalid value is rejected, not repaired.
func (c StudioCapabilities) Validate(params StudioParams, references map[string]int) error {
	var errs []error
	param := func(key string, set bool, value any) {
		if !set {
			return
		}
		capability := c.Parameter(key)
		switch capability.Status {
		case StudioCapabilityUnsupported:
			errs = append(errs, fmt.Errorf("studio parameter %s is unsupported", key))
		case StudioCapabilitySupported:
			if err := capability.Descriptor.Check(value); err != nil {
				errs = append(errs, fmt.Errorf("studio parameter %s: %w", key, err))
			}
		}
	}
	param("aspectRatio", params.AspectRatio() != "", params.AspectRatio())
	param("size", params.Size() != "", params.Size())
	param("resolution", params.Resolution() != "", params.Resolution())
	param("count", params.Count() != 0, float64(params.Count()))
	param("duration", params.Duration() != 0, float64(params.Duration()))
	if audio := params.GenerateAudio(); audio != nil {
		param("generateAudio", true, *audio)
	}
	for _, key := range []string{"image", "firstFrame", "lastFrame", "audio"} {
		n, ok := references[key]
		if !ok || n == 0 {
			continue
		}
		if n < 0 {
			errs = append(errs, fmt.Errorf("studio reference %s has invalid count", key))
			continue
		}
		capability := c.Reference(key)
		switch capability.Status {
		case StudioCapabilityUnsupported:
			errs = append(errs, fmt.Errorf("studio reference %s is unsupported", key))
		case StudioCapabilitySupported:
			if capability.MaxCount > 0 && n > capability.MaxCount {
				errs = append(errs, fmt.Errorf("studio reference %s exceeds the supported limit", key))
			}
		}
	}
	for _, key := range slices.Sorted(maps.Keys(references)) {
		if !studioReferenceKey(key) && references[key] != 0 {
			errs = append(errs, fmt.Errorf("studio reference %s is unrecognized", key))
		}
	}
	return errors.Join(errs...)
}

// studioParameterKey reports whether key names a call-owned studio request
// field — the exact set StudioParams validates.
func studioParameterKey(key string) bool {
	switch key {
	case "aspectRatio", "size", "resolution", "count", "duration", "generateAudio":
		return true
	}
	return false
}

// studioReferenceKey reports whether key names a studio reference input.
func studioReferenceKey(key string) bool {
	switch key {
	case "image", "firstFrame", "lastFrame", "audio":
		return true
	}
	return false
}

// studioParameterDescriptorUsable reports whether a supported parameter's
// descriptor can describe a value at all: it names its option key, has a
// known kind, and an enum kind carries at least one member. The key is the
// provider's own option name — it need not equal the studio parameter name.
func studioParameterDescriptorUsable(d MediaOptionDescriptor) bool {
	if d.Key == "" {
		return false
	}
	switch d.Kind {
	case MediaOptionEnum:
		return len(d.Values) > 0
	case MediaOptionInteger, MediaOptionNumber:
		// A discrete allowlist is usable only when every entry is a
		// finite decimal — and, for integer, a whole one: Check refuses
		// fractions before membership, so a fractional entry can never
		// name an accepted integer and is broken evidence.
		for _, s := range d.Values {
			f, ok := parseDecimalValue(s)
			if !ok || (d.Kind == MediaOptionInteger && f != math.Trunc(f)) {
				return false
			}
		}
		// A continuous integer interval holding no whole number —
		// [1.2,1.7] — describes no sendable value either.
		if d.Kind == MediaOptionInteger && len(d.Values) == 0 && !intervalHasInteger(d.Min, d.Max) {
			return false
		}
		return true
	case MediaOptionBoolean, MediaOptionString:
		return true
	}
	return false
}
