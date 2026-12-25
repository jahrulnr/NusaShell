package config

import (
	"testing"
	"time"
)

func TestBossWatchSwitchesDefaultOn(t *testing.T) {
	var c BossConfig
	c.Normalize()
	if c.WatchExit != "on" || c.WatchTurns != "on" || c.WatchDisk != "on" || c.WatchCrashes != "on" {
		t.Fatalf("watch switches must default on: %+v", c)
	}
	if !c.WatchExitOn() || !c.WatchTurnsOn() || !c.WatchDiskOn() || !c.WatchCrashesOn() {
		t.Fatal("Watch*On must report on")
	}
}

func TestBossWatchSwitchesRejectOtherValues(t *testing.T) {
	for _, tc := range []struct {
		name string
		set  func(*BossConfig)
		want string
	}{
		{"watch_exit", func(c *BossConfig) { c.WatchExit = "maybe" }, `boss.watch_exit must be on or off, got "maybe"`},
		{"watch_turns", func(c *BossConfig) { c.WatchTurns = "sometimes" }, `boss.watch_turns must be on or off, got "sometimes"`},
		{"watch_disk", func(c *BossConfig) { c.WatchDisk = "maybe" }, `boss.watch_disk must be on or off, got "maybe"`},
		{"watch_crashes", func(c *BossConfig) { c.WatchCrashes = "perhaps" }, `boss.watch_crashes must be on or off, got "perhaps"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := BossConfig{Enabled: "on", Heartbeat: "on", HeartbeatInterval: Duration(30 * time.Minute), Workspace: "/tmp/ws"}
			c.Normalize()
			tc.set(&c)
			if err := c.validate(); err == nil || err.Error() != tc.want {
				t.Fatalf("validate = %v, want %q", err, tc.want)
			}
		})
	}
}
