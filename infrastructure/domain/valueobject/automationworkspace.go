package valueobject

import (
	"encoding/hex"
	"fmt"
	"path/filepath"
	"strings"
)

// AutomationWorkspaceDir returns the isolated child directory root gives one
// automation. Generated automation ids keep their shape; any other valid id
// is hex-encoded so separators and platform aliases cannot escape or collide
// under the root.
func AutomationWorkspaceDir(root, id string) (string, error) {
	if err := ValidID(id); err != nil {
		return "", fmt.Errorf("automation id: %w", err)
	}
	if !filepath.IsAbs(root) {
		return "", fmt.Errorf("automation workspace root must be absolute")
	}
	if !(len(id) > 3 && strings.HasPrefix(id, "au_") && strings.Trim(id[3:], "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567") == "") {
		id = "id-" + hex.EncodeToString([]byte(id))
	}
	return filepath.Join(root, id), nil
}

// AutomationRoom reports whether an automation-owned room still belongs to
// the owner's automation group: a project move takes precedence over the
// automation marker.
func AutomationRoom(automationID, projectID string) bool {
	return automationID != "" && projectID == ""
}
