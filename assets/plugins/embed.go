// Package plugins embeds the marketplace that ships with NusaShell: the
// Recommended list on the Plugins page. An entry is an ordinary plugin
// package; an entry hosted elsewhere must be pinned to an exact version.
package plugins

import (
	"embed"
	"io/fs"
)

//go:embed all:.claude-plugin all:home-assistant all:email all:kiwi-flights
var embedded embed.FS

// Recommended returns the embedded marketplace, rooted at its manifest.
func Recommended() fs.FS { return embedded }
