//go:build !linux && !windows

package system

import (
	"errors"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// WorkloadBlock answers no delegation diagnosis on a host without systemd
// user controllers: there local launches run unwrapped and are never
// refused for a boundary.
func WorkloadBlock() *dservice.WorkloadBlock { return nil }

// RunWorkloadExec is the own-cgroup boundary's helper, which exists only
// on linux: here the hidden `workload-exec` command refuses.
func RunWorkloadExec([]string) error {
	return errors.New("workload-exec is available on linux only")
}
