package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// BossConfig tunes NusaBoss, the installation's resident assistant: the one
// folder it works in, and its heartbeat. Heartbeat is "on" or "off" — a
// string, since an explicit false would read as unset and fall back to the
// default.
type BossConfig struct {
	// Enabled switches the resident assistant's watching on or off. The room
	// itself stays usable while it is off.
	Enabled string `json:"enabled" default:"on"`
	// Workspace is the folder NusaBoss works in. A leading "~" is the
	// owner's home directory.
	Workspace string `json:"workspace" default:"~/nusashell/workspace"`
	// Heartbeat switches the periodic check on or off.
	Heartbeat string `json:"heartbeat" default:"on"`
	// HeartbeatInterval is the time between heartbeat ticks. A tick due
	// while NusaBoss is working is dropped, never queued.
	HeartbeatInterval Duration `json:"heartbeat_interval" default:"30m"`
	// WatchExit switches the report of a previous NusaShell process that
	// ended without its shutdown on or off.
	WatchExit string `json:"watch_exit" default:"on"`
	// WatchTurns switches the report of a runtime or an automation that keeps
	// failing on or off. NusaBoss's own failures are reported to the owner
	// either way.
	WatchTurns string `json:"watch_turns" default:"on"`
	// WatchDisk switches the data disk's free-space report on or off.
	WatchDisk string `json:"watch_disk" default:"on"`
	// WatchCrashes switches the report of crashes in the host's crash log on
	// or off.
	WatchCrashes string `json:"watch_crashes" default:"on"`
}

// MinHeartbeatInterval bounds the heartbeat: every tick is a model turn.
const MinHeartbeatInterval = 5 * time.Minute

func (c *BossConfig) Normalize() {
	c.Workspace = strings.TrimSpace(c.Workspace)
	if c.HeartbeatInterval < 0 {
		c.HeartbeatInterval = 0
	}
	ApplyDefaults(c)
}

func (c BossConfig) validate() error {
	switch c.Enabled {
	case "on", "off":
	default:
		return fmt.Errorf("boss.enabled must be on or off, got %q", c.Enabled)
	}
	switch c.Heartbeat {
	case "on", "off":
	default:
		return fmt.Errorf("boss.heartbeat must be on or off, got %q", c.Heartbeat)
	}
	if time.Duration(c.HeartbeatInterval) < MinHeartbeatInterval {
		return fmt.Errorf("boss.heartbeat_interval must be at least %s, got %s", MinHeartbeatInterval, time.Duration(c.HeartbeatInterval))
	}
	switch c.WatchExit {
	case "on", "off":
	default:
		return fmt.Errorf("boss.watch_exit must be on or off, got %q", c.WatchExit)
	}
	switch c.WatchTurns {
	case "on", "off":
	default:
		return fmt.Errorf("boss.watch_turns must be on or off, got %q", c.WatchTurns)
	}
	switch c.WatchDisk {
	case "on", "off":
	default:
		return fmt.Errorf("boss.watch_disk must be on or off, got %q", c.WatchDisk)
	}
	switch c.WatchCrashes {
	case "on", "off":
	default:
		return fmt.Errorf("boss.watch_crashes must be on or off, got %q", c.WatchCrashes)
	}
	if w := c.Workspace; w != "~" && !strings.HasPrefix(w, "~/") && !filepath.IsAbs(w) {
		return fmt.Errorf("boss.workspace must be an absolute path or start with ~/, got %q", w)
	}
	return nil
}

// EnabledOn reports whether NusaBoss watches at all.
func (c BossConfig) EnabledOn() bool { return c.Enabled != "off" }

// HeartbeatOn reports whether periodic heartbeat ticks are wanted.
func (c BossConfig) HeartbeatOn() bool { return c.Heartbeat != "off" }

// WatchExitOn reports whether an unclean exit of NusaShell is reported.
func (c BossConfig) WatchExitOn() bool { return c.WatchExit != "off" }

// WatchTurnsOn reports whether failing turns and automations are reported.
func (c BossConfig) WatchTurnsOn() bool { return c.WatchTurns != "off" }

// WatchDiskOn reports whether a filling data disk is reported.
func (c BossConfig) WatchDiskOn() bool { return c.WatchDisk != "off" }

// WatchCrashesOn reports whether crashes in the host's crash log are reported.
func (c BossConfig) WatchCrashesOn() bool { return c.WatchCrashes != "off" }

// WorkspaceDir resolves the workspace to an absolute path, expanding "~"
// against the owner's home directory.
func (c BossConfig) WorkspaceDir() (string, error) {
	return expandWorkspace("boss.workspace", c.Workspace)
}

// expandWorkspace resolves a configured workspace folder — the resident
// assistant's and every chat's share the rule: "~" is the owner's home
// directory, anything else is a path cleaned as it is. key names the
// setting, so a home lookup that fails says which folder it was for.
func expandWorkspace(key, workspace string) (string, error) {
	if workspace == "~" || strings.HasPrefix(workspace, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("resolve home for %s: %w", key, err)
		}
		return filepath.Join(home, strings.TrimPrefix(workspace, "~")), nil
	}
	return filepath.Clean(workspace), nil
}
