package valueobject

import "time"

// PlanUsage is how much of an agent's subscription allowance is spent, as the
// provider reports it. Primary is the short or headline window (a 5-hour
// session, or Cursor's Auto bucket); Secondary is the long one (a week or a
// billing cycle, or Cursor's API bucket). Either may be nil. Others are
// windows beyond those two rings, shown only in the detail text.
type PlanUsage struct {
	Provider  string // "claude", "codex", "cursor", "opencode" — which reader produced it
	Plan      string // provider's plan label ("pro", "free", "Pro"); may be empty
	Primary   *UsageWindow
	Secondary *UsageWindow
	Others    []UsageWindow
}

type UsageWindow struct {
	Label       string        // set only when the window is a bucket, not a time span ("Auto", "API")
	UsedPercent float64       // clamped 0..100
	Window      time.Duration // 0 when unknown
	ResetsAt    time.Time     // zero when unknown
}
