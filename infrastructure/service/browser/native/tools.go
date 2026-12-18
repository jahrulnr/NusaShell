package native

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"regexp"
	"strings"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/service/mcp"
)

const (
	// maxPNGBytes caps a decoded screenshot.
	maxPNGBytes = 4 << 20
	// tabNotFoundPrefix is the bridge's tool-error prefix for a missing or
	// foreign tab; it is the only server text this adapter reads.
	tabNotFoundPrefix = "tab_not_found:"
)

var (
	tabIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	pngSignature = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}
)

// Open creates and shows a tab on url in the room's native browser.
func (c *Client) Open(ctx context.Context, roomID, url string) (dservice.NativeBrowserTab, error) {
	res, err := c.callTool(ctx, "native_browser_open", openArgs{RoomID: roomID, URL: url})
	if err != nil {
		return dservice.NativeBrowserTab{}, err
	}
	var out tabJSON
	if err := structured(res.StructuredContent, &out); err != nil {
		return dservice.NativeBrowserTab{}, err
	}
	return out.tab()
}

// List returns the room's native tabs; an empty room is an empty list.
func (c *Client) List(ctx context.Context, roomID string) ([]dservice.NativeBrowserTab, error) {
	res, err := c.callTool(ctx, "native_browser_list", roomArgs{RoomID: roomID})
	if err != nil {
		return nil, err
	}
	var out struct {
		Tabs *[]tabJSON `json:"tabs"`
	}
	if err := structured(res.StructuredContent, &out); err != nil {
		return nil, err
	}
	if out.Tabs == nil {
		return nil, dservice.ErrInvalidResponse
	}
	tabs := make([]dservice.NativeBrowserTab, 0, len(*out.Tabs))
	for _, t := range *out.Tabs {
		tab, err := t.tab()
		if err != nil {
			return nil, err
		}
		tabs = append(tabs, tab)
	}
	return tabs, nil
}

// Navigate loads url in the room's tab and returns its new metadata.
func (c *Client) Navigate(ctx context.Context, roomID, tabID, url string) (dservice.NativeBrowserTab, error) {
	res, err := c.callTool(ctx, "native_browser_navigate", navigateArgs{RoomID: roomID, TabID: tabID, URL: url})
	if err != nil {
		return dservice.NativeBrowserTab{}, err
	}
	var out tabJSON
	if err := structured(res.StructuredContent, &out); err != nil {
		return dservice.NativeBrowserTab{}, err
	}
	return out.tab()
}

// Show brings the room's tab to the foreground and returns its metadata.
func (c *Client) Show(ctx context.Context, roomID, tabID string) (dservice.NativeBrowserTab, error) {
	res, err := c.callTool(ctx, "native_browser_show", tabArgs{RoomID: roomID, TabID: tabID})
	if err != nil {
		return dservice.NativeBrowserTab{}, err
	}
	var out tabJSON
	if err := structured(res.StructuredContent, &out); err != nil {
		return dservice.NativeBrowserTab{}, err
	}
	return out.tab()
}

// Close destroys the room's tab.
func (c *Client) Close(ctx context.Context, roomID, tabID string) error {
	res, err := c.callTool(ctx, "native_browser_close", tabArgs{RoomID: roomID, TabID: tabID})
	if err != nil {
		return err
	}
	var out struct {
		Closed *bool `json:"closed"`
	}
	if err := structured(res.StructuredContent, &out); err != nil {
		return err
	}
	if out.Closed == nil || !*out.Closed {
		return dservice.ErrInvalidResponse
	}
	return nil
}

// Snapshot reads the tab's bounded main-frame text.
func (c *Client) Snapshot(ctx context.Context, roomID, tabID string) (dservice.NativeBrowserSnapshot, error) {
	res, err := c.callTool(ctx, "native_browser_snapshot", tabArgs{RoomID: roomID, TabID: tabID})
	if err != nil {
		return dservice.NativeBrowserSnapshot{}, err
	}
	var out struct {
		TabID     *string `json:"tabId"`
		URL       *string `json:"url"`
		Title     *string `json:"title"`
		Text      *string `json:"text"`
		Truncated *bool   `json:"truncated"`
	}
	if err := structured(res.StructuredContent, &out); err != nil {
		return dservice.NativeBrowserSnapshot{}, err
	}
	if out.TabID == nil || out.URL == nil || out.Title == nil || out.Text == nil || out.Truncated == nil ||
		!tabIDPattern.MatchString(*out.TabID) {
		return dservice.NativeBrowserSnapshot{}, dservice.ErrInvalidResponse
	}
	return dservice.NativeBrowserSnapshot{
		NativeBrowserTab: dservice.NativeBrowserTab{TabID: *out.TabID, URL: *out.URL, Title: *out.Title},
		Text:             *out.Text,
		Truncated:        *out.Truncated,
	}, nil
}

// Screenshot captures the tab's visible frame as PNG bytes.
func (c *Client) Screenshot(ctx context.Context, roomID, tabID string) ([]byte, error) {
	res, err := c.callTool(ctx, "native_browser_screenshot", tabArgs{RoomID: roomID, TabID: tabID})
	if err != nil {
		return nil, err
	}
	for _, block := range res.Content {
		if block.Type != "image" {
			continue
		}
		if block.MimeType != "image/png" {
			return nil, dservice.ErrInvalidResponse
		}
		png, err := base64.StdEncoding.DecodeString(block.Data)
		if err != nil || len(png) > maxPNGBytes || len(png) < len(pngSignature) ||
			!bytes.Equal(png[:len(pngSignature)], pngSignature) {
			return nil, dservice.ErrInvalidResponse
		}
		return png, nil
	}
	return nil, dservice.ErrInvalidResponse
}

type roomArgs struct {
	RoomID string `json:"roomId"`
}

type openArgs struct {
	RoomID string `json:"roomId"`
	URL    string `json:"url"`
}

type tabArgs struct {
	RoomID string `json:"roomId"`
	TabID  string `json:"tabId"`
}

type navigateArgs struct {
	RoomID string `json:"roomId"`
	TabID  string `json:"tabId"`
	URL    string `json:"url"`
}

// toolResult is the tools/call result: content blocks, the typed
// structuredContent the data operations read, and the isError flag. Output
// metadata is not modeled — it is never trusted.
type toolResult struct {
	IsError           bool            `json:"isError"`
	Content           []mcp.Content   `json:"content"`
	StructuredContent json.RawMessage `json:"structuredContent"`
}

func (c *Client) callTool(ctx context.Context, name string, args any) (toolResult, error) {
	params := struct {
		Name      string `json:"name"`
		Arguments any    `json:"arguments"`
	}{Name: name, Arguments: args}
	var res toolResult
	if err := c.request(ctx, "tools/call", params, &res); err != nil {
		return toolResult{}, err
	}
	if res.IsError {
		return toolResult{}, toolFailure(res.Content)
	}
	return res, nil
}

// toolFailure maps a tool error to the port's sentinels. Only the
// tab_not_found prefix is read; every other server message collapses to
// ErrOperation.
func toolFailure(content []mcp.Content) error {
	for _, block := range content {
		if block.Type != "text" {
			continue
		}
		if strings.HasPrefix(block.Text, tabNotFoundPrefix) {
			return dservice.ErrTabNotFound
		}
		break
	}
	return dservice.ErrOperation
}

// tabJSON is the bridge's tab shape; pointer fields tell a missing key from
// an empty string.
type tabJSON struct {
	TabID *string `json:"tabId"`
	URL   *string `json:"url"`
	Title *string `json:"title"`
}

func (t tabJSON) tab() (dservice.NativeBrowserTab, error) {
	if t.TabID == nil || t.URL == nil || t.Title == nil || !tabIDPattern.MatchString(*t.TabID) {
		return dservice.NativeBrowserTab{}, dservice.ErrInvalidResponse
	}
	return dservice.NativeBrowserTab{TabID: *t.TabID, URL: *t.URL, Title: *t.Title}, nil
}

// structured decodes structuredContent, reporting any malformed payload as
// ErrInvalidResponse.
func structured(raw json.RawMessage, out any) error {
	if err := json.Unmarshal(raw, out); err != nil {
		return dservice.ErrInvalidResponse
	}
	return nil
}
