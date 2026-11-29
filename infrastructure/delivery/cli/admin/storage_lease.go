package admin

import (
	"sync"

	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/repository/storagelease"
)

var buildVersion = struct {
	sync.RWMutex
	value string
}{value: "dev"}

// UseBuildVersion records the version the composition root was linked with so
// every storage holder record names the same binary version.
func UseBuildVersion(version string) {
	if version == "" {
		return
	}
	buildVersion.Lock()
	buildVersion.value = version
	buildVersion.Unlock()
}

func currentBuildVersion() string {
	buildVersion.RLock()
	defer buildVersion.RUnlock()
	return buildVersion.value
}

// AcquireStorageLease takes the ordinary shared lease and enforces the generic
// migration marker before any repository, database, or secret store opens.
// The effective config is canonicalized to the lease target so later storage
// opens cannot drift back through a symlink or dot-segment spelling.
func AcquireStorageLease(cfg *config.Config, role storagelease.Role) (*storagelease.Lease, error) {
	lease, err := storagelease.Acquire(cfg.Storage.Dir, storagelease.Shared, storagelease.Options{
		Role: role, Command: CLIName, Version: currentBuildVersion(),
	})
	if err != nil {
		return nil, err
	}
	if err := lease.CheckNoMarker(); err != nil {
		_ = lease.Close()
		return nil, err
	}
	cfg.Storage.Dir = lease.Path()
	return lease, nil
}
