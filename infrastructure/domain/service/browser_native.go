package service

import (
	"context"
	"errors"
)

// Native browser bridge failures. The bridge is a private, per-launch
// Electron MCP endpoint; these sentinels are the only errors its adapter
// reports, so callers never see wire details or server-supplied text.
var (
	// ErrInvalidConfig is an endpoint or credential the bridge contract
	// cannot accept.
	ErrInvalidConfig = errors.New("native browser bridge configuration is invalid")
	// ErrUnavailable is a bridge that cannot be reached or stopped
	// answering: transport failure, non-2xx status, or shutdown.
	ErrUnavailable = errors.New("native browser bridge is unavailable")
	// ErrInvalidResponse is a 200 answer that is not the negotiated MCP
	// shape: wrong ID, missing or malformed fields, bad content type.
	ErrInvalidResponse = errors.New("native browser bridge returned an invalid response")
	// ErrTabNotFound is the bridge's tab_not_found tool error: the tab is
	// closed or belongs to another room.
	ErrTabNotFound = errors.New("native browser tab no longer exists")
	// ErrOperation is any other tool-level failure the bridge reports.
	ErrOperation = errors.New("native browser operation failed")
)

// NativeBrowserTab is one native browser tab as the bridge reports it.
type NativeBrowserTab struct {
	TabID string `json:"tabId"`
	URL   string `json:"url"`
	Title string `json:"title"`
}

// NativeBrowserSnapshot is a tab plus its bounded main-frame text.
type NativeBrowserSnapshot struct {
	NativeBrowserTab
	Text      string `json:"text"`
	Truncated bool   `json:"truncated"`
}

// NativeBrowser drives the Electron shell's own browser windows through
// its private MCP bridge. Every call names the room the tab belongs to;
// the bridge scopes tabs per room and rejects foreign IDs.
type NativeBrowser interface {
	Open(ctx context.Context, roomID, url string) (NativeBrowserTab, error)
	List(ctx context.Context, roomID string) ([]NativeBrowserTab, error)
	Navigate(ctx context.Context, roomID, tabID, url string) (NativeBrowserTab, error)
	Show(ctx context.Context, roomID, tabID string) (NativeBrowserTab, error)
	Close(ctx context.Context, roomID, tabID string) error
	Snapshot(ctx context.Context, roomID, tabID string) (NativeBrowserSnapshot, error)
	Screenshot(ctx context.Context, roomID, tabID string) ([]byte, error)
}
