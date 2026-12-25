package service

import (
	"bytes"
	"testing"
)

func TestNewBrowserIconReadsTheTypeFromTheBytes(t *testing.T) {
	png := []byte("\x89PNG\r\n\x1a\n0000")
	for _, tc := range []struct {
		name, data, want string
	}{
		{"png", string(png), "image/png"},
		{"ico", "\x00\x00\x01\x00\x01\x00", "image/x-icon"},
		{"svg", `<svg xmlns="http://www.w3.org/2000/svg"/>`, "image/svg+xml"},
		{"svg after a declaration", "\xef\xbb\xbf<?xml version=\"1.0\"?>\n<!-- x --><svg/>", "image/svg+xml"},
		{"a page that draws an svg", `<!DOCTYPE html><html><body><svg/></body></html>`, ""},
		{"json", `{"svg":"<svg"}`, ""},
		{"nothing", "", ""},
		{"too large", string(append(png, bytes.Repeat([]byte{0}, MaxBrowserIconBytes)...)), ""},
	} {
		icon, ok := NewBrowserIcon([]byte(tc.data))
		if icon.MediaType != tc.want || ok != (tc.want != "") || ok != (len(icon.ID) == 16) {
			t.Errorf("%s = %q %q %v, want %q", tc.name, icon.MediaType, icon.ID, ok, tc.want)
		}
	}
	a, _ := NewBrowserIcon(png)
	b, _ := NewBrowserIcon(append(png, 1))
	if a.ID == b.ID {
		t.Error("two icons share an id")
	}
}
