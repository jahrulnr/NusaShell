// Package web embeds the WebUI assets into the binary so the built
// nusashell executable serves the interface without the source tree.
package web

import "embed"

//go:embed index.html app.js document.html document.js theme.js favicon.svg styles lib components vendor
var Assets embed.FS
