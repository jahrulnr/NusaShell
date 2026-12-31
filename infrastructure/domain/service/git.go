package service

import (
	"context"
	"errors"
)

// Git runs the host's git for one repository. A repository is named by the
// work-tree root git itself reports (never by a path's depth), and every
// path an operation carries is relative to that root, spelled the way
// `git status` reports it.
type Git interface {
	// Locate answers the repository that serves dir, or a *GitUnavailable
	// explaining why the host's git cannot serve it.
	Locate(ctx context.Context, dir string) (GitRepo, error)
	// Discover lists the repositories under root: root itself when it holds
	// its own .git, and each nested one. A folder ignored by the repository
	// that holds it is not entered. The walk stops at its configured limits.
	Discover(ctx context.Context, root string) (GitDiscovery, error)
	// Status reads the repository's branch, its upstream position, and every
	// changed path. Untracked files are listed one by one, never as a folder.
	Status(ctx context.Context, root string) (GitStatus, error)
	// Stage records paths' current working-tree state in the index.
	Stage(ctx context.Context, root string, paths []string) error
	// StageAll records every working-tree change in the index — modified,
	// deleted, and untracked paths, honoring .gitignore.
	StageAll(ctx context.Context, root string) error
	// Unstage drops paths' index changes, keeping the working tree.
	Unstage(ctx context.Context, root string, paths []string) error
	// UnstageAll drops every index change, keeping the working tree.
	UnstageAll(ctx context.Context, root string) error
	// Restore discards a tracked path's working-tree change, leaving the
	// index as it is.
	Restore(ctx context.Context, root string, paths []string) error
	// Delete removes untracked files from the working tree. It refuses a
	// tracked path and a folder.
	Delete(ctx context.Context, root string, paths []string) error
	// Content reads one path at one revision, bounded to limit bytes.
	Content(ctx context.Context, root, path string, rev GitRevision, limit int) (GitFile, error)
	// Staged reads the index against HEAD as a unified diff, bounded to limit
	// bytes; cut reports the diff was longer than the bound. A repository
	// without a commit reads its whole index as additions.
	Staged(ctx context.Context, root string, limit int) (string, bool, error)
	// StagedStat counts each staged path's added and removed lines, or marks
	// it Binary when git cannot count them.
	StagedStat(ctx context.Context, root string) ([]GitStat, error)
	// RecentCommits reads up to n earlier commit messages, newest first,
	// skipping merges and the root commit. A repository without commits
	// answers none.
	RecentCommits(ctx context.Context, root string, n int) ([]GitCommitText, error)
	Commit(ctx context.Context, root, message string) (GitCommit, error)
	// Pull fast-forwards the current branch from its upstream. It never
	// merges and never rebases.
	Pull(ctx context.Context, root string) (string, error)
	// Push sends the current branch to its configured upstream.
	Push(ctx context.Context, root string) (string, error)
}

// GitRepo is the repository git reports for a folder.
type GitRepo struct{ Root string }

// GitDiscovery is the repositories a scan found, as canonical work-tree roots
// in walk order. Truncated reports the scan stopped at its time budget before
// it walked the whole tree: Repos holds what it found.
type GitDiscovery struct {
	Repos     []string
	Truncated bool
}

// GitStatus is one reading of a repository. Branch is empty when HEAD is
// detached; Upstream, Ahead, and Behind are empty/zero without one.
type GitStatus struct {
	Root      string
	Branch    string
	Detached  bool
	Upstream  string
	Ahead     int
	Behind    int
	Changes   []GitChange
	Truncated bool
}

// GitChange is one path the reading holds. Index and Worktree carry git's
// own status letter for each side of the index — M, A, D, R, C, T — and ""
// means unchanged. Untracked marks a path git does not track at all;
// Conflict marks an unmerged one. Those two states leave both sides off, so
// a conflicted path carries neither an Index nor a Worktree letter.
type GitChange struct {
	Path      string
	Index     string
	Worktree  string
	Untracked bool
	Conflict  bool
}

// GitRevision names a side of the index a Content read takes.
type GitRevision string

const (
	GitHead     GitRevision = "head"
	GitIndex    GitRevision = "index"
	GitWorktree GitRevision = "worktree"
)

// GitFile is one path's content at one revision. Missing reports a revision
// that does not hold the path, Binary or previewable media content has Bytes
// (bounded by the caller's limit), MediaType is the detected file type, and
// Truncated reports content over the caller's limit.
type GitFile struct {
	Text      string
	Bytes     []byte
	MediaType string
	Binary    bool
	Missing   bool
	Truncated bool
}

// GitCommit is what a commit produced: the new commit's abbreviated hash and
// its subject line.
type GitCommit struct {
	Hash    string
	Subject string
}

// GitStat is one staged file's size of change: lines added and removed,
// or Binary when git cannot count lines.
type GitStat struct {
	Path           string
	Added, Deleted int
	Binary         bool
}

// GitCommitText is one earlier commit's message.
type GitCommitText struct{ Subject, Body string }

// GitUnavailable is why the host's git cannot serve a directory. Reason is
// machine-readable and one of the constants below; Detail is git's own words
// when it has any.
type GitUnavailable struct {
	Reason string
	Detail string
}

// GitInstallOffer reports the host's Git and the actions the UI can offer.
type GitInstallOffer struct {
	Installed  bool     `json:"installed"`
	CanInstall bool     `json:"canInstall"`
	Method     string   `json:"method,omitempty"`
	Guide      string   `json:"guide,omitempty"`
	Commands   []string `json:"commands,omitempty"`
	GuideURL   string   `json:"guideUrl,omitempty"`
}

type GitInstaller interface {
	Offer(ctx context.Context) GitInstallOffer
	Install(ctx context.Context) (GitInstallOffer, error)
}

var (
	ErrGitInstallRunning = errors.New("a Git installation is already running")
	ErrGitInstallManual  = errors.New("Git needs to be installed using the guide")
)

const (
	GitMissingBinary = "git_missing"
	GitMissingDir    = "missing"
	GitNotRepo       = "not_a_repository"
	GitFailed        = "error"
)

func (e *GitUnavailable) Error() string {
	if e.Detail != "" {
		return e.Detail
	}
	return e.Reason
}

// GitError is git's own refusal: the argv it ran, its exit code, and the
// message it printed. Callers show Message; the application maps it onto an
// answer the owner reads.
type GitError struct {
	Command string
	Code    int
	Message string
}

func (e *GitError) Error() string { return e.Message }
