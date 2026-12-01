package repobrowserprofile

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// cloneSkipNames are the entries a Chromium copy leaves out, matched by name
// anywhere: caches, shader and GPU caches, the sessions Chrome restores, and
// the singleton locks of the running source.
var cloneSkipNames = map[string]bool{
	"Cache": true, "Code Cache": true, "GPUCache": true, "DawnCache": true,
	"DawnGraphiteCache": true, "DawnWebGPUCache": true, "GrShaderCache": true,
	"ShaderCache": true, "GraphiteDawnCache": true, "Sessions": true,
	"Current Session": true, "Current Tabs": true, "Last Session": true, "Last Tabs": true,
	"SingletonLock": true, "SingletonCookie": true, "SingletonSocket": true,
}

// cloneSkipPaths are the nested entries a copy leaves out, by slash path.
var cloneSkipPaths = map[string]bool{
	"Service Worker/CacheStorage": true, "Service Worker/ScriptCache": true,
}

// CloneChromium copies profile of userDataDir into the named profile's folder
// as its Default profile, with a Local State that lists only Default. On
// failure what was copied is cleared; the settings file stays.
func (r *Repository) CloneChromium(ctx context.Context, userDataDir, profile, name string) (int64, error) {
	profile, err := sourceName(profile)
	if err != nil {
		return 0, err
	}
	var copied int64
	err = copyChromiumProfile(ctx, userDataDir, profile, r.folder(name), &copied)
	if err != nil {
		_ = r.Clear(name)
		return 0, apperror.New(500, "the import from "+userDataDir+" failed: "+err.Error(), err)
	}
	return copied, nil
}

// copyChromiumProfile copies profile of userDataDir into dst/Default and
// writes a Local State in which Default is the only profile.
func copyChromiumProfile(ctx context.Context, userDataDir, profile, dst string, copied *int64) error {
	raw, err := os.ReadFile(filepath.Join(userDataDir, "Local State"))
	if err != nil {
		return err
	}
	if err := copyTree(ctx, filepath.Join(userDataDir, profile), filepath.Join(dst, chromiumDefault), copied, cloneSkipNames, cloneSkipPaths); err != nil {
		return err
	}
	rewritten, err := rewriteLocalState(raw, profile)
	if err != nil {
		return err
	}
	*copied += int64(len(rewritten))
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dst, "Local State"), rewritten, 0o600)
}

// rewriteLocalState points the profile list at a single Default profile
// carrying the source profile's entry; every other field is kept.
func rewriteLocalState(raw []byte, profile string) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("Local State: %w", err)
	}
	section, _ := doc["profile"].(map[string]any)
	if section == nil {
		section = map[string]any{}
	}
	var entry any = map[string]any{"name": profile}
	if cache, ok := section["info_cache"].(map[string]any); ok {
		if info, ok := cache[profile]; ok {
			entry = info
		}
	}
	section["last_used"] = chromiumDefault
	section["last_active_profiles"] = []any{chromiumDefault}
	section["info_cache"] = map[string]any{chromiumDefault: entry}
	doc["profile"] = section
	return json.Marshal(doc)
}

// copyTree copies the regular files and folders of src into dst, keeping file
// modes, leaving out the skipped names and paths and every symlink. It checks
// ctx between entries.
func copyTree(ctx context.Context, src, dst string, copied *int64, skipNames map[string]bool, skipPaths map[string]bool) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return os.MkdirAll(dst, 0o700)
		}
		if skipNames[d.Name()] || skipPaths[filepath.ToSlash(rel)] {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		target := filepath.Join(dst, rel)
		switch {
		case d.IsDir():
			return os.MkdirAll(target, 0o700)
		case d.Type().IsRegular():
			info, err := d.Info()
			if err != nil {
				return err
			}
			return copyFile(path, target, info.Mode().Perm(), copied)
		default:
			return nil
		}
	})
}

// copyFile copies one regular file with its permission bits, counting bytes.
func copyFile(src, dst string, perm fs.FileMode, copied *int64) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	n, err := io.Copy(out, in)
	*copied += n
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return err
}
