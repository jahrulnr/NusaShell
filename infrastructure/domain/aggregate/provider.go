package aggregate

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// Provider is the aggregate root for a configured endpoint surface: identity,
// wire style, endpoint, credential, and the catalog of models it can serve.
// A provider may translate paradigms internally — e.g. OpenRouter accepts an
// OpenAI-style request and routes it to a messages-style backend — so the
// same model id can be spoken to through different styles depending on the
// provider chosen. The declared style is the catalog's default; a Model may
// pin its own style for mixed-protocol endpoints (see Model.WireStyle).
type Provider struct {
	id         string
	name       string // optional
	style      enum.Style
	endpoint   string
	credential valueobject.Credential // optional sign-in material
	models     []entity.Model
	stream     bool
	// aggregator is the self-hosted software the provider runs when it
	// serves many upstreams; AggregatorNone for every other provider.
	aggregator enum.Aggregator
	// balanceThresholds are the owner's warn/bad levels for a
	// billing-based provider's balance reading; unset for every other
	// provider and whenever the owner has not configured them.
	balanceThresholds valueobject.BalanceThresholds
}

func NewProvider(id, name, endpoint string, style enum.Style) (Provider, error) {
	g := Provider{id: id, name: name, endpoint: endpoint, style: style, stream: true}
	return g, g.validate()
}

func (g Provider) validate() error {
	if g.id == "" { // providers are configured, named things — never minted
		return errors.New("id is required")
	}
	if _, err := valueobject.NewID("prov", g.id); err != nil {
		return err
	}
	// The endpoint is the base every provider call is built from. A
	// relative or non-http(s) value cannot produce a request — accept it
	// here and every later send fails as an opaque network error.
	u, err := url.Parse(g.endpoint)
	if err != nil || !u.IsAbs() || u.Hostname() == "" ||
		(!strings.EqualFold(u.Scheme, "http") && !strings.EqualFold(u.Scheme, "https")) {
		return fmt.Errorf("endpoint %q must be an absolute http(s) URL", g.endpoint)
	}
	// Userinfo is secret material sitting in the base URL. The endpoint
	// is stored and projected to the browser and to logs; credentials
	// belong in Credential, which is the field that stays out of that path.
	if u.User != nil {
		return fmt.Errorf("endpoint %q must not carry user info", g.endpoint)
	}
	// Adapters append their own path to this base — a stored query or
	// fragment lands mid-URL on every send ("...?api-version=x/chat/
	// completions"), so a save that looks valid is broken everywhere.
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return fmt.Errorf("endpoint %q must not carry a query or fragment", g.endpoint)
	}
	// url.Parse accepts a port outside the TCP range, and Port() returns
	// "" both when the URL has no port and when a colon introduces an
	// empty one (`https://host:`). The empty form is not "no port" — it
	// cannot be dialed — so the colon itself is what decides.
	if port, ok := endpointPort(u.Host); ok {
		n, convErr := strconv.Atoi(port)
		if convErr != nil || n < 1 || n > 65535 {
			return fmt.Errorf("endpoint %q port must be between 1 and 65535", g.endpoint)
		}
	}
	if _, ok := enum.ParseStyle(g.style.String()); !ok {
		return fmt.Errorf("style %q is invalid", g.style)
	}
	return nil
}

// endpointPort reports a port the host explicitly introduced with a
// colon. An IPv6 literal keeps its colons inside brackets, so only the
// suffix after ']' counts. The returned port may be empty — that is the
// trailing-colon form, which is present and invalid.
func endpointPort(host string) (string, bool) {
	if strings.HasPrefix(host, "[") {
		end := strings.LastIndex(host, "]")
		if end < 0 {
			return "", false
		}
		rest := host[end+1:]
		if rest == "" || rest[0] != ':' {
			return "", false
		}
		return rest[1:], true
	}
	i := strings.LastIndex(host, ":")
	if i < 0 {
		return "", false
	}
	return host[i+1:], true
}

func (g *Provider) SetCredential(c valueobject.Credential) { g.credential = c }

// SetModels replaces the catalog of models this provider can serve.
func (g *Provider) SetModels(models []entity.Model) {
	g.models = models
}

// SetAggregator declares the self-hosted aggregator software the
// provider runs; a value outside the enum is refused.
func (g *Provider) SetAggregator(a enum.Aggregator) error {
	if _, ok := enum.ParseAggregator(a.String()); !ok {
		return fmt.Errorf("unknown aggregator %q", a)
	}
	g.aggregator = a
	return nil
}

func (g *Provider) EnableStream()  { g.stream = true }
func (g *Provider) DisableStream() { g.stream = false }

func (g Provider) ID() string                         { return g.id }
func (g Provider) Name() string                       { return g.name }
func (g Provider) Style() enum.Style                  { return g.style }
func (g Provider) Endpoint() string                   { return g.endpoint }
func (g Provider) Credential() valueobject.Credential { return g.credential }
func (g Provider) Models() []entity.Model             { return g.models }

// Model returns the catalog entry matching id — the resume path resolves
// Conversation.ModelID() through it.
func (g Provider) Model(id string) (entity.Model, bool) {
	for _, m := range g.models {
		if m.ID() == id {
			return m, true
		}
	}
	return entity.Model{}, false
}
func (g Provider) StreamMode() bool { return g.stream }

func (g Provider) Aggregator() enum.Aggregator { return g.aggregator }

// BalanceThresholds are the owner's warn/bad balance levels — the value a
// balance reading's tone is computed against at return time.
func (g Provider) BalanceThresholds() valueobject.BalanceThresholds {
	return g.balanceThresholds
}

// WithBalanceThresholds returns a copy of the provider carrying the given
// thresholds. The value must come from valueobject.NewBalanceThresholds —
// the aggregate does not re-validate it, the same trust it places in the
// entity.Model values SetModels receives.
func (g Provider) WithBalanceThresholds(t valueobject.BalanceThresholds) Provider {
	g.balanceThresholds = t
	return g
}

// APIFamily names the family of HTTP API this provider exposes — what its
// model list and its generation surfaces are made of. It is read off the
// endpoint, never off style: a style is the wire one text request takes,
// and an OpenAI-compatible aggregator takes an Anthropic-shaped /messages
// request while the rest of its surface stays OpenAI-shaped. Reading such
// a provider as Anthropic imports another id space
// ("anthropic/openai/gpt-…"), which none of its endpoints can send.
//
// Only Anthropic's own host is the Anthropic family. A generateContent
// base is the Gemini one because that wire addresses the model in the
// path (POST {endpoint}/models/{id}:generateContent) — no other family
// can answer it, so the declared style is evidence there.
func (g Provider) APIFamily() enum.APIFamily {
	switch {
	case enum.Anthropic.MatchesEndpoint(g.endpoint):
		return enum.APIAnthropic
	case g.style == enum.StyleGenerateContent:
		return enum.APIGemini
	}
	return enum.APIOpenAI
}

// ServiceKind classifies the endpoint's billing service — the identity a
// model call captures at dispatch so telemetry can keep "OpenAI" the API
// and "OpenAI" the ChatGPT plan apart after the endpoint is edited. The
// match is the exact endpoint host, never the provider or model name;
// every other endpoint is other. An agent call has no provider endpoint
// and stays unknown — the caller writes that, not this method.
func (p *Provider) ServiceKind() enum.ProviderService {
	switch {
	case enum.ChatGPT.MatchesEndpoint(p.endpoint):
		return enum.ServiceChatGPTPlan
	case enum.OpenAI.MatchesEndpoint(p.endpoint):
		return enum.ServiceOpenAIAPI
	}
	return enum.ServiceOther
}

// ServiceLabel names the known service an endpoint belongs to, so a
// surface can tell same-named providers apart — "OpenAI" the API and
// "OpenAI" the ChatGPT plan share a name but not an endpoint. It is read
// off the exact endpoint host, never off the provider or model name, and
// stays empty for every other endpoint.
func (p *Provider) ServiceLabel() string {
	switch p.ServiceKind() {
	case enum.ServiceChatGPTPlan:
		return "ChatGPT plan"
	case enum.ServiceOpenAIAPI:
		return "OpenAI API"
	}
	return ""
}
