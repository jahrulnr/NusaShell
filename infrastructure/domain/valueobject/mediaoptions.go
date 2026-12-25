package valueobject

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Bounds on what one model's media options may hold. They keep a provider
// document small and every value a scalar a provider can take as is.
const (
	MediaOptionsMaxValues    = 32  // option values across both layers
	MediaOptionsMaxEndpoints = 8   // upstream slugs holding provider options
	MediaOptionMaxString     = 512 // bytes in one string value
	mediaSlugMax             = 128
)

var mediaOptionKey = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,63}$`)

// decimalLiteral is the only lexical form a numeric allowlist entry may
// take: an optional sign, digits with an optional fraction, an optional
// exponent. ParseFloat also accepts hex floats, underscores, and the
// NaN/Inf spellings — none of which is a decimal string.
var decimalLiteral = regexp.MustCompile(`^[+-]?(\d+(\.\d*)?|\.\d+)([eE][+-]?\d+)?$`)

// parseDecimalValue reads one allowlist entry as a finite number spelled
// in decimal form; hex, underscores, NaN, Inf, and malformed literals
// are not values.
func parseDecimalValue(s string) (float64, bool) {
	if !decimalLiteral.MatchString(s) {
		return 0, false
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

// MediaOptions are the generation defaults the owner set on one media
// model. Endpoint pins one upstream of an aggregating provider ("" =
// the provider routes). Values go at the request's top level; provider
// options are kept per upstream slug and only the pinned slug's set is
// ever sent, so switching the pin never loses another upstream's values.
// An absent key means the provider default; a present one — false, 0,
// "auto" — is sent. Every value is a JSON scalar: string, number, or bool.
type MediaOptions struct {
	endpoint        string
	values          map[string]any
	providerOptions map[string]map[string]any
}

// NewMediaOptions validates the owner's options. Numbers arrive as any Go
// numeric type and are held as float64, the JSON number; an empty slug
// map is dropped, since it says nothing.
func NewMediaOptions(endpoint string, values map[string]any, providerOptions map[string]map[string]any) (MediaOptions, error) {
	o := MediaOptions{endpoint: endpoint}
	if endpoint != "" {
		if err := checkMediaSlug(endpoint); err != nil {
			return MediaOptions{}, fmt.Errorf("endpoint: %w", err)
		}
	}
	count := 0
	norm := func(path string, in map[string]any) (map[string]any, error) {
		out := make(map[string]any, len(in))
		for k, v := range in {
			if !mediaOptionKey.MatchString(k) {
				return nil, fmt.Errorf("%s: %q is not an option key", path, k)
			}
			s, err := mediaScalar(v)
			if err != nil {
				return nil, fmt.Errorf("%s.%s: %w", path, k, err)
			}
			out[k] = s
			count++
		}
		return out, nil
	}
	var err error
	if len(values) > 0 {
		if o.values, err = norm("options", values); err != nil {
			return MediaOptions{}, err
		}
	}
	for slug, set := range providerOptions {
		if len(set) == 0 {
			continue
		}
		if err := checkMediaSlug(slug); err != nil {
			return MediaOptions{}, fmt.Errorf("providerOptions: %w", err)
		}
		n, err := norm("providerOptions."+slug, set)
		if err != nil {
			return MediaOptions{}, err
		}
		if o.providerOptions == nil {
			o.providerOptions = map[string]map[string]any{}
		}
		o.providerOptions[slug] = n
	}
	if len(o.providerOptions) > MediaOptionsMaxEndpoints {
		return MediaOptions{}, fmt.Errorf("providerOptions: at most %d endpoints", MediaOptionsMaxEndpoints)
	}
	if count > MediaOptionsMaxValues {
		return MediaOptions{}, fmt.Errorf("at most %d option values", MediaOptionsMaxValues)
	}
	return o, nil
}

func (o MediaOptions) Endpoint() string { return o.endpoint }

// Values answers a copy of the top-level values.
func (o MediaOptions) Values() map[string]any { return maps.Clone(o.values) }

// ProviderOptions answers a copy of the per-slug provider options.
func (o MediaOptions) ProviderOptions() map[string]map[string]any {
	if o.providerOptions == nil {
		return nil
	}
	out := make(map[string]map[string]any, len(o.providerOptions))
	for slug, set := range o.providerOptions {
		out[slug] = maps.Clone(set)
	}
	return out
}

// IsZero reports that the model carries no media option at all.
func (o MediaOptions) IsZero() bool {
	return o.endpoint == "" && len(o.values) == 0 && len(o.providerOptions) == 0
}

// checkMediaSlug admits an upstream slug as an opaque key: it may hold
// "/" ("google-vertex/us") but never an empty, "." or ".." segment.
func checkMediaSlug(s string) error {
	if s == "" || len(s) > mediaSlugMax {
		return fmt.Errorf("slug %q must be 1–%d characters", s, mediaSlugMax)
	}
	for seg := range strings.SplitSeq(s, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return fmt.Errorf("slug %q has an empty or dot segment", s)
		}
		for _, r := range seg {
			if !(r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r) || r == '.' || r == '_' || r == '-')) {
				return fmt.Errorf("slug %q holds %q", s, r)
			}
		}
	}
	return nil
}

// mediaScalar holds v as the JSON scalar a provider receives.
func mediaScalar(v any) (any, error) {
	switch x := v.(type) {
	case bool:
		return x, nil
	case string:
		if len(x) > MediaOptionMaxString {
			return nil, fmt.Errorf("longer than %d bytes", MediaOptionMaxString)
		}
		if strings.IndexFunc(x, unicode.IsControl) >= 0 {
			return nil, errors.New("holds a control character")
		}
		return x, nil
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return nil, errors.New("not a finite number")
		}
		return x, nil
	case float32:
		return mediaScalar(float64(x))
	case int:
		return float64(x), nil
	case int64:
		return float64(x), nil
	case nil:
		return nil, errors.New("null is not a value — omit the key for the provider default")
	}
	return nil, fmt.Errorf("%T is not a string, number, or boolean", v)
}

// MediaOptionKind is the value shape one option takes.
type MediaOptionKind string

const (
	MediaOptionEnum    MediaOptionKind = "enum"
	MediaOptionInteger MediaOptionKind = "integer"
	MediaOptionNumber  MediaOptionKind = "number"
	MediaOptionBoolean MediaOptionKind = "boolean"
	MediaOptionString  MediaOptionKind = "string"
)

// MediaOptionDescriptor says what one option accepts. A provider reports
// which options an endpoint takes; the descriptor is the type that makes a
// value safe to send. An option without one is never sent.
type MediaOptionDescriptor struct {
	Key         string
	Label       string
	Description string
	Warning     string // a cost, privacy, or retrieval consequence to show beside it
	Kind        MediaOptionKind
	Values      []string // enum members; on integer/number a closed allowlist of decimal strings
	Min, Max    *float64 // integer and number bounds; nil = unbounded; a range only when Values is empty
	MaxLength   int      // string bytes; 0 = MediaOptionMaxString
}

// Check reports whether v is a value this option takes.
func (d MediaOptionDescriptor) Check(v any) error {
	switch d.Kind {
	case MediaOptionEnum:
		s, ok := v.(string)
		if !ok || !slices.Contains(d.Values, s) {
			return fmt.Errorf("must be one of %s", strings.Join(d.Values, ", "))
		}
	case MediaOptionBoolean:
		if _, ok := v.(bool); !ok {
			return errors.New("must be true or false")
		}
	case MediaOptionString:
		s, ok := v.(string)
		limit := d.MaxLength
		if limit <= 0 {
			limit = MediaOptionMaxString
		}
		if !ok || len(s) > limit {
			return fmt.Errorf("must be text of at most %d bytes", limit)
		}
	case MediaOptionInteger, MediaOptionNumber:
		n, ok := v.(float64)
		if !ok {
			return errors.New("must be a number")
		}
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return errors.New("must be a finite number")
		}
		if d.Kind == MediaOptionInteger && n != math.Trunc(n) {
			return errors.New("must be a whole number")
		}
		if len(d.Values) > 0 {
			// A closed numeric allowlist: decimal strings compare by
			// value, never by formatting.
			for _, s := range d.Values {
				if f, ok := parseDecimalValue(s); ok && f == n {
					return nil
				}
			}
			return fmt.Errorf("must be one of %s", strings.Join(d.Values, ", "))
		}
		if (d.Min != nil && n < *d.Min) || (d.Max != nil && n > *d.Max) {
			return fmt.Errorf("must be within %s", d.bounds())
		}
	default:
		return fmt.Errorf("has no known type")
	}
	return nil
}

func (d MediaOptionDescriptor) bounds() string {
	lo, hi := "−∞", "∞"
	if d.Min != nil {
		lo = fmt.Sprint(*d.Min)
	}
	if d.Max != nil {
		hi = fmt.Sprint(*d.Max)
	}
	return "[" + lo + ", " + hi + "]"
}

// intersectDescriptors narrows one option's descriptor to what every
// endpoint accepts: the same option key and kind, enum members every
// endpoint lists in the first endpoint's order, numeric allowlists
// sharing their decimal values or filtered inside continuous bounds, the
// tightest numeric bounds that still hold an integer when the kind
// demands one, the smallest positive string length. Either source is
// never mutated.
func intersectDescriptors(first MediaOptionDescriptor, rest ...MediaOptionDescriptor) (MediaOptionDescriptor, bool) {
	d := first
	d.Values = slices.Clone(d.Values)
	for _, o := range rest {
		if o.Key != d.Key || o.Kind != d.Kind {
			return MediaOptionDescriptor{}, false
		}
		switch d.Kind {
		case MediaOptionEnum:
			d.Values = slices.DeleteFunc(d.Values, func(v string) bool { return !slices.Contains(o.Values, v) })
			if len(d.Values) == 0 {
				return MediaOptionDescriptor{}, false
			}
		case MediaOptionInteger, MediaOptionNumber:
			// Values on a numeric kind is a closed decimal allowlist;
			// empty Values leaves min/max as the continuous range.
			switch {
			case len(d.Values) > 0 && len(o.Values) > 0:
				allowed := numericAllowlist(o.Values)
				d.Values = slices.DeleteFunc(d.Values, func(s string) bool {
					f, ok := parseDecimalValue(s)
					return !ok || !slices.Contains(allowed, f)
				})
				if len(d.Values) == 0 {
					return MediaOptionDescriptor{}, false
				}
			case len(d.Values) > 0:
				d.Values = slices.DeleteFunc(d.Values, func(s string) bool {
					f, ok := parseDecimalValue(s)
					return !ok || (o.Min != nil && f < *o.Min) || (o.Max != nil && f > *o.Max)
				})
				if len(d.Values) == 0 {
					return MediaOptionDescriptor{}, false
				}
			case len(o.Values) > 0:
				vals := slices.DeleteFunc(slices.Clone(o.Values), func(s string) bool {
					f, ok := parseDecimalValue(s)
					return !ok || (d.Min != nil && f < *d.Min) || (d.Max != nil && f > *d.Max)
				})
				if len(vals) == 0 {
					return MediaOptionDescriptor{}, false
				}
				d.Values = vals
			default:
				if o.Min != nil && (d.Min == nil || *o.Min > *d.Min) {
					d.Min = o.Min
				}
				if o.Max != nil && (d.Max == nil || *o.Max < *d.Max) {
					d.Max = o.Max
				}
				if d.Min != nil && d.Max != nil && *d.Min > *d.Max {
					return MediaOptionDescriptor{}, false
				}
				// An integer interval holding no whole number —
				// [1.2,1.7] — accepts nothing: the intersection is
				// empty even though min <= max.
				if d.Kind == MediaOptionInteger && !intervalHasInteger(d.Min, d.Max) {
					return MediaOptionDescriptor{}, false
				}
			}
			if len(d.Values) > 0 {
				// A discrete result is the allowlist alone; bounds
				// would read as a range the values do not promise.
				d.Min, d.Max = nil, nil
			}
		case MediaOptionString:
			if o.MaxLength > 0 && (d.MaxLength == 0 || o.MaxLength < d.MaxLength) {
				d.MaxLength = o.MaxLength
			}
		}
	}
	return d, true
}

// numericAllowlist parses a numeric descriptor's values for membership
// tests; entries that are not decimal numbers simply never match.
func numericAllowlist(values []string) []float64 {
	out := make([]float64, 0, len(values))
	for _, s := range values {
		if f, ok := parseDecimalValue(s); ok {
			out = append(out, f)
		}
	}
	return out
}

// intervalHasInteger reports whether the bounds — nil unbounded — hold a
// whole number.
func intervalHasInteger(min, max *float64) bool {
	lo, hi := math.Inf(-1), math.Inf(1)
	if min != nil {
		lo = *min
	}
	if max != nil {
		hi = *max
	}
	return math.Ceil(lo) <= math.Floor(hi)
}

// UnavailableMediaOption is an option a provider lists that NusaShell
// cannot send: its type is unverified, or the endpoint cannot be pinned.
type UnavailableMediaOption struct {
	Key    string
	Reason string
}

// MediaEndpoint is one upstream serving a model behind an aggregating
// provider, with the options it takes.
type MediaEndpoint struct {
	Slug string // key provider options are filed under
	Tag  string // routing pin; "" = this upstream cannot be pinned
	Name string
	// Nest names the object this upstream reads its provider options from
	// ("parameters" for Veo); "" = directly under the slug.
	Nest            string
	Options         []MediaOptionDescriptor // top-level request fields
	ProviderOptions []MediaOptionDescriptor // filed under Slug
	Unavailable     []UnavailableMediaOption
	// Studio is the endpoint's evidence report for call-owned studio
	// parameters and references. The zero value is every capability
	// unknown; only a source with verified evidence populates it.
	Studio StudioCapabilities
}

// MediaCapabilities is what a provider reports one media model can take.
// Aggregated providers list their upstreams; a direct provider lists at
// most one implicit endpoint with an empty slug. No endpoint at all means
// no option can be sent, and Reason says why.
type MediaCapabilities struct {
	Aggregated bool
	Endpoints  []MediaEndpoint
	Reason     string
	FetchedAt  time.Time
}

// Endpoint finds the upstream filed under slug — an exact match, never a
// prefix, since a slug is opaque.
func (c MediaCapabilities) Endpoint(slug string) (MediaEndpoint, bool) {
	for _, e := range c.Endpoints {
		if e.Slug == slug {
			return e, true
		}
	}
	return MediaEndpoint{}, false
}

// Common is the top-level options every endpoint takes, narrowed to what
// all of them accept — the only ones safe to send while the provider
// routes. A key an endpoint lacks, whose type differs, or whose evidence
// cannot intersect is left out; the narrowing is the same descriptor
// algebra the studio report intersects by, so one contract cannot diverge
// by caller.
func (c MediaCapabilities) Common() []MediaOptionDescriptor {
	if len(c.Endpoints) == 0 {
		return nil
	}
	var out []MediaOptionDescriptor
next:
	for _, d := range c.Endpoints[0].Options {
		rest := make([]MediaOptionDescriptor, 0, len(c.Endpoints)-1)
		for _, e := range c.Endpoints[1:] {
			i := slices.IndexFunc(e.Options, func(o MediaOptionDescriptor) bool { return o.Key == d.Key })
			if i < 0 {
				continue next
			}
			rest = append(rest, e.Options[i])
		}
		if common, ok := intersectDescriptors(d, rest...); ok {
			out = append(out, common)
		}
	}
	return out
}

// MediaRequestOptions are the options one generation request carries,
// after MediaCapabilities.Apply checked them: the pin, the top-level
// values, and the pinned upstream's provider options, nested as it reads
// them. Zero sends nothing and lets the provider route.
type MediaRequestOptions struct {
	Pin             string // routing tag; "" = the provider routes
	Slug            string // key ProviderOptions are filed under
	Values          map[string]any
	ProviderOptions map[string]any
}

func (r MediaRequestOptions) IsZero() bool {
	return r.Pin == "" && len(r.Values) == 0 && len(r.ProviderOptions) == 0
}

// Apply decides what o sends on these capabilities, failing closed: an
// option is sent only when the selected endpoint types it, a pin only when
// the upstream can be pinned. Provider options saved for an upstream that
// is not pinned stay saved and are not sent. The error names every
// option that cannot be sent and why.
func (c MediaCapabilities) Apply(o MediaOptions) (MediaRequestOptions, error) {
	if o.IsZero() {
		return MediaRequestOptions{}, nil
	}
	var errs []error
	check := func(path string, descs []MediaOptionDescriptor, unavailable []UnavailableMediaOption, values map[string]any, scope string) map[string]any {
		out := make(map[string]any, len(values))
		for _, k := range slices.Sorted(maps.Keys(values)) {
			i := slices.IndexFunc(descs, func(d MediaOptionDescriptor) bool { return d.Key == k })
			if i < 0 {
				reason := "is not an option " + scope + " takes"
				if j := slices.IndexFunc(unavailable, func(u UnavailableMediaOption) bool { return u.Key == k }); j >= 0 {
					reason = unavailable[j].Reason
				}
				errs = append(errs, fmt.Errorf("%s.%s %s", path, k, reason))
				continue
			}
			if err := descs[i].Check(values[k]); err != nil {
				errs = append(errs, fmt.Errorf("%s.%s %w", path, k, err))
				continue
			}
			out[k] = values[k]
		}
		return out
	}
	var out MediaRequestOptions
	switch {
	case o.endpoint == "" && !c.Aggregated && len(c.Endpoints) == 1:
		// A direct provider's one implicit endpoint. Provider options only
		// make sense under an aggregated upstream key; dropping them here
		// would hide that they cannot be sent.
		e := c.Endpoints[0]
		out.Values = check("options", e.Options, e.Unavailable, o.values, "this model")
		for slug := range o.providerOptions {
			errs = append(errs, fmt.Errorf("providerOptions.%s cannot be sent: this provider is not an aggregated router", slug))
		}
	case o.endpoint == "":
		if len(c.Endpoints) == 0 {
			errs = append(errs, fmt.Errorf("no option can be sent: %s", c.reason()))
			break
		}
		out.Values = check("options", c.Common(), nil, o.values, "every endpoint of this model")
	default:
		e, ok := c.Endpoint(o.endpoint)
		switch {
		case !ok:
			errs = append(errs, fmt.Errorf("endpoint %s no longer serves this model", o.endpoint))
		case e.Tag == "":
			errs = append(errs, fmt.Errorf("endpoint %s cannot be pinned", o.endpoint))
		default:
			out.Pin, out.Slug = e.Tag, e.Slug
			out.Values = check("options", e.Options, nil, o.values, "endpoint "+e.Slug)
			set := check("providerOptions."+e.Slug, e.ProviderOptions, e.Unavailable, o.providerOptions[e.Slug], "endpoint "+e.Slug)
			if len(set) > 0 {
				out.ProviderOptions = set
				if e.Nest != "" {
					out.ProviderOptions = map[string]any{e.Nest: set}
				}
			}
		}
	}
	if len(errs) > 0 {
		return MediaRequestOptions{}, errors.Join(errs...)
	}
	if len(out.Values) == 0 {
		out.Values = nil
	}
	return out, nil
}

func (c MediaCapabilities) reason() string {
	if c.Reason != "" {
		return c.Reason
	}
	return "the provider reports no generation options for this model"
}
