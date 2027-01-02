// Package git is the host-git adapter of the domain Git port.
package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/media"
	"github.com/jahrulnr/nusashell/infrastructure/system"
)

// Local runs the host's git binary for the owner's own repositories. It
// inherits the server's environment, so the owner's git config, credential
// helpers, and SSH agent apply; NusaShell stores no git credential.
type Local struct {
	// Env is the environment git starts with; nil means the login environment.
	Env []string
	// LookPath finds the git binary; nil uses host Git discovery.
	LookPath func(string) (string, error)
	// elsewhere is another machine's git and work trees; nil is this one.
	elsewhere Machine
}

// Machine is where a git that is not this computer's runs.
type Machine interface {
	// Git runs git with args. A nonzero exit is an error with ExitCode,
	// and a machine without git answers GitUnavailable.
	Git(ctx context.Context, stdout, stderr io.Writer, args ...string) error
	// Repositories lists the work trees under root, without what the
	// repository that holds them ignores. cut says the scan stopped early.
	Repositories(ctx context.Context, root string, limit int) (repos []string, cut bool, err error)
	Disk
}

// Disk is what git itself does not answer about the files of a work tree.
type Disk interface {
	Lstat(name string) (fs.FileInfo, error)
	Readlink(name string) (string, error)
	Open(name string) (io.ReadCloser, error)
	Remove(name string) error
}

// On is the git of another machine, whose paths are written with slashes.
func On(m Machine) Local { return Local{elsewhere: m} }

type hostDisk struct{}

func (hostDisk) Lstat(name string) (fs.FileInfo, error)  { return os.Lstat(name) }
func (hostDisk) Readlink(name string) (string, error)    { return os.Readlink(name) }
func (hostDisk) Open(name string) (io.ReadCloser, error) { return os.Open(name) }
func (hostDisk) Remove(name string) error                { return os.Remove(name) }

func (l Local) disk() Disk {
	if l.elsewhere != nil {
		return l.elsewhere
	}
	return hostDisk{}
}

// join builds a path in the work tree's own spelling; rel uses slashes.
func (l Local) join(root, rel string) string {
	if l.elsewhere != nil {
		return path.Join(root, rel)
	}
	return filepath.Join(root, filepath.FromSlash(rel))
}

// refused answers git's own exit code, and false when git did not run.
func refused(err error) (int, bool) {
	var exit interface {
		error
		ExitCode() int
	}
	if errors.As(err, &exit) {
		return exit.ExitCode(), true
	}
	return 0, false
}

var _ dservice.Git = Local{}

const (
	// statusLimit bounds the stdout of one status reading.
	statusLimit = 4 << 20
	// statusEntries bounds the changed paths one status reading carries.
	statusEntries = 2000
	// outputLimit bounds the text a pull, a push, or a repository root returns.
	outputLimit = 64 << 10
	// messageLimit bounds git's own words in an error, keeping their end.
	messageLimit = 4000
	// binarySniff is how far git looks for a NUL before it calls content binary.
	binarySniff = 8000
	// waitDelay bounds how long Wait may block on output pipes a stray
	// descendant keeps open after git itself has exited.
	waitDelay = 5 * time.Second
)

// Locate answers the repository git reports for dir. The binary check comes
// first, then the folder check, then git itself.
func (l Local) Locate(ctx context.Context, dir string) (dservice.GitRepo, error) {
	if _, err := l.binary(); err != nil {
		return dservice.GitRepo{}, err
	}
	if _, err := l.disk().Lstat(dir); err != nil {
		return dservice.GitRepo{}, &dservice.GitUnavailable{Reason: dservice.GitMissingDir, Detail: err.Error()}
	}
	out, msg := &capture{limit: outputLimit}, &tail{limit: messageLimit}
	if err := l.call(ctx, dir, out, msg, "rev-parse", "--show-toplevel"); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return dservice.GitRepo{}, ctxErr
		}
		if unavailable, ok := errors.AsType[*dservice.GitUnavailable](err); ok {
			return dservice.GitRepo{}, unavailable
		}
		if _, ok := refused(err); ok {
			return dservice.GitRepo{}, &dservice.GitUnavailable{Reason: dservice.GitNotRepo, Detail: message(msg.bytes(), out.buf)}
		}
		return dservice.GitRepo{}, &dservice.GitUnavailable{Reason: dservice.GitFailed, Detail: err.Error()}
	}
	root := strings.TrimSuffix(string(out.buf), "\n")
	if l.elsewhere == nil {
		root = filepath.FromSlash(root)
	}
	return dservice.GitRepo{Root: root}, nil
}

func (l Local) Status(ctx context.Context, root string) (dservice.GitStatus, error) {
	data, cut, err := l.read(ctx, root, statusLimit,
		"status", "--porcelain=v2", "--branch", "--no-renames", "--untracked-files=all", "-z")
	if err != nil {
		return dservice.GitStatus{}, err
	}
	return parseStatus(root, data, cut), nil
}

func (l Local) Stage(ctx context.Context, root string, paths []string) error {
	return l.onPaths(ctx, root, []string{"add"}, paths)
}

// StageAll is one add over the whole work tree: deletions and untracked
// files land in the index with the modifications, and .gitignore still
// decides what "everything" means.
func (l Local) StageAll(ctx context.Context, root string) error {
	_, err := l.run(ctx, root, "add", "-A")
	return err
}

// Unstage keeps the working tree. A repository without a commit has no HEAD
// to restore the index from, so the entry leaves the index instead: the path
// stays on disk and reads as untracked, which is the same outcome.
func (l Local) Unstage(ctx context.Context, root string, paths []string) error {
	_, err := l.run(ctx, root, "rev-parse", "--verify", "--quiet", "HEAD")
	switch {
	case err == nil:
		return l.onPaths(ctx, root, []string{"restore", "--staged"}, paths)
	case exitedWith(err, 1):
		return l.onPaths(ctx, root, []string{"rm", "--cached", "--quiet"}, paths)
	default:
		return err
	}
}

// UnstageAll drops the whole index in one verb, keeping the working tree.
// Without a HEAD there is nothing to restore from, so every index entry
// leaves instead and reads as untracked — Unstage's per-path outcome at
// once.
func (l Local) UnstageAll(ctx context.Context, root string) error {
	_, err := l.run(ctx, root, "rev-parse", "--verify", "--quiet", "HEAD")
	switch {
	case err == nil:
		_, err = l.run(ctx, root, "reset", "-q")
		return err
	case exitedWith(err, 1):
		// --ignore-unmatch: an empty index is nothing to unstage, not an error.
		_, err = l.run(ctx, root, "rm", "-r", "--cached", "-q", "--ignore-unmatch", "--", ".")
		return err
	default:
		return err
	}
}

func (l Local) Restore(ctx context.Context, root string, paths []string) error {
	return l.onPaths(ctx, root, []string{"restore", "--worktree"}, paths)
}

// Delete removes untracked files from the working tree. Every path is checked
// before any is removed, so a single refusal leaves the tree as it was. Paths
// are refused when they are tracked (a folder holding any tracked path
// counts, since removing it would remove that path too), when they are a
// folder on disk, when they name git's own metadata, when they leave the root,
// or when they run through a symbolic link. Refusals are *GitError with
// Command "git delete" and Code 0: git did not run for them.
func (l Local) Delete(ctx context.Context, root string, paths []string) error {
	targets := make([]string, 0, len(paths))
	for _, rel := range paths {
		clean, full, err := l.worktreePath(root, rel, "git delete")
		if err != nil {
			return err
		}
		if slices.Contains(strings.Split(clean, "/"), ".git") {
			return &dservice.GitError{Command: "git delete", Message: strconv.Quote(rel) + " is git's own metadata, not a file to delete"}
		}
		_, err = l.run(ctx, root, "ls-files", "--error-unmatch", "--", clean)
		switch {
		case err == nil:
			return &dservice.GitError{Command: "git delete", Message: strconv.Quote(rel) + " is tracked by git, so it cannot be deleted here"}
		case !exitedWith(err, 1):
			return err
		}
		info, err := l.disk().Lstat(full)
		if err == nil && info.IsDir() {
			return &dservice.GitError{Command: "git delete", Message: strconv.Quote(rel) + " is a folder; only untracked files are deleted here"}
		}
		targets = append(targets, full)
	}
	for _, full := range targets {
		if err := l.disk().Remove(full); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

func (l Local) Content(ctx context.Context, root, rel string, rev dservice.GitRevision, limit int) (dservice.GitFile, error) {
	switch rev {
	case dservice.GitHead, dservice.GitIndex:
		return l.blob(ctx, root, rel, rev, limit)
	case dservice.GitWorktree:
		return l.worktreeFile(root, rel, limit)
	}
	return dservice.GitFile{}, fmt.Errorf("unknown revision %q", rev)
}

func (l Local) Staged(ctx context.Context, root string, limit int) (string, bool, error) {
	data, cut, err := l.read(ctx, root, limit,
		"diff", "--cached", "--no-color", "--no-ext-diff", "--no-renames", "--unified=3")
	if err != nil {
		return "", false, err
	}
	return string(data), cut, nil
}

// StagedStat counts lines per staged path. numstat's -z keeps paths with
// spaces or newlines whole; a binary file reports "-" for both counts. Some
// git versions put the path in the record after the counts instead of on the
// same one, so a bare record fills the pending stat's path.
func (l Local) StagedStat(ctx context.Context, root string) ([]dservice.GitStat, error) {
	data, _, err := l.read(ctx, root, statusLimit,
		"diff", "--cached", "--numstat", "-z", "--no-renames")
	if err != nil {
		return nil, err
	}
	var stats []dservice.GitStat
	pending := -1
	for rec := range bytes.SplitSeq(data, []byte{0}) {
		fields := strings.SplitN(string(rec), "\t", 3)
		if len(fields) == 3 && statCount(fields[0]) && statCount(fields[1]) {
			stats = append(stats, dservice.GitStat{Path: fields[2]})
			pending = len(stats) - 1
			if fields[0] == "-" || fields[1] == "-" {
				stats[pending].Binary = true
			} else {
				stats[pending].Added, _ = strconv.Atoi(fields[0])
				stats[pending].Deleted, _ = strconv.Atoi(fields[1])
			}
			if stats[pending].Path != "" {
				pending = -1
			}
			continue
		}
		if pending >= 0 && len(rec) > 0 {
			stats[pending].Path = string(rec)
			pending = -1
		}
	}
	return slices.DeleteFunc(stats, func(st dservice.GitStat) bool { return st.Path == "" }), nil
}

// statCount reports whether a numstat count field is a number or the "-" git
// prints for a binary file.
func statCount(s string) bool {
	if s == "-" {
		return true
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}

// RecentCommits reads the branch's earlier messages, newest first. The root
// commit is left out (--min-parents=1), and a repository without commits
// answers none rather than git's "does not have any commits yet".
func (l Local) RecentCommits(ctx context.Context, root string, n int) ([]dservice.GitCommitText, error) {
	if _, err := l.run(ctx, root, "rev-parse", "--verify", "--quiet", "HEAD"); err != nil {
		if exitedWith(err, 1) || exitedWith(err, 128) {
			return nil, nil
		}
		return nil, err
	}
	data, _, err := l.read(ctx, root, statusLimit,
		"log", "--no-merges", "--min-parents=1", "-n", strconv.Itoa(n), "--format=%s%x1f%b%x1e")
	if err != nil {
		return nil, err
	}
	var commits []dservice.GitCommitText
	for rec := range bytes.SplitSeq(data, []byte{0x1e}) {
		rec = bytes.TrimSpace(rec)
		if len(rec) == 0 {
			continue
		}
		subject, body, _ := bytes.Cut(rec, []byte{0x1f})
		commits = append(commits, dservice.GitCommitText{
			Subject: string(bytes.TrimSpace(subject)),
			Body:    string(bytes.TrimSpace(body)),
		})
	}
	return commits, nil
}

func (l Local) Commit(ctx context.Context, root, message string) (dservice.GitCommit, error) {
	if _, err := l.run(ctx, root, "commit", "--quiet", "-m", message); err != nil {
		return dservice.GitCommit{}, err
	}
	hash, err := l.run(ctx, root, "rev-parse", "--short", "HEAD")
	if err != nil {
		return dservice.GitCommit{}, err
	}
	return dservice.GitCommit{Hash: strings.TrimSpace(string(hash)), Subject: subject(message)}, nil
}

// Pull applies --ff-only, so git refuses anything that would need a merge
// commit or a rebase instead of making one.
func (l Local) Pull(ctx context.Context, root string) (string, error) {
	return l.merged(ctx, root, "pull", "--ff-only", "--no-rebase")
}

func (l Local) Push(ctx context.Context, root string) (string, error) {
	return l.merged(ctx, root, "push")
}

// environ is the environment every git process starts with: the base
// environment, then the overrides that keep git from prompting and from
// taking optional locks. They come last, so they win over the owner's values.
func (l Local) environ() []string {
	base := l.Env
	if base == nil {
		base = system.LoginEnviron(os.Environ())
	}
	return append(slices.Clone(base), quiet...)
}

var quiet = []string{"LC_ALL=C", "LANG=C", "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0", "GIT_EDITOR=true"}

// Quiet is the environment that keeps git from prompting and from taking
// optional locks.
func Quiet() []string { return slices.Clone(quiet) }

// binary finds the git executable. A missing one is the port's unavailable
// error, so every caller reports it the same way.
func (l Local) binary() (string, error) {
	if l.elsewhere != nil {
		return "git", nil // its own run says when there is none
	}
	look := l.LookPath
	if look == nil {
		look = system.LookPath
	}
	bin, err := look("git")
	if err != nil {
		return "", &dservice.GitUnavailable{Reason: dservice.GitMissingBinary, Detail: err.Error()}
	}
	return bin, nil
}

// call runs `git -C dir args` with the given streams and returns nil for exit
// 0, otherwise the error os/exec reports. --literal-pathspecs is global, so a
// file name is never read as a glob or as pathspec magic.
func (l Local) call(ctx context.Context, dir string, stdout, stderr io.Writer, args ...string) error {
	args = slices.Concat([]string{"-C", dir, "--literal-pathspecs"}, args)
	if l.elsewhere != nil {
		return l.elsewhere.Git(ctx, stdout, stderr, args...)
	}
	bin, err := l.binary()
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = l.environ()
	cmd.WaitDelay = waitDelay
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	err = cmd.Run()
	// A descendant that keeps the pipes open past git's exit makes Wait report
	// ErrWaitDelay. When git itself exited 0 that is not a failure (terminal.LocalRunner
	// treats it the same way).
	if errors.Is(err, exec.ErrWaitDelay) && cmd.ProcessState != nil && cmd.ProcessState.Success() {
		return nil
	}
	return err
}

// run executes git for a command whose output is short: its stdout (kept to
// its last messageLimit bytes) is returned, and a refusal is a *GitError.
func (l Local) run(ctx context.Context, dir string, args ...string) ([]byte, error) {
	out, msg := &tail{limit: messageLimit}, &tail{limit: messageLimit}
	if err := l.call(ctx, dir, out, msg, args...); err != nil {
		return nil, fail(ctx, args, err, out.bytes(), msg.bytes())
	}
	return out.bytes(), nil
}

// read runs git and returns the head of its stdout, up to limit bytes. Past
// the limit git is stopped (see capture) and the reply is the head, which is
// the answer for these read-only commands. A refusal is a *GitError.
func (l Local) read(ctx context.Context, dir string, limit int, args ...string) ([]byte, bool, error) {
	out, msg := &capture{limit: limit, stop: true}, &tail{limit: messageLimit}
	if err := l.call(ctx, dir, out, msg, args...); err != nil {
		if out.cut && ctx.Err() == nil {
			return out.buf, true, nil
		}
		return nil, false, fail(ctx, args, err, out.buf, msg.bytes())
	}
	return out.buf, out.cut, nil
}

// merged runs a network command whose text is its combined output. Stdout and
// stderr share one writer, so the lines keep their arrival order. Pull and push
// must finish, so the writer drains and never stops git.
func (l Local) merged(ctx context.Context, dir string, args ...string) (string, error) {
	out := &tail{limit: outputLimit}
	if err := l.call(ctx, dir, out, out, args...); err != nil {
		return "", fail(ctx, args, err, nil, out.bytes())
	}
	return string(out.bytes()), nil
}

// onPaths runs a git verb over paths after the "--" that ends its options.
// No paths is nothing to do.
func (l Local) onPaths(ctx context.Context, root string, verb, paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	_, err := l.run(ctx, root, slices.Concat(verb, []string{"--"}, paths)...)
	return err
}

// blob reads a path from HEAD or the index with cat-file. A non-zero exit reads
// as Missing. That covers a path the revision does not hold (absent, or
// unmerged in the index), and it also hides a git failure such as a root that
// is not a repository: cat-file's exit status does not tell the two apart.
func (l Local) blob(ctx context.Context, root, rel string, rev dservice.GitRevision, limit int) (dservice.GitFile, error) {
	spec := ":" + rel
	if rev == dservice.GitHead {
		spec = "HEAD" + spec
	}
	data, _, err := l.read(ctx, root, max(limit+1, binarySniff), "cat-file", "blob", spec)
	if _, refused := errors.AsType[*dservice.GitError](err); refused {
		return dservice.GitFile{Missing: true}, nil
	}
	if err != nil {
		return dservice.GitFile{}, err
	}
	return fileOf(rel, data, limit), nil
}

// worktreeFile reads a path from the work tree. A symbolic link reads as its
// target text, which is what git stores for it, so the three revisions agree
// about links too.
func (l Local) worktreeFile(root, rel string, limit int) (dservice.GitFile, error) {
	_, full, err := l.worktreePath(root, rel, "git show")
	if err != nil {
		return dservice.GitFile{}, err
	}
	info, err := l.disk().Lstat(full)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return dservice.GitFile{Missing: true}, nil
	}
	if err != nil {
		return dservice.GitFile{}, err
	}
	switch {
	case info.Mode()&fs.ModeSymlink != 0:
		target, err := l.disk().Readlink(full)
		if err != nil {
			return dservice.GitFile{}, err
		}
		return fileOf(rel, []byte(target), limit), nil
	case info.IsDir():
		return dservice.GitFile{}, &dservice.GitError{Command: "git show", Message: strconv.Quote(rel) + " is a folder, so there is no file to compare"}
	case !info.Mode().IsRegular():
		// A FIFO or device would block the read; git has no content for it either.
		return dservice.GitFile{}, &dservice.GitError{Command: "git show", Message: strconv.Quote(rel) + " is not a regular file, so there is nothing to compare"}
	}
	f, err := l.disk().Open(full)
	if err != nil {
		return dservice.GitFile{}, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, int64(max(limit+1, binarySniff))))
	if err != nil {
		return dservice.GitFile{}, err
	}
	return fileOf(rel, data, limit), nil
}

// worktreePath maps a repository-relative path to its place in the work tree,
// returning the cleaned relative path and the absolute one. It refuses a path
// that leaves the root, and one whose parent is a symbolic link: os.RemoveAll
// and os.Open follow links in the parents, so the path would reach outside the
// repository. The final component is left alone; RemoveAll removes a link
// itself, and worktreeFile reads it as its target.
func (l Local) worktreePath(root, rel, command string) (string, string, error) {
	clean := path.Clean(filepath.ToSlash(rel))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") ||
		path.IsAbs(clean) || filepath.IsAbs(filepath.FromSlash(clean)) {
		return "", "", &dservice.GitError{Command: command, Message: strconv.Quote(rel) + " is outside the repository"}
	}
	parts := strings.Split(clean, "/")
	dir := root
	for _, part := range parts[:len(parts)-1] {
		dir = l.join(dir, part)
		info, err := l.disk().Lstat(dir)
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			break
		}
		if err != nil {
			return "", "", err
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return "", "", &dservice.GitError{Command: command, Message: strconv.Quote(rel) + " runs through a symbolic link"}
		}
	}
	return clean, l.join(root, clean), nil
}

// fileOf turns the bytes of one revision or of the work tree into a GitFile.
// Content the domain's sniffer calls text is text, cut to limit when it is
// longer; anything else — a NUL inside git's sniff window, an image, a PDF —
// keeps its bytes for a preview. MediaType comes from that same sniffer, so a
// preview and a tool that reads the file never disagree about what it is. The
// one exception is an SVG: the sniffer reads it as XML text, a browser draws
// it as an image, and the diff preview shows the drawing while Text keeps the
// source. Only text content is renamed, so a .svg that is really a PNG keeps
// the type its bytes report.
func fileOf(name string, data []byte, limit int) dservice.GitFile {
	truncated := len(data) > limit
	if truncated {
		data = data[:limit]
	}
	sniff := data
	if len(sniff) > binarySniff {
		sniff = sniff[:binarySniff]
	}
	mediaType := media.SniffMediaType(sniff, name)
	text := strings.HasPrefix(mediaType, "text/") && bytes.IndexByte(sniff, 0) < 0
	if text && strings.EqualFold(filepath.Ext(name), ".svg") {
		mediaType = "image/svg+xml"
	}
	if !text {
		return dservice.GitFile{Bytes: data, MediaType: mediaType, Binary: true, Truncated: truncated}
	}
	return dservice.GitFile{Text: string(data), MediaType: mediaType, Truncated: truncated}
}

// parseStatus reads porcelain v2 records. Every record ends in NUL, so the
// last piece of the split is either the empty tail or the start of a record
// that a bound cut short; both are dropped. Branch headers come before the
// entries, so they are read even after the entry cap is reached.
func parseStatus(root string, data []byte, cut bool) dservice.GitStatus {
	st := dservice.GitStatus{Root: root, Truncated: cut}
	records := bytes.Split(data, []byte{0})
	for _, raw := range records[:len(records)-1] {
		rec := string(raw)
		if header, ok := strings.CutPrefix(rec, "# "); ok {
			applyHeader(&st, header)
			continue
		}
		change, ok := parseChange(rec)
		if !ok {
			continue
		}
		if len(st.Changes) == statusEntries {
			st.Truncated = true
			break
		}
		st.Changes = append(st.Changes, change)
	}
	return st
}

// applyHeader reads one "branch.*" header. A malformed ahead/behind pair
// leaves its counts at zero rather than failing the whole reading.
func applyHeader(st *dservice.GitStatus, header string) {
	key, value, _ := strings.Cut(header, " ")
	switch key {
	case "branch.head":
		st.Detached = value == "(detached)"
		if !st.Detached {
			st.Branch = value
		}
	case "branch.upstream":
		st.Upstream = value
	case "branch.ab":
		ahead, behind, _ := strings.Cut(value, " ")
		st.Ahead, _ = strconv.Atoi(strings.TrimPrefix(ahead, "+"))
		st.Behind, _ = strconv.Atoi(strings.TrimPrefix(behind, "-"))
	}
}

// parseChange reads one entry: an ordinary change ("1"), an unmerged path
// ("u"), or an untracked one ("?"). The flags Status passes produce no other
// record kinds, so any other record is skipped.
func parseChange(rec string) (dservice.GitChange, bool) {
	switch {
	case strings.HasPrefix(rec, "1 "):
		// "1 XY sub mH mI mW hH hI path": the path is the ninth field and may hold spaces.
		fields := strings.SplitN(rec, " ", 9)
		if len(fields) != 9 || len(fields[1]) != 2 {
			return dservice.GitChange{}, false
		}
		return dservice.GitChange{Path: fields[8], Index: side(fields[1][0]), Worktree: side(fields[1][1])}, true
	case strings.HasPrefix(rec, "u "):
		// "u XY sub m1 m2 m3 mW h1 h2 h3 path": a conflict carries neither side letter.
		fields := strings.SplitN(rec, " ", 11)
		if len(fields) != 11 {
			return dservice.GitChange{}, false
		}
		return dservice.GitChange{Path: fields[10], Conflict: true}, true
	case strings.HasPrefix(rec, "? "):
		// Status lists untracked files one by one. The only path that still ends
		// in a slash is another repository inside this one: it has no file to
		// show here, and discovery lists it as a repository of its own.
		if strings.HasSuffix(rec, "/") {
			return dservice.GitChange{}, false
		}
		return dservice.GitChange{Path: rec[2:], Untracked: true}, true
	}
	return dservice.GitChange{}, false
}

// side reads one column of an XY pair, where "." means unchanged.
func side(b byte) string {
	if b == '.' {
		return ""
	}
	return string(b)
}

// subject is the commit's first non-blank line, which is what git keeps as
// the subject once it has cleaned the message.
func subject(message string) string {
	for line := range strings.SplitSeq(message, "\n") {
		if text := strings.TrimSpace(line); text != "" {
			return text
		}
	}
	return ""
}

// exitedWith reports whether err is git's refusal with the given exit code.
func exitedWith(err error, code int) bool {
	refusal, ok := errors.AsType[*dservice.GitError](err)
	return ok && refusal.Code == code
}

// fail turns a failed invocation into the error its caller returns. A context
// that ended the process reports the context's own error. A non-zero exit is
// git's refusal, a *GitError. A missing binary keeps its unavailable error.
// Anything else means git did not run, and is a plain error.
func fail(ctx context.Context, args []string, err error, stdout, stderr []byte) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if unavailable, ok := errors.AsType[*dservice.GitUnavailable](err); ok {
		return unavailable
	}
	code, ok := refused(err)
	if !ok {
		return fmt.Errorf("git %s: %w", args[0], err)
	}
	return &dservice.GitError{Command: "git " + args[0], Code: code, Message: message(stderr, stdout)}
}

// message is git's own words for a refusal: its stderr, or its stdout when
// stderr is empty, trimmed and bounded to its last messageLimit bytes.
func message(stderr, stdout []byte) string {
	text := bytes.TrimSpace(stderr)
	if len(text) == 0 {
		text = bytes.TrimSpace(stdout)
	}
	if len(text) > messageLimit {
		text = fromRuneStart(text[len(text)-messageLimit:])
	}
	return string(text)
}

// capture keeps the first limit bytes written to it. With stop set, a write
// past the limit is refused, so os/exec closes the pipe and git ends on
// SIGPIPE instead of writing the rest. Without stop the rest is drained and
// dropped, and git runs to its own end. cut records that the stream was longer.
type capture struct {
	buf   []byte
	limit int
	stop  bool
	cut   bool
}

// errCut is the write error a stopping capture returns past its limit.
var errCut = errors.New("git output reached its limit")

func (c *capture) Write(p []byte) (int, error) {
	room := c.limit - len(c.buf)
	if len(p) <= room {
		c.buf = append(c.buf, p...)
		return len(p), nil
	}
	c.buf = append(c.buf, p[:room]...)
	c.cut = true
	if c.stop {
		return room, errCut
	}
	return len(p), nil
}

// tail keeps the last limit bytes written to it. The verdict git prints comes
// last, so a message keeps its end.
type tail struct {
	buf   []byte
	limit int
	cut   bool
}

func (t *tail) Write(p []byte) (int, error) {
	t.buf = append(t.buf, p...)
	if over := len(t.buf) - t.limit; over > 0 {
		t.buf = t.buf[over:]
		t.cut = true
	}
	return len(p), nil
}

// bytes returns what the tail holds, starting at a whole rune when it was cut.
func (t *tail) bytes() []byte {
	if !t.cut {
		return t.buf
	}
	return fromRuneStart(t.buf)
}

// fromRuneStart drops the continuation bytes a cut left at the front of b.
func fromRuneStart(b []byte) []byte {
	for len(b) > 0 && !utf8.RuneStart(b[0]) {
		b = b[1:]
	}
	return b
}
