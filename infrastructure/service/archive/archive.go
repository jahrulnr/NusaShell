// Package archive unpacks a downloaded release into a folder. Nothing in an
// archive can write outside that folder: every path is opened through an
// os.Root, and links may only point inside.
package archive

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// Unpack writes the .zip or .tar.gz at src into dst, which must exist. name
// maps an entry's path to where it lands; "" skips the entry.
func Unpack(src, dst string, name func(string) string) error {
	root, err := os.OpenRoot(dst)
	if err != nil {
		return err
	}
	defer root.Close()
	if strings.HasSuffix(strings.ToLower(src), ".zip") {
		return unpackZip(src, root, name)
	}
	return unpackTar(src, root, name)
}

func clean(entry string, name func(string) string) (string, error) {
	entry = strings.ReplaceAll(entry, `\`, "/")
	if name != nil {
		entry = name(entry)
	}
	if entry == "" {
		return "", nil
	}
	entry = path.Clean(entry)
	if !filepath.IsLocal(filepath.FromSlash(entry)) {
		return "", fmt.Errorf("unsafe archive entry %q", entry)
	}
	if entry == "." {
		return "", nil
	}
	return entry, nil
}

func write(root *os.Root, rel string, mode os.FileMode, r io.Reader) error {
	if err := root.MkdirAll(path.Dir(rel), 0o755); err != nil {
		return err
	}
	out, err := root.OpenFile(rel, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode.Perm()|0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, r)
	return errors.Join(err, out.Close())
}

func unpackZip(src string, root *os.Root, name func(string) string) error {
	zr, err := zip.OpenReader(src)
	if err != nil {
		return err
	}
	defer zr.Close()
	for _, f := range zr.File {
		if !f.Mode().IsRegular() {
			continue
		}
		rel, err := clean(f.Name, name)
		if err != nil {
			return err
		}
		if rel == "" {
			continue
		}
		r, err := f.Open()
		if err != nil {
			return err
		}
		err = write(root, rel, f.Mode(), r)
		r.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func unpackTar(src string, root *os.Root, name func(string) string) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if h.Typeflag != tar.TypeReg && h.Typeflag != tar.TypeSymlink {
			continue
		}
		rel, err := clean(h.Name, name)
		if err != nil {
			return err
		}
		if rel == "" {
			continue
		}
		if h.Typeflag == tar.TypeReg {
			if err := write(root, rel, os.FileMode(h.Mode), tr); err != nil {
				return err
			}
			continue
		}
		target := path.Join(path.Dir(rel), h.Linkname)
		if path.IsAbs(h.Linkname) || !filepath.IsLocal(filepath.FromSlash(target)) {
			return fmt.Errorf("unsafe link %q in the archive", h.Name)
		}
		if err := root.MkdirAll(path.Dir(rel), 0o755); err != nil {
			return err
		}
		if err := root.Symlink(h.Linkname, rel); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
	}
}
