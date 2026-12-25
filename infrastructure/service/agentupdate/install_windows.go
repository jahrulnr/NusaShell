//go:build windows

package agentupdate

import (
	"context"
	"errors"
)

// install refuses on Windows: npm's global layout there is shimmed, not
// the Unix layout Inspect recognizes, so there is nothing safe to run.
func (n *NPM) install(context.Context, string, string, string) error {
	return errors.New("agentupdate: npm install is not supported on windows")
}
