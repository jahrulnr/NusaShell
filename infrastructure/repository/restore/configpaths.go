package reporestore

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/config"
)

// ConfigPaths extracts the absolute filesystem paths an archive's
// config.json names — the D5 set the restore preview flags when missing
// on this machine. storage.dir and the whole server section are
// machine-local and never reported; browser.dir left empty resolves
// under storage.dir at runtime, so it is skipped too.
//
// The document is decoded without Normalize so only paths the file
// actually names are returned — defaults are not "named".
func ConfigPaths(configJSON []byte) []string {
	var cfg config.Config
	if err := json.Unmarshal(configJSON, &cfg); err != nil {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	add := func(p string) {
		if p == "" {
			return
		}
		p = filepath.Clean(p)
		if !filepath.IsAbs(p) {
			if abs, err := filepath.Abs(p); err == nil {
				p = abs
			}
		}
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	if ws := strings.TrimSpace(cfg.Boss.Workspace); ws != "" {
		if dir, err := cfg.Boss.WorkspaceDir(); err == nil {
			add(dir)
		}
	}
	if ws := strings.TrimSpace(cfg.Chats.Workspace); ws != "" {
		if dir, err := cfg.Chats.WorkspaceDir(); err == nil {
			add(dir)
		}
	}
	if ws := strings.TrimSpace(cfg.Automation.Workspace); ws != "" {
		if dir, err := cfg.Automation.WorkspaceDir(); err == nil {
			add(dir)
		}
	}
	if dir := strings.TrimSpace(cfg.Browser.Dir); dir != "" {
		add(browserDir(dir))
	}
	sort.Strings(out)
	return out
}

// browserDir mirrors the runtime resolution (cmd/nusashell's
// browserProfileDir): "~" is the owner's home; anything else is used as
// given, made absolute so the preview can stat it.
func browserDir(dir string) string {
	if dir == "~" || strings.HasPrefix(dir, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			dir = filepath.Join(home, strings.TrimPrefix(strings.TrimPrefix(dir, "~"), "/"))
		}
	}
	if !filepath.IsAbs(dir) {
		if abs, err := filepath.Abs(dir); err == nil {
			dir = abs
		}
	}
	return dir
}
