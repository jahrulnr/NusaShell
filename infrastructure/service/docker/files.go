package docker

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	reporemoteworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/remoteworkspace"
)

// Files is the container's file system. Looking and reading go through the
// archive API, which needs no process inside; writing goes through a
// command, so a file belongs to the container's own user.
func (b *Box) Files() (reporemoteworkspace.Files, error) { return files{b}, nil }

var _ reporemoteworkspace.Connection = (*Box)(nil)

// fileTimeout bounds one look at a file.
const fileTimeout = 30 * time.Second

type files struct{ b *Box }

// info is a file as Docker describes it.
type info struct {
	Name_ string      `json:"name"`
	Size_ int64       `json:"size"`
	Mode_ fs.FileMode `json:"mode"`
	Time_ time.Time   `json:"mtime"`
	Link  string      `json:"linkTarget"`
}

func (i info) Name() string       { return i.Name_ }
func (i info) Size() int64        { return i.Size_ }
func (i info) Mode() fs.FileMode  { return i.Mode_ }
func (i info) ModTime() time.Time { return i.Time_ }
func (i info) IsDir() bool        { return i.Mode_.IsDir() }
func (i info) Sys() any           { return nil }

func pathError(op, name string, err error) error {
	return &fs.PathError{Op: op, Path: name, Err: err}
}

func (f files) lstat(ctx context.Context, name string) (info, error) {
	res, err := f.b.c.open(ctx, http.MethodHead, "/containers/"+f.b.name+"/archive", url.Values{"path": {name}}, nil, nil)
	if err != nil {
		switch statusOf(err) {
		case http.StatusNotFound:
			err = fs.ErrNotExist
		case http.StatusInternalServerError:
			// Docker's answer to a path that goes through a file.
			err = reporemoteworkspace.ErrNotDir
		}
		return info{}, pathError("stat", name, err)
	}
	_ = res.Body.Close()
	data, err := base64.StdEncoding.DecodeString(res.Header.Get("X-Docker-Container-Path-Stat"))
	var i info
	if err == nil {
		err = json.Unmarshal(data, &i)
	}
	if err != nil {
		return info{}, pathError("stat", name, err)
	}
	return i, nil
}

func (f files) Lstat(name string) (fs.FileInfo, error) {
	ctx, cancel := context.WithTimeout(context.Background(), fileTimeout)
	defer cancel()
	return unpack(f.lstat(ctx, name))
}

func unpack(i info, err error) (fs.FileInfo, error) {
	if err != nil {
		return nil, err
	}
	return i, nil
}

// Stat follows a link; Docker already says where the whole chain ends.
func (f files) Stat(name string) (fs.FileInfo, error) {
	ctx, cancel := context.WithTimeout(context.Background(), fileTimeout)
	defer cancel()
	i, err := f.lstat(ctx, name)
	if err == nil && i.Mode_&fs.ModeSymlink != 0 {
		base := i.Name_
		if i, err = f.lstat(ctx, i.Link); err == nil && i.Mode_&fs.ModeSymlink != 0 {
			err = pathError("stat", name, fs.ErrNotExist) // a loop
		}
		i.Name_ = base
	}
	return unpack(i, err)
}

// RealPath answers an existing path with every link in it followed.
func (b *Box) RealPath(name string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), fileTimeout)
	defer cancel()
	f, real := files{b}, "/"
	for part := range strings.SplitSeq(strings.Trim(path.Clean(name), "/"), "/") {
		if part == "" {
			break
		}
		next := path.Join(real, part)
		i, err := f.lstat(ctx, next)
		if err != nil {
			return "", err
		}
		if i.Mode_&fs.ModeSymlink != 0 {
			next = i.Link
		}
		real = next
	}
	return real, nil
}

// listing prints one record per entry: size, mode, time, and link mark come
// first, so the name may hold anything but a slash, which ends the record.
const listing = `cd %s || exit 125
find . -mindepth 1 -maxdepth 1 -exec stat -c '%%s %%f %%Y %%n/' {} + 2>/dev/null
exit 0`

func (f files) ReadDir(name string) ([]fs.FileInfo, error) {
	ctx, cancel := context.WithTimeout(context.Background(), fileTimeout)
	defer cancel()
	out, err := f.b.outputAs(ctx, "", fmt.Sprintf(listing, quote(name)), nil)
	if err != nil {
		if e, ok := errors.AsType[*exitError](err); ok && e.code == 125 {
			if _, statErr := f.lstat(ctx, name); statErr != nil {
				return nil, statErr
			}
			err = fs.ErrPermission
		}
		return nil, pathError("readdir", name, err)
	}
	var list []fs.FileInfo
	for record := range strings.SplitSeq(string(out), "/\n") {
		// "./" puts a slash in front of the name as well.
		head, base, ok := strings.Cut(record, " ./")
		fields := strings.Fields(head)
		if !ok || len(fields) != 3 {
			continue
		}
		size, _ := strconv.ParseInt(fields[0], 10, 64)
		mode, _ := strconv.ParseUint(fields[1], 16, 32)
		at, _ := strconv.ParseInt(fields[2], 10, 64)
		list = append(list, info{Name_: base, Size_: size, Mode_: unixMode(uint32(mode)), Time_: time.Unix(at, 0)})
	}
	return list, nil
}

// unixMode reads st_mode.
func unixMode(m uint32) fs.FileMode {
	mode := fs.FileMode(m & 0o777)
	switch m & 0o170000 {
	case 0o040000:
		mode |= fs.ModeDir
	case 0o120000:
		mode |= fs.ModeSymlink
	case 0o010000:
		mode |= fs.ModeNamedPipe
	case 0o140000:
		mode |= fs.ModeSocket
	case 0o020000:
		mode |= fs.ModeDevice | fs.ModeCharDevice
	case 0o060000:
		mode |= fs.ModeDevice
	}
	return mode
}

// Open streams a regular file. The caller has looked at it first.
func (f files) Open(name string) (io.ReadCloser, error) {
	ctx, cancel := context.WithCancel(context.Background())
	for range 2 {
		res, err := f.b.c.open(ctx, http.MethodGet, "/containers/"+f.b.name+"/archive", url.Values{"path": {name}}, nil, nil)
		if err != nil {
			cancel()
			if statusOf(err) == http.StatusNotFound {
				err = fs.ErrNotExist
			}
			return nil, pathError("open", name, err)
		}
		t := tar.NewReader(res.Body)
		head, err := t.Next()
		switch {
		case err != nil:
		case head.Typeflag == tar.TypeSymlink:
			_ = res.Body.Close()
			if name, err = f.b.RealPath(name); err == nil {
				continue
			}
		case head.Typeflag != tar.TypeReg:
			err = errors.New("path is not a regular file")
		default:
			return &member{Reader: t, close: func() error { cancel(); return res.Body.Close() }}, nil
		}
		cancel()
		_ = res.Body.Close()
		return nil, pathError("open", name, err)
	}
	cancel()
	return nil, pathError("open", name, fs.ErrNotExist)
}

// member is one file inside an archive stream.
type member struct {
	io.Reader
	close func() error
}

func (m *member) Close() error { return m.close() }

// Create opens name for writing. What is written is sent when it closes, so
// a file is never left half written by a connection that drops.
func (f files) Create(name string, mode fs.FileMode, setMode bool) (io.WriteCloser, error) {
	return &writer{b: f.b, name: name, mode: mode, setMode: setMode}, nil
}

type writer struct {
	b       *Box
	name    string
	mode    fs.FileMode
	setMode bool
	data    bytes.Buffer
}

func (w *writer) Write(p []byte) (int, error) { return w.data.Write(p) }

// writeTimeout grows with the size, for a Docker on another computer.
func writeTimeout(size int) time.Duration {
	return time.Minute + time.Duration(size>>20)*time.Second
}

func (w *writer) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), writeTimeout(w.data.Len()))
	defer cancel()
	size := strconv.Itoa(w.data.Len())
	// The bytes land beside the file first and are counted; then they
	// replace its contents, which keeps its owner, mode, and links.
	script := `f=` + quote(w.name) + `
t=$(mktemp "${TMPDIR:-/tmp}/nusashell.XXXXXX") || exit 1
trap 'rm -f "$t"' EXIT
cat > "$t" || exit 1
[ "$(wc -c < "$t")" -eq ` + size + ` ] || { echo "the file did not arrive whole" >&2; exit 1; }
cat "$t" > "$f" || exit 1
`
	if w.setMode {
		script += "chmod " + strconv.FormatUint(uint64(w.mode.Perm()), 8) + ` "$f"`
	}
	if _, err := w.b.Output(ctx, script, &w.data); err != nil {
		return pathError("write", w.name, explain(err))
	}
	return nil
}

func (f files) Mkdir(name string, mode fs.FileMode) error {
	ctx, cancel := context.WithTimeout(context.Background(), fileTimeout)
	defer cancel()
	if _, err := f.b.Output(ctx, "mkdir -m "+strconv.FormatUint(uint64(mode.Perm()), 8)+" -- "+quote(name), nil); err != nil {
		return pathError("mkdir", name, err)
	}
	return nil
}
