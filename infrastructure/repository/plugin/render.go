package repoplugin

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/template"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// RenderFiles is the PluginFiles port's renderer: every files entry names an
// output file and a template inside the package. Templates see the plugin's
// non-secret settings plus GOOS; a missing key fails the render rather than
// writing a half-configured file, and a secret can never reach the output
// because secret values are absent from data by construction.
func (r *Repository) RenderFiles(ctx context.Context, pkgDir, outDir string, files map[string]string, data map[string]string) error {
	if len(files) == 0 {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.MkdirAll(outDir, 0o700); err != nil {
		return err
	}
	funcs := template.FuncMap{
		"q": func(s string) string {
			b, _ := json.Marshal(s)
			return string(b)
		},
		"server": func(protocol, address string) string {
			if rest, ok := strings.CutPrefix(address, "starttls://"); ok {
				return protocol + "://" + rest
			}
			return address
		},
		"starttls": func(address string) bool { return strings.HasPrefix(address, "starttls://") },
	}
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return err
		}
		tmplPath, err := confinedPath(pkgDir, files[name], "files."+name)
		if err != nil {
			return err
		}
		raw, err := os.ReadFile(tmplPath)
		if err != nil {
			return fmt.Errorf("plugin file %s: %w", name, err)
		}
		tmpl, err := template.New(name).Funcs(funcs).Option("missingkey=error").Parse(string(raw))
		if err != nil {
			return fmt.Errorf("plugin file %s: %w", name, err)
		}
		var buf bytes.Buffer
		if err := tmpl.Execute(&buf, data); err != nil {
			return fmt.Errorf("plugin file %s: %w", name, err)
		}
		if err := writeIfChanged(filepath.Join(outDir, name), buf.Bytes()); err != nil {
			return err
		}
	}
	return nil
}

// ScratchDir is the PluginFiles port's temporary-directory primitive.
func (r *Repository) ScratchDir(id valueobject.PluginID) (string, func(), error) {
	dataDir, err := r.DataDir(id)
	if err != nil {
		return "", nil, err
	}
	dir, err := os.MkdirTemp(dataDir, ".check-")
	if err != nil {
		return "", nil, err
	}
	return dir, func() { os.RemoveAll(dir) }, nil
}

// writeIfChanged writes content to path atomically at 0600, skipping the
// write entirely when the file already holds it.
func writeIfChanged(path string, content []byte) error {
	if existing, err := os.ReadFile(path); err == nil && bytes.Equal(existing, content) {
		return nil
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".render-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(content); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}
