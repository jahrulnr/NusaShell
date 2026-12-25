//go:build !windows

package repoappicon

import _ "embed"

//go:embed nusashell.png
var icon []byte

// File is the icon's name inside the directory it is written to.
const File = "nusashell.png"
