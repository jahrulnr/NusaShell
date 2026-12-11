package config

import (
	"fmt"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// NotificationsConfig controls desktop notifications on the machine the
// server runs on. Desktop and Sidekick are "on" or "off" — strings, since an
// explicit false would read as unset and fall back to the default. Events
// holds one "on"/"off" per notification category; an absent key means on.
type NotificationsConfig struct {
	Desktop  string            `json:"desktop" default:"on"`
	Sidekick string            `json:"sidekick" default:"off"`
	Events   map[string]string `json:"events,omitempty"`
}

func (c *NotificationsConfig) Normalize() { ApplyDefaults(c) }

func (c NotificationsConfig) validate() error {
	switch c.Desktop {
	case "on", "off":
	default:
		return fmt.Errorf("notifications.desktop must be on or off, got %q", c.Desktop)
	}
	switch c.Sidekick {
	case "on", "off":
	default:
		return fmt.Errorf("notifications.sidekick must be on or off, got %q", c.Sidekick)
	}
	for name, value := range c.Events {
		known := false
		for _, category := range dservice.NotificationCategories() {
			if string(category) == name {
				known = true
				break
			}
		}
		if !known {
			return fmt.Errorf("notifications.events.%q is not a notification category", name)
		}
		switch value {
		case "on", "off":
		default:
			return fmt.Errorf("notifications.events.%q must be on or off, got %q", name, value)
		}
	}
	return nil
}

// DesktopOn reports whether desktop notifications are wanted.
func (c NotificationsConfig) DesktopOn() bool { return c.Desktop != "off" }

// SidekickOn reports whether turns the owner did not ask for still notify in
// sidekick, worker, and watch rooms; the default keeps them silent.
func (c NotificationsConfig) SidekickOn() bool { return c.Sidekick == "on" }

// EventOn reports whether one notification category may send; a category the
// file never names stays on.
func (c NotificationsConfig) EventOn(name string) bool { return c.Events[name] != "off" }
