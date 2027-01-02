package git

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

const (
	// discoverDepth bounds how many folders below root a scan descends.
	discoverDepth = 8
	// discoverDirs bounds the folders one scan enters.
	discoverDirs = 20000
	// discoverRepos bounds the repositories one scan reports.
	discoverRepos = 200
)

// discoverBudget bounds one scan's wall clock: a root the walk cannot
// finish in time answers what it found and reports Truncated.
var discoverBudget = time.Second

type scanFolder struct {
	path, repo, rel string
	depth           int
}

// Discover walks root breadth-first. A folder with its own .git is a
// repository; the ignore rules of the repository that holds a folder decide
// which of its children are entered, so an ignored tree contributes nothing.
// Symlinks are not followed and .git is never entered. The walk is bounded
// in depth, folders, repositories, and wall-clock time; a scan that runs out
// of time answers what it found and reports Truncated.
func (l Local) Discover(ctx context.Context, root string) (dservice.GitDiscovery, error) {
	walkCtx, cancel := context.WithTimeout(ctx, discoverBudget)
	defer cancel()
	if l.elsewhere != nil {
		repos, cut, err := l.elsewhere.Repositories(ctx, root, discoverRepos)
		return dservice.GitDiscovery{Repos: repos, Truncated: cut}, err
	}
	base, err := filepath.EvalSymlinks(root)
	if err != nil {
		return dservice.GitDiscovery{}, &dservice.GitUnavailable{Reason: dservice.GitMissingDir, Detail: err.Error()}
	}
	start := scanFolder{path: base}
	if repo, err := l.Locate(walkCtx, base); err == nil {
		start.repo = canonical(repo.Root)
		start.rel, _ = filepath.Rel(start.repo, base)
		start.rel = filepath.ToSlash(start.rel)
		if start.rel == "." {
			start.rel = ""
		}
	}
	var out dservice.GitDiscovery
	ignored := map[string]map[string]bool{}
	queue, visited := []scanFolder{start}, 1
	for len(queue) > 0 {
		if walkCtx.Err() != nil {
			if ctx.Err() != nil {
				return out, ctx.Err()
			}
			out.Truncated = true
			return out, nil
		}
		f := queue[0]
		queue = queue[1:]
		if _, err := os.Lstat(filepath.Join(f.path, ".git")); err == nil {
			if len(out.Repos) == discoverRepos {
				break
			}
			out.Repos = append(out.Repos, f.path)
			f.repo, f.rel = f.path, ""
		}
		entries, _ := os.ReadDir(f.path)
		skip, err := l.pruned(walkCtx, f.repo, ignored)
		if walkCtx.Err() != nil {
			if ctx.Err() != nil {
				return out, ctx.Err()
			}
			out.Truncated = true
			return out, nil
		}
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() || e.Name() == ".git" || dservice.DiscoverySkipDir(e.Name()) {
				continue
			}
			rel := e.Name()
			if f.rel != "" {
				rel = f.rel + "/" + e.Name()
			}
			if skip[rel+"/"] {
				continue
			}
			if f.depth+1 > discoverDepth || visited == discoverDirs {
				continue
			}
			visited++
			queue = append(queue, scanFolder{path: filepath.Join(f.path, e.Name()), repo: f.repo, rel: rel, depth: f.depth + 1})
		}
	}
	return out, nil
}

// pruned lists the folders repo ignores, as repo-relative paths ending in
// "/". git decides them, so every ignore file and exclude rule applies. An
// empty repo has no rules to apply.
func (l Local) pruned(ctx context.Context, repo string, cache map[string]map[string]bool) (map[string]bool, error) {
	if repo == "" {
		return nil, nil
	}
	if set, ok := cache[repo]; ok {
		return set, nil
	}
	data, cut, err := l.read(ctx, repo, statusLimit, "ls-files", "--others", "--ignored", "--exclude-standard", "--directory", "-z")
	if err != nil {
		return nil, err
	}
	if cut {
		return nil, &dservice.GitUnavailable{Reason: dservice.GitFailed, Detail: "too many ignored paths to prune " + repo}
	}
	set := map[string]bool{}
	for entry := range strings.SplitSeq(string(data), "\x00") {
		if strings.HasSuffix(entry, "/") {
			set[entry] = true
		}
	}
	cache[repo] = set
	return set, nil
}

func canonical(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}
