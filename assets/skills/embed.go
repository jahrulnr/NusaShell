// Package skills embeds NusaShell's builtin agent skills.
package skills

import (
	"embed"
	"io/fs"
)

//go:embed all:skill-creator all:nusashell all:coding-workflow all:playrole all:media-generation all:board all:ai-provider-integration all:humanizer all:prompt-engineer all:mcp-creator all:computer-use all:hatch-pet all:morning-brief all:quick-capture all:weekly-review all:ui-design all:server-ops all:data-analysis all:office-files all:office-writing
var embedded embed.FS

// Builtins returns the embedded skill tree for application installation.
func Builtins() fs.FS { return embedded }
