package admin

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
)

const gitUsage = `usage: ` + CLIName + ` git <command> [flags]

Source control for a place's folders, through the running server — the same
use case and gates the WebUI's Git tab goes through. Every command takes
--addr HOST:PORT (default $` + EnvAddr + `, else the configured port) and names
its place with --workspace PATH, --project ID, or --conversation ID; with none
given the current directory is the workspace. --root PATH picks the folder
inside the place — when it is omitted a workspace-only place resolves to its
own folder, and any other place resolves when it holds exactly one.

  repos                                  the place's folders and which hold a repository
  status                                 branch, ahead/behind, and every changed path
  diff [--path P] [--staged]             one path's two sides
  stage [--path P]... [--all]            record working-tree changes in the index
  unstage [--path P]... [--all]          drop index changes, keep the working tree
  discard --path P... [--untracked] --yes   throw changes away
  commit [-m TEXT]                       commit; without -m the model writes the message first
  pull                                   fetch and merge the upstream
  push                                   push the branch to its remote
  message                                print the commit message the model would write

--json prints the server's answer unchanged on repos, status, diff, message,
and commit.
`

// gitRepoWire is one of the place's folders and whether git serves it.
type gitRepoWire struct {
	Path      string `json:"path"`
	Available bool   `json:"available"`
	RepoRoot  string `json:"repoRoot"`
	Reason    string `json:"reason"`
	Detail    string `json:"detail"`
}

type gitChangeWire struct {
	Path      string `json:"path"`
	Index     string `json:"index"`
	Worktree  string `json:"worktree"`
	Untracked bool   `json:"untracked"`
	Conflict  bool   `json:"conflict"`
}

type gitStatusWire struct {
	Root      string          `json:"root"`
	RepoRoot  string          `json:"repoRoot"`
	Branch    string          `json:"branch"`
	Detached  bool            `json:"detached"`
	Upstream  string          `json:"upstream"`
	Ahead     int             `json:"ahead"`
	Behind    int             `json:"behind"`
	Truncated bool            `json:"truncated"`
	Changes   []gitChangeWire `json:"changes"`
}

type gitSideWire struct {
	Text      string `json:"text"`
	MediaType string `json:"mediaType"`
	Missing   bool   `json:"missing"`
	Binary    bool   `json:"binary"`
	Truncated bool   `json:"truncated"`
}

type gitDiffWire struct {
	Path   string      `json:"path"`
	Staged bool        `json:"staged"`
	Before gitSideWire `json:"before"`
	After  gitSideWire `json:"after"`
}

type gitCommitWire struct {
	Hash    string        `json:"hash"`
	Subject string        `json:"subject"`
	Status  gitStatusWire `json:"status"`
}

type gitOpWire struct {
	Output string        `json:"output"`
	Status gitStatusWire `json:"status"`
}

// gitPathsBody mirrors the stage/unstage body; All and Paths are alternatives.
type gitPathsBody struct {
	Root  string   `json:"root"`
	Paths []string `json:"paths,omitempty"`
	All   bool     `json:"all"`
}

type gitDiscardBody struct {
	Root      string   `json:"root"`
	Paths     []string `json:"paths"`
	Untracked bool     `json:"untracked"`
}

type gitCommitBody struct {
	Root    string `json:"root"`
	Message string `json:"message"`
}

type gitRootBody struct {
	Root string `json:"root"`
}

// errGitAmbiguous marks a place that names several folders without --root;
// it is a usage answer (exit 2), not a server failure.
var errGitAmbiguous = errors.New("the place has several folders — pass --root to name one")

// Git is the `nusashell git` handler.
func Git(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	_ = stdin
	if len(args) == 0 {
		fmt.Fprint(stderr, gitUsage)
		return 2
	}
	switch args[0] {
	case "-h", "--help", "help":
		fmt.Fprint(stdout, gitUsage)
		return 0
	}
	verb, rest := args[0], args[1:]
	switch verb {
	case "repos", "status", "diff", "stage", "unstage", "discard", "commit", "pull", "push", "message":
	default:
		fmt.Fprintf(stderr, "%s: unknown git command %q\n", CLIName, verb)
		fmt.Fprint(stderr, gitUsage)
		return 2
	}

	fs := flag.NewFlagSet("git "+verb, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, gitUsage) }
	addr := fs.String("addr", "", "the server's HOST:PORT")
	workspace := fs.String("workspace", "", "the workspace folder the place works in")
	project := fs.String("project", "", "the project id")
	conversation := fs.String("conversation", "", "the conversation id")
	var rootFlag *string
	if verb != "repos" {
		rootFlag = fs.String("root", "", "the folder inside the place")
	}
	var jsonFlag *bool
	if verb == "repos" || verb == "status" || verb == "diff" || verb == "message" || verb == "commit" {
		jsonFlag = fs.Bool("json", false, "print the server's JSON answer")
	}

	var paths []string
	pathFn := func(s string) error { paths = append(paths, s); return nil }
	var allFlag, untrackedFlag, stagedFlag, yesFlag *bool
	var diffPathFlag, shortMsgFlag, longMsgFlag *string
	switch verb {
	case "diff":
		diffPathFlag = fs.String("path", "", "limit the diff to one path")
		stagedFlag = fs.Bool("staged", false, "diff the index against HEAD instead of the work tree")
	case "stage", "unstage":
		fs.Func("path", "a path to act on (repeatable)", pathFn)
		allFlag = fs.Bool("all", false, "act on every change at once")
	case "discard":
		fs.Func("path", "a path to discard (repeatable)", pathFn)
		untrackedFlag = fs.Bool("untracked", false, "delete untracked files instead of restoring tracked changes")
		yesFlag = fs.Bool("yes", false, "confirm the discard")
	case "commit":
		shortMsgFlag = fs.String("m", "", "the commit message")
		longMsgFlag = fs.String("message", "", "the commit message")
	}
	if err := fs.Parse(rest); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(stderr, "%s: git %s takes no positional arguments\n", CLIName, verb)
		fmt.Fprint(stderr, gitUsage)
		return 2
	}
	all, untracked, staged, yes := false, false, false, false
	if allFlag != nil {
		all = *allFlag
	}
	if untrackedFlag != nil {
		untracked = *untrackedFlag
	}
	if stagedFlag != nil {
		staged = *stagedFlag
	}
	if yesFlag != nil {
		yes = *yesFlag
	}
	if verb == "stage" || verb == "unstage" {
		if all && len(paths) > 0 {
			fmt.Fprintf(stderr, "%s: git %s takes --path or --all, not both\n", CLIName, verb)
			return 2
		}
		if !all && len(paths) == 0 {
			fmt.Fprintf(stderr, "%s: git %s needs --path or --all\n", CLIName, verb)
			return 2
		}
	}
	if verb == "discard" {
		if len(paths) == 0 {
			fmt.Fprintf(stderr, "%s: git discard needs --path\n", CLIName)
			return 2
		}
		if !yes {
			fmt.Fprintf(stderr, "%s: git discard needs --yes\n", CLIName)
			return 2
		}
	}
	commitMessage := ""
	if shortMsgFlag != nil {
		commitMessage = strings.TrimSpace(*shortMsgFlag)
	}
	if commitMessage == "" && longMsgFlag != nil {
		commitMessage = strings.TrimSpace(*longMsgFlag)
	}
	jsonOut := jsonFlag != nil && *jsonFlag

	ctx := context.Background()
	srv, err := dialServer(ctx, *addr)
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	defer srv.close()

	place := gitPlace{workspace: *workspace, project: *project, conversation: *conversation}
	q, err := place.query()
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	root := ""
	if rootFlag != nil {
		root, err = gitRoot(ctx, srv, q, place, *rootFlag)
		if err != nil {
			if errors.Is(err, errGitAmbiguous) {
				printErr(stderr, err)
				return 2
			}
			printErr(stderr, err)
			return 1
		}
	}

	switch verb {
	case "repos":
		return gitRepos(ctx, srv, q, stdout, jsonOut, stderr)
	case "status":
		return gitStatusRead(ctx, srv, q, root, stdout, jsonOut, stderr)
	case "diff":
		return gitDiff(ctx, srv, q, root, *diffPathFlag, staged, stdout, jsonOut, stderr)
	case "stage", "unstage":
		return gitPathsOp(ctx, srv, q, root, verb, paths, all, stdout, stderr)
	case "discard":
		return gitDiscard(ctx, srv, q, root, paths, untracked, stdout, stderr)
	case "commit":
		return gitCommit(ctx, srv, q, root, commitMessage, stdout, jsonOut, stderr)
	case "pull", "push":
		return gitTransfer(ctx, srv, q, root, verb, stdout, stderr)
	case "message":
		return gitMessage(ctx, srv, q, root, stdout, jsonOut, stderr)
	}
	return 2
}

// gitPlace is the three ways to name where the owner is composing; the
// server resolves precedence (conversation, then project, then workspace).
type gitPlace struct {
	workspace, project, conversation string
}

// query renders the place as the routes' query parameters; an empty place
// means the current directory as the workspace.
func (p gitPlace) query() (url.Values, error) {
	v := url.Values{}
	if p.workspace != "" {
		v.Set("workspace", p.workspace)
	}
	if p.project != "" {
		v.Set("projectId", p.project)
	}
	if p.conversation != "" {
		v.Set("conversationId", p.conversation)
	}
	if len(v) == 0 {
		cwd, err := os.Getwd()
		if err != nil {
			return nil, err
		}
		v.Set("workspace", cwd)
	}
	return v, nil
}

// workspaceOnly reports whether the place can only ever name one folder:
// a bare --workspace resolves to exactly that cleaned path.
func (p gitPlace) workspaceOnly() bool {
	return p.workspace != "" && p.project == "" && p.conversation == ""
}

// gitRoot resolves which of the place's folders root names. An explicit
// --root wins; a workspace-only place's folder is its own root; any other
// place asks the server for its folders and takes the only one there is.
func gitRoot(ctx context.Context, srv *serverClient, q url.Values, p gitPlace, explicit string) (string, error) {
	if explicit != "" {
		return explicit, nil
	}
	if p.workspaceOnly() {
		return filepath.Clean(p.workspace), nil
	}
	var raw []byte
	if err := srv.call(ctx, http.MethodGet, "/api/git", q, nil, &raw); err != nil {
		return "", err
	}
	var env struct {
		Roots []gitRepoWire `json:"roots"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return "", err
	}
	switch len(env.Roots) {
	case 0:
		return "", errors.New("the place has no folders")
	case 1:
		return env.Roots[0].Path, nil
	}
	var b strings.Builder
	for _, r := range env.Roots {
		fmt.Fprintf(&b, "\n  %s", r.Path)
	}
	return "", fmt.Errorf("%w:%s", errGitAmbiguous, b.String())
}

// callJSON sends one request and answers the raw body, so --json can print
// the server's answer byte for byte.
func callJSON(ctx context.Context, srv *serverClient, method, path string, q url.Values, body any, out *([]byte)) error {
	var raw []byte
	var payload []byte
	var err error
	if body != nil {
		payload, err = json.Marshal(body)
		if err != nil {
			return err
		}
	}
	if err := srv.call(ctx, method, path, q, payload, &raw); err != nil {
		return err
	}
	*out = raw
	return nil
}

func gitRepos(ctx context.Context, srv *serverClient, q url.Values, stdout io.Writer, jsonOut bool, stderr io.Writer) int {
	var raw []byte
	if err := callJSON(ctx, srv, http.MethodGet, "/api/git", q, nil, &raw); err != nil {
		printErr(stderr, err)
		return 1
	}
	if jsonOut {
		// The whole answer object, as the server sent it — roots and the
		// truncated flag together.
		printJSON(stdout, raw, false)
		return 0
	}
	var env struct {
		Roots     []gitRepoWire `json:"roots"`
		Truncated bool          `json:"truncated"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		printErr(stderr, err)
		return 1
	}
	tw := tabwriter.NewWriter(stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "PATH\tREPO\tNOTE")
	for _, r := range env.Roots {
		repo, note := "—", ""
		if r.Available {
			repo = r.RepoRoot
		} else {
			note = r.Reason
			if r.Detail != "" {
				note += ": " + r.Detail
			}
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\n", r.Path, repo, note)
	}
	_ = tw.Flush()
	if env.Truncated {
		fmt.Fprintln(stderr, "note: the scan stopped at its time budget — some repositories may be missing")
	}
	return 0
}

func gitStatusRead(ctx context.Context, srv *serverClient, q url.Values, root string, stdout io.Writer, jsonOut bool, stderr io.Writer) int {
	qq := cloneQuery(q)
	qq.Set("root", root)
	var raw []byte
	if err := callJSON(ctx, srv, http.MethodGet, "/api/git/status", qq, nil, &raw); err != nil {
		printErr(stderr, err)
		return 1
	}
	if jsonOut {
		printJSON(stdout, raw, false)
		return 0
	}
	var view gitStatusWire
	if err := json.Unmarshal(raw, &view); err != nil {
		printErr(stderr, err)
		return 1
	}
	printGitStatus(stdout, view)
	return 0
}

func gitDiff(ctx context.Context, srv *serverClient, q url.Values, root, path string, staged bool, stdout io.Writer, jsonOut bool, stderr io.Writer) int {
	qq := cloneQuery(q)
	qq.Set("root", root)
	if path != "" {
		qq.Set("path", path)
	}
	if staged {
		qq.Set("staged", "1")
	}
	var raw []byte
	if err := callJSON(ctx, srv, http.MethodGet, "/api/git/diff", qq, nil, &raw); err != nil {
		printErr(stderr, err)
		return 1
	}
	if jsonOut {
		printJSON(stdout, raw, false)
		return 0
	}
	var view gitDiffWire
	if err := json.Unmarshal(raw, &view); err != nil {
		printErr(stderr, err)
		return 1
	}
	printGitDiff(stdout, view)
	return 0
}

func gitPathsOp(ctx context.Context, srv *serverClient, q url.Values, root, verb string, paths []string, all bool, stdout, stderr io.Writer) int {
	body := gitPathsBody{Root: root, Paths: paths, All: all}
	var raw []byte
	if err := callJSON(ctx, srv, http.MethodPost, "/api/git/"+verb, q, body, &raw); err != nil {
		printErr(stderr, err)
		return 1
	}
	var view gitStatusWire
	if err := json.Unmarshal(raw, &view); err != nil {
		printErr(stderr, err)
		return 1
	}
	printGitStatus(stdout, view)
	return 0
}

func gitDiscard(ctx context.Context, srv *serverClient, q url.Values, root string, paths []string, untracked bool, stdout, stderr io.Writer) int {
	body := gitDiscardBody{Root: root, Paths: paths, Untracked: untracked}
	var raw []byte
	if err := callJSON(ctx, srv, http.MethodPost, "/api/git/discard", q, body, &raw); err != nil {
		printErr(stderr, err)
		return 1
	}
	var view gitStatusWire
	if err := json.Unmarshal(raw, &view); err != nil {
		printErr(stderr, err)
		return 1
	}
	printGitStatus(stdout, view)
	return 0
}

func gitCommit(ctx context.Context, srv *serverClient, q url.Values, root, message string, stdout io.Writer, jsonOut bool, stderr io.Writer) int {
	if message == "" {
		var raw []byte
		if err := callJSON(ctx, srv, http.MethodPost, "/api/git/message", q, gitRootBody{Root: root}, &raw); err != nil {
			printErr(stderr, err)
			return 1
		}
		var env struct {
			Message string `json:"message"`
		}
		if err := json.Unmarshal(raw, &env); err != nil {
			printErr(stderr, err)
			return 1
		}
		message = env.Message
		fmt.Fprintln(stdout, message)
	}
	var raw []byte
	if err := callJSON(ctx, srv, http.MethodPost, "/api/git/commit", q, gitCommitBody{Root: root, Message: message}, &raw); err != nil {
		printErr(stderr, err)
		return 1
	}
	if jsonOut {
		printJSON(stdout, raw, false)
		return 0
	}
	var view gitCommitWire
	if err := json.Unmarshal(raw, &view); err != nil {
		printErr(stderr, err)
		return 1
	}
	fmt.Fprintf(stdout, "commit %s %s\n", view.Hash, view.Subject)
	printGitStatus(stdout, view.Status)
	return 0
}

func gitTransfer(ctx context.Context, srv *serverClient, q url.Values, root, verb string, stdout, stderr io.Writer) int {
	var raw []byte
	if err := callJSON(ctx, srv, http.MethodPost, "/api/git/"+verb, q, gitRootBody{Root: root}, &raw); err != nil {
		printErr(stderr, err)
		return 1
	}
	var view gitOpWire
	if err := json.Unmarshal(raw, &view); err != nil {
		printErr(stderr, err)
		return 1
	}
	upstream := view.Status.Upstream
	if upstream == "" {
		upstream = "no upstream"
	}
	branch := view.Status.Branch
	if view.Status.Detached {
		branch = "(detached)"
	}
	fmt.Fprintf(stdout, "%s: branch %s   upstream %s\n", verb, branch, upstream)
	if out := strings.TrimSpace(view.Output); out != "" {
		fmt.Fprintln(stdout, out)
	}
	printGitStatus(stdout, view.Status)
	return 0
}

func gitMessage(ctx context.Context, srv *serverClient, q url.Values, root string, stdout io.Writer, jsonOut bool, stderr io.Writer) int {
	var raw []byte
	if err := callJSON(ctx, srv, http.MethodPost, "/api/git/message", q, gitRootBody{Root: root}, &raw); err != nil {
		printErr(stderr, err)
		return 1
	}
	if jsonOut {
		printJSON(stdout, raw, false)
		return 0
	}
	var env struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		printErr(stderr, err)
		return 1
	}
	fmt.Fprintln(stdout, env.Message)
	return 0
}

// cloneQuery copies the place parameters so a verb can add its own without
// mutating the shared set.
func cloneQuery(q url.Values) url.Values {
	out := url.Values{}
	for k, vs := range q {
		out[k] = append([]string(nil), vs...)
	}
	return out
}

// printGitStatus renders one StatusView: where it read, the branch line,
// the change counts, then one row per path in git's XY spelling.
func printGitStatus(w io.Writer, v gitStatusWire) {
	branch := v.Branch
	if v.Detached {
		branch = "(detached)"
	}
	fmt.Fprintf(w, "root: %s   repo: %s\n", v.Root, v.RepoRoot)
	upstream := v.Upstream
	if upstream == "" {
		upstream = "none"
	}
	fmt.Fprintf(w, "branch: %s   upstream: %s   ahead: %d   behind: %d\n", branch, upstream, v.Ahead, v.Behind)
	staged, changed, untracked, conflicts := 0, 0, 0, 0
	for _, c := range v.Changes {
		if c.Index != "" {
			staged++
		}
		if c.Worktree != "" {
			changed++
		}
		if c.Untracked {
			untracked++
		}
		if c.Conflict {
			conflicts++
		}
	}
	counts := fmt.Sprintf("staged: %d   changed: %d   untracked: %d", staged, changed, untracked)
	if conflicts > 0 {
		counts += fmt.Sprintf("   conflicts: %d", conflicts)
	}
	if v.Truncated {
		counts += "   (list truncated)"
	}
	fmt.Fprintln(w, counts)
	tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
	for _, c := range v.Changes {
		xy := "??"
		if !c.Untracked {
			x, y := c.Index, c.Worktree
			if x == "" {
				x = " "
			}
			if y == "" {
				y = " "
			}
			xy = x + y
		}
		note := ""
		if c.Conflict {
			note = "conflict"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\n", xy, c.Path, note)
	}
	_ = tw.Flush()
}

// printGitDiff renders the two sides the handler answered: each is a whole
// file content at its revision, not a unified diff.
func printGitDiff(w io.Writer, v gitDiffWire) {
	staged := "work tree"
	if v.Staged {
		staged = "index"
	}
	fmt.Fprintf(w, "path: %s   staged: %s\n", v.Path, staged)
	printGitSide(w, "before", v.Before)
	printGitSide(w, "after", v.After)
}

func printGitSide(w io.Writer, name string, s gitSideWire) {
	note := ""
	switch {
	case s.Missing:
		note = " (missing)"
	case s.Binary:
		note = " (binary)"
	case s.MediaType != "":
		note = " (" + s.MediaType + ")"
	}
	if s.Truncated {
		note += " (truncated)"
	}
	fmt.Fprintf(w, "--- %s%s\n", name, note)
	if s.Text == "" && !s.Missing && !s.Binary {
		fmt.Fprintln(w, "(empty)")
		return
	}
	fmt.Fprint(w, s.Text)
	if !strings.HasSuffix(s.Text, "\n") {
		fmt.Fprintln(w)
	}
}
