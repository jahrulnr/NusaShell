// Package appgit is the source-control use cases of a thread's side pane:
// read the repositories a place holds, operate one of them, and describe
// what is staged. The host's git is behind dservice.Git; this package decides
// what the owner may touch and what "before" and "after" mean.
package appgit

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/sync/singleflight"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/prompt"
)

// Places answers the folders a place works in — *appconversation.ConversationApp
// satisfies it.
type Places interface {
	OwnerPlace(ctx context.Context, p appconversation.Place) (appconversation.OwnerPlace, error)
}

// repository is a repository and the git that serves it: this computer's,
// or a container's own.
type repository struct {
	dservice.GitRepo
	git       dservice.Git
	container bool
	// project is the thread's project when the files are in a container.
	project string
}

// Text runs one-shot text tasks and reports the utility model's window so
// the request can be sized to it — *appconversation.ConversationApp
// satisfies it.
type Text interface {
	RunText(ctx context.Context, call appconversation.TextCall) (appconversation.TextAnswer, error)
	UtilityWindow(ctx context.Context) (window, maxOutput int, err error)
}

// Projects lists the projects, so a staged diff can name the ones whose
// folders it comes from.
type Projects interface {
	List(ctx context.Context) ([]aggregate.Project, error)
}

type Options struct {
	Git dservice.Git
	// Container answers the git inside a container; nil serves none.
	Container func(ctx context.Context, id string) (dservice.Git, error)
	Installer dservice.GitInstaller
	Places    Places
	Text      Text
	// Projects is required by Message alone.
	Projects Projects
	// Log receives warnings the use case shrugs off; nil means slog.Default.
	Log *slog.Logger
}

// App is the source-control use case.
type App struct {
	git       dservice.Git
	container func(ctx context.Context, id string) (dservice.Git, error)
	installer dservice.GitInstaller
	places    Places
	text      Text
	projects  Projects
	log       *slog.Logger
	// writing shares one model call between identical Message requests.
	writing singleflight.Group
}

// New builds the use case over the host's git, the place's folders, and the
// utility model.
func New(o Options) *App {
	log := o.Log
	if log == nil {
		log = slog.Default()
	}
	return &App{git: o.Git, container: o.Container, installer: o.Installer, places: o.Places, text: o.Text, projects: o.Projects, log: log}
}

func (a *App) InstallOffer(ctx context.Context) (dservice.GitInstallOffer, error) {
	if a.installer == nil {
		return dservice.GitInstallOffer{}, apperror.New(503, "the Git installer is unavailable", nil)
	}
	return a.installer.Offer(ctx), nil
}

func (a *App) Install(ctx context.Context) (dservice.GitInstallOffer, error) {
	if a.installer == nil {
		return dservice.GitInstallOffer{}, apperror.New(503, "the Git installer is unavailable", nil)
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	offer, err := a.installer.Install(ctx)
	switch {
	case err == nil:
		return offer, nil
	case errors.Is(err, dservice.ErrGitInstallManual):
		return offer, apperror.NewCoded(409, "git_install_manual", "Follow the Git installation guide for this machine.", err)
	case errors.Is(err, dservice.ErrGitInstallRunning):
		return offer, apperror.NewCoded(409, "git_install_running", "Git installation is already running.", err)
	default:
		return offer, apperror.New(502, "Could not install Git. Follow the installation guide or try again.", err)
	}
}

const (
	// diffLimit bounds one side of a diff the owner reads.
	diffLimit = 256 << 10
	// diffMediaLimit bounds one side of a media preview.
	diffMediaLimit = 25 << 20
	// commitMessageLimit bounds a commit message the owner commits. git receives
	// it as one argument, so an oversized one would fail the process start; the
	// bound refuses it as the owner's own 400 before that.
	commitMessageLimit = 32 << 10
	// messageMaxRunes bounds a generated commit message, the ellipsis included.
	messageMaxRunes = 2000
	// maxPaths bounds one batch of paths.
	maxPaths = 200
	// localTimeout bounds a request that only touches the local repository.
	localTimeout = 30 * time.Second
	// networkTimeout bounds a pull or a push.
	networkTimeout = 2 * time.Minute
)

// RepoView is one of the place's folders and whether the host's git serves it.
// A discovered nested repository is a RepoView of its own, with Path equal to
// its root.
type RepoView struct {
	Path      string `json:"path"`
	Available bool   `json:"available"`
	RepoRoot  string `json:"repoRoot,omitempty"`
	Reason    string `json:"reason,omitempty"`
	Detail    string `json:"detail,omitempty"`
}

// ChangeView is one path the reading holds; see GitChange for the letters.
type ChangeView struct {
	Path      string `json:"path"`
	Index     string `json:"index,omitempty"`
	Worktree  string `json:"worktree,omitempty"`
	Untracked bool   `json:"untracked,omitempty"`
	Conflict  bool   `json:"conflict,omitempty"`
}

// StatusView is one repository reading. Root is the place folder asked for,
// RepoRoot the work-tree root git reports, and every ChangeView.Path is
// relative to RepoRoot.
type StatusView struct {
	Root      string       `json:"root"`
	RepoRoot  string       `json:"repoRoot"`
	Branch    string       `json:"branch"`
	Detached  bool         `json:"detached,omitempty"`
	Upstream  string       `json:"upstream,omitempty"`
	Ahead     int          `json:"ahead"`
	Behind    int          `json:"behind"`
	Truncated bool         `json:"truncated,omitempty"`
	Changes   []ChangeView `json:"changes"`
}

// SideView is one panel of a diff: the revision's text or why there is none.
type SideView struct {
	Text      string `json:"text"`
	MediaType string `json:"mediaType,omitempty"`
	Missing   bool   `json:"missing,omitempty"`
	Binary    bool   `json:"binary,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}

type DiffView struct {
	Path   string   `json:"path"`
	Staged bool     `json:"staged"`
	Before SideView `json:"before"`
	After  SideView `json:"after"`
}

type CommitView struct {
	Hash    string     `json:"hash"`
	Subject string     `json:"subject"`
	Status  StatusView `json:"status"`
}

type OpView struct {
	Output string     `json:"output"`
	Status StatusView `json:"status"`
}

// RepoList is a place's repository detection: one RepoView per folder,
// primary first, each followed by the nested repositories found under it.
// Truncated reports that some folder's scan stopped at its time budget
// before walking the whole tree, so a repository may be missing.
type RepoList struct {
	Roots     []RepoView `json:"roots"`
	Truncated bool       `json:"truncated,omitempty"`
}

// reposDiscoveryBudget bounds the detection of one place: every folder's
// scan shares it, so a project with many large folders cannot hold the
// request open. A place that runs out of time answers what it scanned and
// reports Truncated.
var reposDiscoveryBudget = 2 * time.Second

// Repos answers one RepoView per folder of the place, primary first, each
// followed by the nested repositories found under it. A folder git does not
// serve is an answer, not a failure: only the request's own cancellation or
// deadline fails the list.
func (a *App) Repos(ctx context.Context, p appconversation.Place) (RepoList, error) {
	ctx, cancel := context.WithTimeout(ctx, localTimeout)
	defer cancel()
	at, git, err := a.at(ctx, p)
	if err != nil {
		return RepoList{}, err
	}
	discoverCtx, cancelDiscover := context.WithTimeout(ctx, reposDiscoveryBudget)
	defer cancelDiscover()
	out := RepoList{Roots: make([]RepoView, 0, len(at.Folders))}
	seen := map[string]bool{}
scan:
	for _, root := range at.Folders {
		view := RepoView{Path: root}
		repo, err := git.Locate(ctx, root)
		switch {
		case err == nil:
			view.Available, view.RepoRoot = true, repo.Root
			seen[filepath.Clean(repo.Root)] = true
		case isContextEnd(err):
			return RepoList{}, gitError(err)
		default:
			view.Reason, view.Detail = locateReason(err)
		}
		if view.Reason == dservice.GitMissingBinary {
			out.Roots = append(out.Roots, view)
			continue
		}
		found, err := git.Discover(discoverCtx, root)
		var unavailable *dservice.GitUnavailable
		switch {
		case isContextEnd(err) && ctx.Err() != nil:
			return RepoList{}, gitError(err)
		case isContextEnd(err):
			// The place's discovery budget is spent: answer what was
			// scanned; the folders still queued go unscanned.
			out.Truncated = true
			out.Roots = append(out.Roots, view)
			break scan
		case errors.As(err, &unavailable) && unavailable.Reason == dservice.GitMissingDir:
		case err != nil:
			a.log.Warn("nested repository scan failed", "root", root, "error", err)
		}
		out.Roots = append(out.Roots, view)
		if err == nil {
			out.Truncated = out.Truncated || found.Truncated
			for _, nested := range found.Repos {
				if seen[filepath.Clean(nested)] {
					continue
				}
				seen[filepath.Clean(nested)] = true
				out.Roots = append(out.Roots, RepoView{Path: nested, Available: true, RepoRoot: nested})
			}
		}
	}
	return out, nil
}

// Status reads one folder's repository.
func (a *App) Status(ctx context.Context, p appconversation.Place, root string) (StatusView, error) {
	ctx, cancel := context.WithTimeout(ctx, localTimeout)
	defer cancel()
	listed, repo, err := a.locate(ctx, p, root)
	if err != nil {
		return StatusView{}, err
	}
	st, err := repo.git.Status(ctx, repo.Root)
	if err != nil {
		return StatusView{}, gitError(err)
	}
	return statusView(listed, repo.Root, st), nil
}

// Stage records each path's working-tree state in the index.
func (a *App) Stage(ctx context.Context, p appconversation.Place, root string, paths []string) (StatusView, error) {
	ctx, cancel := context.WithTimeout(ctx, localTimeout)
	defer cancel()
	return a.mutate(ctx, p, root, paths, stageable, dservice.Git.Stage)
}

// Unstage drops each path's index change and keeps the working tree.
func (a *App) Unstage(ctx context.Context, p appconversation.Place, root string, paths []string) (StatusView, error) {
	ctx, cancel := context.WithTimeout(ctx, localTimeout)
	defer cancel()
	return a.mutate(ctx, p, root, paths, unstageable, dservice.Git.Unstage)
}

// StageAll records every working-tree change in the index at once. A live
// status holding a conflict refuses it: `git add -A` would stage the
// conflicted file's working copy and mark the conflict resolved without
// anyone having resolved it.
func (a *App) StageAll(ctx context.Context, p appconversation.Place, root string) (StatusView, error) {
	ctx, cancel := context.WithTimeout(ctx, localTimeout)
	defer cancel()
	return a.mutateAll(ctx, p, root, stageAllClear, dservice.Git.StageAll)
}

// UnstageAll drops every index change and keeps the working tree.
func (a *App) UnstageAll(ctx context.Context, p appconversation.Place, root string) (StatusView, error) {
	ctx, cancel := context.WithTimeout(ctx, localTimeout)
	defer cancel()
	return a.mutateAll(ctx, p, root, nil, dservice.Git.UnstageAll)
}

// stageAllClear is StageAll's veto over the live status: one conflicted path
// is enough to refuse, because staging it would resolve the conflict silently.
func stageAllClear(st dservice.GitStatus) error {
	if slices.ContainsFunc(st.Changes, func(c dservice.GitChange) bool { return c.Conflict }) {
		return apperror.NewCoded(409, "conflict", "Resolve the conflicted files first — staging them all would mark them resolved.", nil)
	}
	return nil
}

// mutateAll runs one whole-index operation: it reads the live status, lets
// veto refuse it before anything is staged, runs the port verb, and answers
// a second reading taken after it. A nil veto stages unconditionally.
func (a *App) mutateAll(ctx context.Context, p appconversation.Place, root string,
	veto func(dservice.GitStatus) error, act func(dservice.Git, context.Context, string) error) (StatusView, error) {
	listed, repo, err := a.locate(ctx, p, root)
	if err != nil {
		return StatusView{}, err
	}
	live, err := repo.git.Status(ctx, repo.Root)
	if err != nil {
		return StatusView{}, gitError(err)
	}
	if veto != nil {
		if err := veto(live); err != nil {
			return StatusView{}, err
		}
	}
	if err := act(repo.git, ctx, repo.Root); err != nil {
		return StatusView{}, gitError(err)
	}
	after, err := repo.git.Status(ctx, repo.Root)
	if err != nil {
		return StatusView{}, gitError(err)
	}
	return statusView(listed, repo.Root, after), nil
}

// Discard throws a tracked path's working-tree change away (untracked false),
// or deletes an untracked file (untracked true).
func (a *App) Discard(ctx context.Context, p appconversation.Place, root string, paths []string, untracked bool) (StatusView, error) {
	ctx, cancel := context.WithTimeout(ctx, localTimeout)
	defer cancel()
	if untracked {
		return a.mutate(ctx, p, root, paths, deletable, dservice.Git.Delete)
	}
	return a.mutate(ctx, p, root, paths, restorable, dservice.Git.Restore)
}

// Diff compares one path at the two revisions its live record names: the
// staged diff is HEAD against the index, the unstaged one the index (HEAD for an
// unmerged path) against the work tree.
func (a *App) Diff(ctx context.Context, p appconversation.Place, root, path string, staged bool) (DiffView, error) {
	ctx, cancel := context.WithTimeout(ctx, localTimeout)
	defer cancel()
	repo, before, after, err := a.diffRevisions(ctx, p, root, path, staged)
	if err != nil {
		return DiffView{}, err
	}
	left, err := repo.git.Content(ctx, repo.Root, path, before, diffLimit)
	if err != nil {
		return DiffView{}, gitError(err)
	}
	right, err := repo.git.Content(ctx, repo.Root, path, after, diffLimit)
	if err != nil {
		return DiffView{}, gitError(err)
	}
	return DiffView{Path: path, Staged: staged, Before: sideView(left), After: sideView(right)}, nil
}

// DiffMedia reads one bounded side of the same live diff the dialog names.
// The content is separate from Diff's JSON so opening a normal text diff does
// not transfer binary media bytes.
func (a *App) DiffMedia(ctx context.Context, p appconversation.Place, root, path string, staged bool, side string) ([]byte, string, error) {
	ctx, cancel := context.WithTimeout(ctx, localTimeout)
	defer cancel()
	if side != "before" && side != "after" {
		return nil, "", apperror.New(400, "side must be before or after", nil)
	}
	repo, before, after, err := a.diffRevisions(ctx, p, root, path, staged)
	if err != nil {
		return nil, "", err
	}
	revision := before
	if side == "after" {
		revision = after
	}
	file, err := repo.git.Content(ctx, repo.Root, path, revision, diffMediaLimit)
	if err != nil {
		return nil, "", gitError(err)
	}
	if file.Missing {
		return nil, "", apperror.New(404, "that side of the diff has no file", nil)
	}
	if file.Truncated {
		return nil, "", apperror.New(413, "the media file is too large to preview", nil)
	}
	content := file.Bytes
	if !file.Binary {
		content = []byte(file.Text)
	}
	mediaType := file.MediaType
	if mediaType == "" {
		mediaType = "application/octet-stream"
	}
	return content, mediaType, nil
}

// diffRevisions is the shared use-case decision for which two live git
// revisions the dialog compares.
func (a *App) diffRevisions(ctx context.Context, p appconversation.Place, root, path string, staged bool) (repository, dservice.GitRevision, dservice.GitRevision, error) {
	if strings.TrimSpace(path) == "" {
		return repository{}, "", "", apperror.New(400, "a path is required", nil)
	}
	_, repo, err := a.locate(ctx, p, root)
	if err != nil {
		return repository{}, "", "", err
	}
	live, err := repo.git.Status(ctx, repo.Root)
	if err != nil {
		return repository{}, "", "", gitError(err)
	}
	before, after, ok := baseline(live.Changes, path, staged)
	if !ok {
		return repository{}, "", "", changed(path)
	}
	return repo, before, after, nil
}

// Commit records the staged changes under message, then answers the commit
// and a fresh reading.
func (a *App) Commit(ctx context.Context, p appconversation.Place, root, message string) (CommitView, error) {
	ctx, cancel := context.WithTimeout(ctx, localTimeout)
	defer cancel()
	if strings.TrimSpace(message) == "" {
		return CommitView{}, apperror.New(400, "a commit message is required", nil)
	}
	if len(message) > commitMessageLimit {
		return CommitView{}, apperror.New(400, "a commit message is at most 32 KiB", nil)
	}
	listed, repo, err := a.locate(ctx, p, root)
	if err != nil {
		return CommitView{}, err
	}
	live, err := repo.git.Status(ctx, repo.Root)
	if err != nil {
		return CommitView{}, gitError(err)
	}
	if !slices.ContainsFunc(live.Changes, unstageable) {
		return CommitView{}, apperror.NewCoded(409, "conflict", "there is nothing staged to commit", nil)
	}
	made, err := repo.git.Commit(ctx, repo.Root, message)
	if err != nil {
		return CommitView{}, gitError(err)
	}
	after, err := repo.git.Status(ctx, repo.Root)
	if err != nil {
		return CommitView{}, gitError(err)
	}
	return CommitView{Hash: made.Hash, Subject: made.Subject, Status: statusView(listed, repo.Root, after)}, nil
}

// Pull fast-forwards the current branch from its upstream.
func (a *App) Pull(ctx context.Context, p appconversation.Place, root string) (OpView, error) {
	ctx, cancel := context.WithTimeout(ctx, networkTimeout)
	defer cancel()
	return a.transfer(ctx, p, root, dservice.Git.Pull)
}

// Push sends the current branch to its upstream.
func (a *App) Push(ctx context.Context, p appconversation.Place, root string) (OpView, error) {
	ctx, cancel := context.WithTimeout(ctx, networkTimeout)
	defer cancel()
	return a.transfer(ctx, p, root, dservice.Git.Push)
}

// Message asks the utility model for a commit message for the staged
// changes. The prompt is sized to the model's context window: the file list
// and recent commits always fit, and the diff excerpts take what remains.
// It never commits and never stages.
func (a *App) Message(request context.Context, p appconversation.Place, root string) (string, error) {
	ctx, cancel := context.WithTimeout(request, localTimeout)
	defer cancel()
	listed, repo, err := a.locate(ctx, p, root)
	if err != nil {
		return "", err
	}
	window, maxOutput, err := a.text.UtilityWindow(ctx)
	if err != nil {
		return "", err
	}
	// The runner sends the task's own prompt; its length sizes the budget.
	system := prompt.SystemPrompt(enum.TextTaskCommitMessage.Prompt(""))
	budget := messageBudget(window, maxOutput, len(system))
	readLimit := min(budget+(1<<20), maxDiffRead)
	staged, cut, err := repo.git.Staged(ctx, repo.Root, readLimit)
	if err != nil {
		return "", gitError(err)
	}
	if strings.TrimSpace(staged) == "" {
		return "", apperror.NewCoded(409, "conflict", "stage some changes first — there is nothing to describe", nil)
	}
	live, err := repo.git.Status(ctx, repo.Root)
	if err != nil {
		return "", gitError(err)
	}
	branch := live.Branch
	if live.Detached {
		branch = "(detached)"
	}
	commits, err := repo.git.RecentCommits(ctx, repo.Root, messageCommits)
	if err != nil {
		a.log.Warn("recent commits unreadable; generating the message without them", "error", err)
		commits = nil
	}
	stats, err := repo.git.StagedStat(ctx, repo.Root)
	if err != nil {
		return "", gitError(err)
	}
	user := messageInput(branch, commits, stats, staged, cut, budget, readLimit)
	// The diff carries the words of every project that holds this repository,
	// whatever place it was opened from.
	projects, err := a.projects.List(ctx)
	if err != nil {
		return "", err
	}
	owners := dservice.ProjectsHolding(projects, listed, repo.Root)
	if repo.container {
		// A path in a container says nothing about a folder here.
		owners = nil
		if repo.project != "" {
			owners = []string{repo.project}
		}
	}
	// The call outlives the request that started it: a browser can drop a
	// silent connection while the model writes, and the same question asked
	// again joins the running call instead of paying for a second one. The
	// prompt is part of the key, so a changed index is a new call.
	call := dservice.WithContentOf(dservice.WithoutProjectContent(context.WithoutCancel(ctx)), owners...)
	key := strings.Join([]string{p.ConversationID, p.TargetID, listed, repo.Root, user}, "\x00")
	// The task's time limit (enum.TextTaskCommitMessage) stays under the ten
	// minutes the browser waits, and above the provider adapters' own idle
	// limits, so a slow model finishes and a stalled one fails with its own
	// error first.
	written := a.writing.DoChan(key, func() (any, error) {
		res, err := a.text.RunText(call, appconversation.TextCall{Task: enum.TextTaskCommitMessage, ConversationID: p.ConversationID, User: user})
		return res.Text, err
	})
	var answer string
	select {
	case <-request.Done():
		return "", appconversation.UtilityError(request.Err())
	case res := <-written:
		if res.Err != nil {
			return "", appconversation.UtilityError(res.Err)
		}
		answer = res.Val.(string)
	}
	message := cleanMessage(answer)
	if message == "" {
		return "", apperror.New(502, "the model gave no commit message", nil)
	}
	return message, nil
}

// at answers the place's folders and the git that serves them.
func (a *App) at(ctx context.Context, p appconversation.Place) (appconversation.OwnerPlace, dservice.Git, error) {
	at, err := a.places.OwnerPlace(ctx, p)
	if err != nil || at.Container == "" {
		return at, a.git, err
	}
	if a.container == nil {
		return at, nil, apperror.NewCoded(400, "remote_thread", "this thread works in a container", nil)
	}
	git, err := a.container(ctx, at.Container)
	return at, git, err
}

// locate resolves root to the place's own folder and to the repository git
// reports for it. The place's spelling is kept, so answers name the folder the
// way the place lists it: one of its folders, or a repository nested in one.
func (a *App) locate(ctx context.Context, p appconversation.Place, root string) (string, repository, error) {
	if strings.TrimSpace(root) == "" {
		return "", repository{}, notPlaceFolder()
	}
	at, git, err := a.at(ctx, p)
	if err != nil {
		return "", repository{}, err
	}
	out := repository{git: git, container: at.Container != ""}
	if at.Container != "" {
		out.project = at.ProjectID
	}
	want := at.Clean(root)
	for _, listed := range at.Folders {
		if at.Clean(listed) == want {
			if out.GitRepo, err = git.Locate(ctx, listed); err != nil {
				return "", repository{}, gitError(err)
			}
			return listed, out, nil
		}
	}
	for _, listed := range at.Folders {
		// A nested repository is accepted only when git reports the path as
		// its own root, so a subfolder of another repository or a symlink
		// out of the folder is refused.
		if !at.Within(listed, want) {
			continue
		}
		if repo, err := git.Locate(ctx, want); err == nil && at.Clean(repo.Root) == want {
			out.GitRepo = repo
			return want, out, nil
		}
	}
	return "", repository{}, notPlaceFolder()
}

func notPlaceFolder() error {
	return apperror.New(400, "that folder is not one of this place's folders", nil)
}

// mutate runs one operation over a batch of paths. Every path must still hold
// a record of the kind the operation acts on in the live status, and the whole
// batch is checked before the port is called. The answer is a second reading,
// taken after the operation.
func (a *App) mutate(ctx context.Context, p appconversation.Place, root string, paths []string,
	holds func(dservice.GitChange) bool, act func(dservice.Git, context.Context, string, []string) error) (StatusView, error) {
	if err := checkBatch(paths); err != nil {
		return StatusView{}, err
	}
	listed, repo, err := a.locate(ctx, p, root)
	if err != nil {
		return StatusView{}, err
	}
	live, err := repo.git.Status(ctx, repo.Root)
	if err != nil {
		return StatusView{}, gitError(err)
	}
	for _, path := range paths {
		if !slices.ContainsFunc(live.Changes, func(c dservice.GitChange) bool { return c.Path == path && holds(c) }) {
			return StatusView{}, changed(path)
		}
	}
	if err := act(repo.git, ctx, repo.Root, paths); err != nil {
		return StatusView{}, gitError(err)
	}
	after, err := repo.git.Status(ctx, repo.Root)
	if err != nil {
		return StatusView{}, gitError(err)
	}
	return statusView(listed, repo.Root, after), nil
}

// transfer runs a network command over the repository and answers its output
// with a fresh reading.
func (a *App) transfer(ctx context.Context, p appconversation.Place, root string,
	run func(dservice.Git, context.Context, string) (string, error)) (OpView, error) {
	listed, repo, err := a.locate(ctx, p, root)
	if err != nil {
		return OpView{}, err
	}
	out, err := run(repo.git, ctx, repo.Root)
	if err != nil {
		return OpView{}, gitError(err)
	}
	after, err := repo.git.Status(ctx, repo.Root)
	if err != nil {
		return OpView{}, gitError(err)
	}
	return OpView{Output: out, Status: statusView(listed, repo.Root, after)}, nil
}

// The records a mutation may act on. A path is operable only while the live
// status holds a record of the kind the operation needs.
func stageable(c dservice.GitChange) bool   { return c.Worktree != "" || c.Untracked || c.Conflict }
func unstageable(c dservice.GitChange) bool { return c.Index != "" }
func restorable(c dservice.GitChange) bool  { return c.Worktree != "" && !c.Untracked && !c.Conflict }
func deletable(c dservice.GitChange) bool   { return c.Untracked }

// checkBatch refuses an empty batch, a batch past maxPaths, and a blank path.
func checkBatch(paths []string) error {
	switch {
	case len(paths) == 0:
		return apperror.New(400, "choose at least one path", nil)
	case len(paths) > maxPaths:
		return apperror.New(400, fmt.Sprintf("at most %d paths at once", maxPaths), nil)
	}
	for _, path := range paths {
		if strings.TrimSpace(path) == "" {
			return apperror.New(400, "a path is required", nil)
		}
	}
	return nil
}

// baseline picks the two revisions a diff of path compares, from the first
// live record the diff applies to. ok is false when none does.
func baseline(changes []dservice.GitChange, path string, staged bool) (before, after dservice.GitRevision, ok bool) {
	for _, c := range changes {
		if c.Path != path {
			continue
		}
		switch {
		case staged && c.Index != "":
			return dservice.GitHead, dservice.GitIndex, true
		case !staged && c.Conflict:
			return dservice.GitHead, dservice.GitWorktree, true
		case !staged && (c.Worktree != "" || c.Untracked):
			return dservice.GitIndex, dservice.GitWorktree, true
		}
	}
	return "", "", false
}

// changed is the refusal for a path the live status no longer holds.
func changed(path string) error {
	return apperror.NewCoded(409, "conflict", path+" changed since it was listed — refresh and try again", nil)
}

func sideView(f dservice.GitFile) SideView {
	return SideView{Text: f.Text, MediaType: f.MediaType, Missing: f.Missing, Binary: f.Binary, Truncated: f.Truncated}
}

// statusView projects one git reading onto the wire view, under the place's
// spelling of the folder.
func statusView(root, repoRoot string, st dservice.GitStatus) StatusView {
	view := StatusView{
		Root:      root,
		RepoRoot:  repoRoot,
		Branch:    st.Branch,
		Detached:  st.Detached,
		Upstream:  st.Upstream,
		Ahead:     st.Ahead,
		Behind:    st.Behind,
		Truncated: st.Truncated,
		Changes:   make([]ChangeView, 0, len(st.Changes)),
	}
	for _, c := range st.Changes {
		view.Changes = append(view.Changes, ChangeView{
			Path:      c.Path,
			Index:     c.Index,
			Worktree:  c.Worktree,
			Untracked: c.Untracked,
			Conflict:  c.Conflict,
		})
	}
	return view
}

// locateReason names why git does not serve a folder: the port's own reason
// when it has one.
func locateReason(err error) (reason, detail string) {
	if u, ok := errors.AsType[*dservice.GitUnavailable](err); ok {
		return u.Reason, u.Detail
	}
	return "error", err.Error()
}

func isContextEnd(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// gitError turns a port failure into the answer the owner reads: a sentence
// for a folder git does not serve, git's own words for a refusal, and the
// request's own end for a deadline or a cancellation. Anything else is a
// failure of the server.
func gitError(err error) error {
	if u, ok := errors.AsType[*dservice.GitUnavailable](err); ok {
		sentence := unavailableSentence(u.Reason)
		if detail := strings.TrimSpace(u.Detail); detail != "" {
			sentence += "\n" + detail
		}
		return apperror.NewCoded(409, "conflict", sentence, err)
	}
	if refusal, ok := errors.AsType[*dservice.GitError](err); ok {
		detail := strings.TrimSpace(refusal.Message)
		if detail == "" {
			detail = "git refused the operation"
		}
		return apperror.NewCoded(409, "conflict", detail, err)
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return apperror.New(504, "git did not finish in time", err)
	case errors.Is(err, context.Canceled):
		return apperror.New(408, "the request was canceled", err)
	}
	return apperror.New(500, "git failed", err)
}

func unavailableSentence(reason string) string {
	switch reason {
	case dservice.GitMissingBinary:
		return "git is not installed on this machine, or not on the server's PATH"
	case dservice.GitMissingDir:
		return "the folder does not exist"
	case dservice.GitNotRepo:
		return "this folder is not inside a git repository"
	}
	return "git could not read this repository"
}

// cleanMessage keeps the commit message a model wrote: without a fence or
// quotes wrapped around it, and bounded to messageMaxRunes runes.
func cleanMessage(raw string) string {
	return clip(appconversation.UnwrapAnswer(raw), messageMaxRunes)
}

// clip keeps at most n runes of s, the ellipsis counted inside n — the cut
// thread titles use too.
func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return strings.TrimSpace(string(r[:n-1])) + "…"
}
