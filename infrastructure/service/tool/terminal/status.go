package toolexec

import (
	"fmt"
	"time"
)

// waitText renders a wait the way the model reads it — "120s", "200ms" —
// instead of Go's "2m0s".
func waitText(d time.Duration) string {
	if d%time.Second == 0 {
		return fmt.Sprintf("%.0fs", d.Seconds())
	}
	return d.String()
}
