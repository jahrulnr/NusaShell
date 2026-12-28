package reporuntime

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

func (s *Local) programPath(name, version string) string {
	return filepath.Join(s.root, name+"-"+version+executableSuffix())
}

func executableSuffix() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

func (s *Local) CachedProgram(name, version string) (string, error) {
	path := s.programPath(name, version)
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	return path, nil
}

type program struct{ root, name, dir, target string }

func (s *Local) StageProgram(name, version string, archive []byte) (result drepo.RuntimeInstallation, retErr error) {
	member := name + executableSuffix()
	var source io.Reader
	if bytes.HasPrefix(archive, []byte("PK")) {
		files, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
		if err != nil {
			return nil, err
		}
		for _, file := range files.File {
			if path.Base(file.Name) == member && file.Mode().IsRegular() {
				opened, err := file.Open()
				if err != nil {
					return nil, err
				}
				defer opened.Close()
				source = opened
				break
			}
		}
	} else {
		gz, err := gzip.NewReader(bytes.NewReader(archive))
		if err != nil {
			return nil, err
		}
		defer gz.Close()
		for reader := tar.NewReader(gz); source == nil; {
			header, err := reader.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				return nil, err
			}
			if path.Base(header.Name) == member && header.Typeflag == tar.TypeReg {
				source = reader
			}
		}
	}
	if source == nil {
		return nil, fmt.Errorf("the archive holds no %s", member)
	}
	if err := os.MkdirAll(s.root, 0755); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(s.root, "program-")
	if err != nil {
		return nil, err
	}
	staged := &program{root: s.root, name: name, dir: dir, target: s.programPath(name, version)}
	defer func() {
		if retErr != nil {
			_ = staged.Close()
		}
	}()
	file, err := os.OpenFile(staged.Executable(), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0755)
	if err != nil {
		return nil, err
	}
	_, copyErr := io.Copy(file, source)
	if err := file.Close(); copyErr == nil {
		copyErr = err
	}
	if copyErr != nil {
		return nil, copyErr
	}
	return staged, nil
}

func (p *program) Executable() string { return filepath.Join(p.dir, p.name+executableSuffix()) }
func (p *program) Close() error       { return os.RemoveAll(p.dir) }
func (p *program) Commit() error {
	if err := os.Rename(p.Executable(), p.target); err != nil {
		// Windows refuses to replace a running program. The one in place has
		// the same version, published by a parallel launcher.
		if _, statErr := os.Stat(p.target); statErr != nil {
			return err
		}
	}
	// An older version still running keeps its file on Windows; the next
	// update removes it.
	entries, err := os.ReadDir(p.root)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Type().IsRegular() && strings.HasPrefix(entry.Name(), p.name+"-") && entry.Name() != filepath.Base(p.target) {
			_ = os.Remove(filepath.Join(p.root, entry.Name()))
		}
	}
	return nil
}
