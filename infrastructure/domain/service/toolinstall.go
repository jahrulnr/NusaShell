package service

import (
	"context"
	"errors"
)

// The runtimes NusaShell offers to install for a plugin's servers.
const (
	ToolNode = "node"
	ToolUV   = "uv"
)

// ToolOffer reports one runtime on this machine and what installing it would
// do, in words the owner decides on. Steps are the changes it makes, in order.
type ToolOffer struct {
	Tool       string   `json:"tool"`
	Title      string   `json:"title"`
	Installed  bool     `json:"installed"`
	Version    string   `json:"version,omitempty"`
	CanInstall bool     `json:"canInstall"`
	Method     string   `json:"method,omitempty"`
	Steps      []string `json:"steps,omitempty"`
	Guide      string   `json:"guide,omitempty"`
	GuideURL   string   `json:"guideUrl,omitempty"`
}

// ToolInstaller installs runtimes for the owner's own user, never system-wide
// and never over one that is there.
type ToolInstaller interface {
	Offer(ctx context.Context, tool string) (ToolOffer, error)
	Install(ctx context.Context, tool string) (ToolOffer, error)
}

var (
	ErrToolUnknown        = errors.New("no such runtime")
	ErrToolInstallRunning = errors.New("an installation is already running")
	ErrToolInstallManual  = errors.New("this runtime needs to be installed by hand on this machine")
)
