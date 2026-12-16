package enum

// MaintenanceStatus is how the last nightly memory pass ended: it never
// ran, it finished, it finished having nothing to do, or it failed.
type MaintenanceStatus string

const (
	MaintenanceNever   MaintenanceStatus = "never"
	MaintenanceOK      MaintenanceStatus = "ok"
	MaintenanceSkipped MaintenanceStatus = "skipped"
	MaintenanceFailed  MaintenanceStatus = "failed"
)

func (s MaintenanceStatus) String() string { return string(s) }

func ParseMaintenanceStatus(v string) (MaintenanceStatus, bool) {
	switch s := MaintenanceStatus(v); s {
	case MaintenanceNever, MaintenanceOK, MaintenanceSkipped, MaintenanceFailed:
		return s, true
	}
	return "", false
}
