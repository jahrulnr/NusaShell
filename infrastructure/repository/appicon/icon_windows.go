//go:build windows

package repoappicon

import _ "embed"

// The Windows notification center draws a predominantly dark icon as its
// negative on a light plate, so the app icon's dark tile shows up red on
// white. Notifications there carry the NusaShell mark alone, on
// transparency, which the notification center draws as it is.
//
//go:embed nusashell-glyph.png
var icon []byte

// File is the icon's name inside the directory it is written to.
const File = "nusashell-glyph.png"
