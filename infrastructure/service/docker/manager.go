package docker

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strconv"
	"strings"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

// Manager is the owner's file actions in the container. They run as the
// container's own user.
func (b *Box) Manager() drepo.FileManager { return manager{files{b}} }

type manager struct{ files }

// entry is a listed file whose stat came with the listing.
type entry struct{ fs.FileInfo }

func (e entry) Type() fs.FileMode          { return e.Mode().Type() }
func (e entry) Info() (fs.FileInfo, error) { return e.FileInfo, nil }

func (m manager) ReadDir(name string) ([]fs.DirEntry, error) {
	list, err := m.files.ReadDir(name)
	if err != nil {
		return nil, err
	}
	out := make([]fs.DirEntry, len(list))
	for i, f := range list {
		out[i] = entry{f}
	}
	return out, nil
}

func (m manager) HomeDir() (string, error)            { return m.b.Home(), nil }
func (m manager) Resolve(name string) (string, error) { return m.b.RealPath(name) }

// exitExists is how a script says its target is already there.
const exitExists = 17

// do runs a script about name and puts its failure in the port's words.
func (m manager) do(ctx context.Context, op, name, script string) error {
	_, err := m.b.Output(ctx, script, nil)
	return fileError(op, name, err)
}

func fileError(op, name string, err error) error {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	text := strings.ToLower(err.Error())
	var exit *exitError
	switch {
	case errors.As(err, &exit) && exit.code == exitExists, strings.Contains(text, "file exists"):
		err = fs.ErrExist
	case strings.Contains(text, "no space left"), strings.Contains(text, "quota exceeded"):
		err = drepo.ErrNoSpace
	case strings.Contains(text, "permission denied"), strings.Contains(text, "read-only file system"), strings.Contains(text, "not permitted"):
		err = fs.ErrPermission
	case strings.Contains(text, "no such file"):
		err = fs.ErrNotExist
	}
	return pathError(op, name, err)
}

func (m manager) quick(op, name, script string) error {
	ctx, cancel := context.WithTimeout(context.Background(), fileTimeout)
	defer cancel()
	return m.do(ctx, op, name, script)
}

func (m manager) MakeDir(name string) error {
	return m.quick("mkdir", name, "mkdir -- "+quote(name))
}

func (m manager) CreateFile(name string) error {
	return m.quick("create", name, free(name)+"set -C\n: > "+quote(name))
}

// free ends a script when something is at name already, a broken link too.
func free(name string) string {
	return fmt.Sprintf("{ [ -e %[1]s ] || [ -L %[1]s ]; } && exit %[2]d\n", quote(name), exitExists)
}

// slow bounds the work on whole trees.
func slow() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), writeTimeout(1<<30))
}

func (m manager) Rename(from, to string) error {
	ctx, cancel := slow()
	defer cancel()
	return m.do(ctx, "rename", from, "[ -d "+quote(to)+" ] && [ ! -L "+quote(to)+" ] && exit "+strconv.Itoa(exitExists)+"\n[ -L "+quote(to)+" ] && rm -f -- "+quote(to)+"\nmv -f -- "+quote(from)+" "+quote(to))
}

func (m manager) RenameNoReplace(from, to string) error {
	ctx, cancel := slow()
	defer cancel()
	return m.do(ctx, "rename", from, free(to)+"mv -- "+quote(from)+" "+quote(to))
}

func (m manager) CopyTree(ctx context.Context, from, to string, replace, _ bool) error {
	odd, err := m.b.Output(ctx, "find "+quote(from)+" ! -type f ! -type d ! -type l -exec printf '%s' {} \\; -quit 2>/dev/null || :", nil)
	if err != nil {
		return fileError("copy", from, err)
	}
	if len(odd) > 0 {
		return pathError("copy", string(odd), drepo.ErrUnsupportedFile)
	}
	tmp := sibling(to)
	script := "trap 'rm -rf " + strings.ReplaceAll(quote(tmp), "'", `'\''`) + "' EXIT\ncp -a -- " + quote(from) + " " + quote(tmp) + " || exit 1\n"
	if replace {
		script += "[ -d " + quote(to) + " ] && exit " + strconv.Itoa(exitExists) + "\nmv -f -- " + quote(tmp) + " " + quote(to)
	} else {
		script += free(to) + "mv -- " + quote(tmp) + " " + quote(to)
	}
	return m.do(ctx, "copy", from, script)
}

func sibling(name string) string {
	return path.Join(path.Dir(name), ".nusashell-"+rand.Text()[:8]+"-"+path.Base(name)[:min(len(path.Base(name)), 32)])
}

func (m manager) RemoveAll(name string) error {
	ctx, cancel := slow()
	defer cancel()
	return m.do(ctx, "remove", name, "rm -rf -- "+quote(name))
}

func (m manager) Trash(string) error { return drepo.ErrTrashUnavailable }

// counted stops a body that is longer than it may be and keeps its length.
type counted struct {
	r         io.Reader
	n, max    int64
	truncated bool
	err       error
}

func (c *counted) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if c.n += int64(n); c.n > c.max {
		c.truncated = true
		return 0, drepo.ErrTooLarge
	}
	if err != nil && !errors.Is(err, io.EOF) {
		c.err = err
	}
	return n, err
}

func (m manager) WriteStream(ctx context.Context, name string, r io.Reader, limit int64, replace bool) error {
	tmp, body := sibling(name), &counted{r: r, max: limit}
	drop := func() { _ = m.quick("remove", tmp, "rm -f -- "+quote(tmp)) }
	out, err := m.b.Output(ctx, "cat > "+quote(tmp)+" && wc -c < "+quote(tmp), body)
	switch {
	case body.truncated:
		err = drepo.ErrTooLarge
	case err == nil && body.err != nil:
		err = body.err // a body that broke off
	case err == nil && strings.TrimSpace(string(out)) != strconv.FormatInt(body.n, 10):
		err = errors.New("the file did not arrive whole")
	}
	if err != nil {
		drop()
		if errors.Is(err, drepo.ErrTooLarge) {
			return err
		}
		return fileError("write", name, err)
	}
	if replace {
		err = m.Rename(tmp, name)
	} else {
		err = m.RenameNoReplace(tmp, name)
	}
	if err != nil {
		drop()
	}
	return err
}

func (m manager) ReadFile(name string, limit int64) ([]byte, error) {
	f, err := m.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out bytes.Buffer
	if _, err := io.Copy(&out, io.LimitReader(f, limit+1)); err != nil {
		return nil, pathError("read", name, err)
	}
	if int64(out.Len()) > limit {
		return nil, drepo.ErrTooLarge
	}
	return out.Bytes(), nil
}

func (m manager) WriteFile(name string, data []byte) error {
	w, err := m.Create(name, 0o644, false)
	if err == nil {
		if _, err = w.Write(data); err == nil {
			err = w.Close()
		}
	}
	return fileError("write", name, err)
}
