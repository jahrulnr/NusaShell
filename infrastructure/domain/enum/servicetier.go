package enum

// ServiceTier is an OpenAI processing lane, sent as the request's
// service_tier. The owner picks it where an aggregator's upstream is picked,
// so it travels and is stored as the room's upstream pin. No pin sends no
// tier, which leaves the choice to the OpenAI project's own setting.
type ServiceTier string

const (
	ServiceTierStandard  ServiceTier = "default"
	ServiceTierFlex      ServiceTier = "flex"
	ServiceTierFast      ServiceTier = "priority" // OpenAI renamed it Fast; "priority" is still accepted
	ServiceTierUltrafast ServiceTier = "ultrafast"
)

func (t ServiceTier) String() string {
	return string(t)
}

// ParseServiceTier reports whether a pin names a tier. A pin left over from
// an aggregator ("DeepInfra") does not, and must never reach OpenAI.
func ParseServiceTier(v string) (ServiceTier, bool) {
	switch t := ServiceTier(v); t {
	case ServiceTierStandard, ServiceTierFlex, ServiceTierFast, ServiceTierUltrafast:
		return t, true
	}
	return "", false
}
