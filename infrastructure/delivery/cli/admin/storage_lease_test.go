package admin

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/repository/storagelease"
)

// storageTempDir puts storage fixtures on a filesystem the lease certifies.
// The default os.TempDir is tmpfs on some Linux hosts, which is deliberately
// rejected by the production lease contract.
func storageTempDir(t *testing.T) string {
	t.Helper()
	candidates := []string{os.TempDir(), "/var/tmp"}
	if home, err := os.UserHomeDir(); err == nil {
		candidates = append(candidates, home)
	}
	for _, base := range candidates {
		dir, err := os.MkdirTemp(base, "nusashell-admin-storage-")
		if err != nil {
			continue
		}
		lease, err := storagelease.Acquire(filepath.Join(dir, "probe"), storagelease.Shared, storagelease.Options{
			Role: storagelease.RoleStorageCLI, Command: "nusashell-test", Version: "test",
		})
		if err == nil {
			_ = lease.Close()
			t.Cleanup(func() { _ = os.RemoveAll(dir) })
			return dir
		}
		_ = os.RemoveAll(dir)
	}
	t.Skip("no certified local filesystem is available for storage-backed admin tests")
	return ""
}
