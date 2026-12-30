package reposkill

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"sort"
	"sync"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

const (
	// remoteCacheTTL bounds how long one machine's workspace scan answers:
	// the head renders every step, so a listing must not cost a round trip
	// per step.
	remoteCacheTTL = 30 * time.Second
	// remoteScanTimeout bounds one remote scan.
	remoteScanTimeout = 5 * time.Second
	// remoteCacheMax bounds the per-workspace cache.
	remoteCacheMax = 64
)

// Remote is a Skills catalog that overlays one other machine's workspace
// skills on a base catalog: the base answers every root on this machine —
// builtin, plugin, learned, global — and the workspace argument, a path on
// that machine, contributes the direct children of its .agents/skills,
// read through the Workspace port. A workspace skill overrides a base
// skill of the same declared name, the same precedence the local scan
// gives the workspace root.
type Remote struct {
	Base      drepo.Skills
	Workspace drepo.Workspace

	mu      sync.Mutex
	cache   map[string]*remoteEntry
	flights map[string]*remoteCall
	now     func() time.Time
}

var _ drepo.Skills = (*Remote)(nil)

// NewRemote returns the overlay for one machine's workspace port.
func NewRemote(base drepo.Skills, workspace drepo.Workspace) *Remote {
	return &Remote{Base: base, Workspace: workspace}
}

// remoteGood is one successful scan: the workspace's skills and the
// per-file diagnostics the scan earned.
type remoteGood struct {
	skills []remoteSkill
	diags  []string
}

// remoteSkill is one workspace skill plus the folder it was found in, so
// Read can fetch its SKILL.md live without scanning again.
type remoteSkill struct {
	folder string
	skill  drepo.Skill
}

// remoteEntry is the cache slot for one workspace path: the last attempt's
// error and the last good scan, which an error serves stale.
type remoteEntry struct {
	at   time.Time
	good *remoteGood
	err  error
	dir  string // the skills folder's display path, "" until a scan learns it
}

// remoteCall shares one in-flight scan between concurrent callers.
type remoteCall struct {
	done chan struct{}
	scan *remoteEntry
}

func (r *Remote) clock() time.Time {
	if r.now != nil {
		return r.now()
	}
	return time.Now()
}

// List answers the base catalog plus the machine's workspace skills. A
// machine that cannot be reached serves the last known remote part — or
// the base catalog alone when nothing is known — with a diagnostic, and
// never fails the listing for it.
func (r *Remote) List(ctx context.Context, workspace string) (drepo.SkillCatalog, error) {
	catalog := drepo.SkillCatalog{Skills: []drepo.Skill{}}
	if r.Base != nil {
		var err error
		catalog, err = r.Base.List(ctx, "")
		if err != nil {
			return catalog, err
		}
	}
	scan, _, err := r.scanRemote(ctx, workspace, false)
	if err != nil {
		return catalog, err
	}
	byName := make(map[string]drepo.Skill, len(catalog.Skills)+scan.goodSkills())
	for _, skill := range catalog.Skills {
		byName[skill.Name] = skill
	}
	var diags []string
	if scan.err != nil {
		diags = append(diags, fmt.Sprintf("%s: %v", scan.dir, scan.err))
	}
	if scan.good != nil {
		diags = append(diags, scan.good.diags...)
		for _, rs := range scan.good.skills {
			byName[rs.skill.Name] = rs.skill
		}
	}
	catalog.Diagnostics = append(catalog.Diagnostics, diags...)
	// A fresh slice: the base's returned array is not ours to overwrite.
	merged := make([]drepo.Skill, 0, len(byName))
	for _, skill := range byName {
		merged = append(merged, skill)
	}
	sort.Slice(merged, func(i, j int) bool { return merged[i].Name < merged[j].Name })
	catalog.Skills = merged
	return catalog, nil
}

func (e *remoteEntry) goodSkills() int {
	if e.good == nil {
		return 0
	}
	return len(e.good.skills)
}

// Read answers a workspace skill's SKILL.md live from that machine;
// every other name goes to the base catalog. A name the cached scan does
// not know gets one fresh scan first — a skill an agent just saved must
// not answer "unknown", or read a base skill of the same name, for the
// cache's whole TTL.
func (r *Remote) Read(ctx context.Context, workspace, name string) (drepo.Skill, string, error) {
	scan, cached, err := r.scanRemote(ctx, workspace, false)
	if err != nil {
		return drepo.Skill{}, "", err
	}
	if scan.good != nil {
		for _, rs := range scan.good.skills {
			if rs.skill.Name == name {
				return r.readLive(ctx, workspace, rs)
			}
		}
	}
	if cached {
		if scan, _, err = r.scanRemote(ctx, workspace, true); err == nil && scan.good != nil {
			for _, rs := range scan.good.skills {
				if rs.skill.Name == name {
					return r.readLive(ctx, workspace, rs)
				}
			}
		}
	}
	if r.Base == nil {
		return drepo.Skill{}, "", fmt.Errorf("unknown skill %q", name)
	}
	return r.Base.Read(ctx, "", name)
}

// scanRemote answers the workspace's cached scan, running one when the
// slot is stale — or always when force is set. cached reports whether the
// answer came from the TTL slot untouched. Concurrent callers share the
// flight; the scan itself runs detached from any one caller's
// cancellation so a caller leaving early cannot poison the cache with its
// own cancel.
func (r *Remote) scanRemote(ctx context.Context, workspace string, force bool) (*remoteEntry, bool, error) {
	if workspace == "" || r.Workspace == nil {
		return &remoteEntry{at: r.clock(), good: &remoteGood{}, dir: r.displayDir(workspace)}, false, nil
	}
	r.mu.Lock()
	if !force {
		if e := r.cache[workspace]; e != nil && r.clock().Sub(e.at) < remoteCacheTTL {
			r.mu.Unlock()
			return e, true, nil
		}
	}
	if c := r.flights[workspace]; c != nil {
		r.mu.Unlock()
		select {
		case <-c.done:
			return c.scan, false, nil
		case <-ctx.Done():
			return nil, false, ctx.Err()
		}
	}
	c := &remoteCall{done: make(chan struct{})}
	if r.flights == nil {
		r.flights = map[string]*remoteCall{}
	}
	r.flights[workspace] = c
	var prev *remoteGood
	if e := r.cache[workspace]; e != nil {
		prev = e.good
	}
	r.mu.Unlock()
	scan := r.doScan(workspace, prev)

	r.mu.Lock()
	if r.cache == nil {
		r.cache = map[string]*remoteEntry{}
	}
	if len(r.cache) >= remoteCacheMax {
		var oldest string
		var oldestAt time.Time
		for key, e := range r.cache {
			if oldest == "" || e.at.Before(oldestAt) {
				oldest, oldestAt = key, e.at
			}
		}
		delete(r.cache, oldest)
	}
	r.cache[workspace] = scan
	delete(r.flights, workspace)
	c.scan = scan
	close(c.done)
	r.mu.Unlock()
	return scan, false, nil
}

// doScan reads <workspace>/.agents/skills through the Workspace port. A
// missing folder is simply no skills; anything else that stops the scan
// keeps the previous good part and reports the error.
func (r *Remote) doScan(workspace string, prev *remoteGood) *remoteEntry {
	scan := &remoteEntry{at: r.clock(), good: prev, dir: r.displayDir(workspace)}
	sctx, cancel := context.WithTimeout(context.Background(), remoteScanTimeout)
	defer cancel()
	s, err := r.Workspace.Open(sctx, workspace)
	if err != nil {
		scan.err = err
		return scan
	}
	defer s.Close()
	entries, err := fs.ReadDir(s.FS(), path.Join(".agents", "skills"))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			scan.good = &remoteGood{}
			return scan
		}
		scan.err = err
		return scan
	}
	paths := r.Workspace.Paths()
	skillsDir := paths.Join(workspace, ".agents", "skills")
	scan.dir = skillsDir
	var skills []remoteSkill
	var diags []string
	seen := map[string]bool{}
	for _, entry := range entries {
		if !entry.IsDir() && entry.Type()&fs.ModeSymlink == 0 {
			continue
		}
		skillPath := paths.Join(skillsDir, entry.Name(), "SKILL.md")
		rel := path.Join(".agents", "skills", entry.Name(), "SKILL.md")
		raw, err := readRemoteFile(s, rel)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			diags = append(diags, fmt.Sprintf("%s: %v", skillPath, err))
			continue
		}
		declared, description, _, fm, perr := parseSkillFile(raw)
		if perr != nil {
			diags = append(diags, fmt.Sprintf("%s: %v", skillPath, perr))
			continue
		}
		name := declared
		if seen[name] {
			diags = append(diags, fmt.Sprintf("%s: duplicate skill name %q in %s", skillPath, name, skillsDir))
			continue
		}
		seen[name] = true
		skills = append(skills, remoteSkill{folder: entry.Name(), skill: drepo.Skill{
			Name:        name,
			Description: description,
			Path:        skillPath,
			Source:      string(enum.SkillRootWorkspace),
			Digest:      valueobject.SkillDigest(string(raw)),
			Frontmatter: skillFrontmatterFields(fm),
		}})
	}
	scan.good = &remoteGood{skills: skills, diags: diags}
	return scan
}

// readLive fetches one workspace skill's SKILL.md from the machine now,
// fresh — the cached scan says where it lives, never what it says.
func (r *Remote) readLive(ctx context.Context, workspace string, rs remoteSkill) (drepo.Skill, string, error) {
	sctx, cancel := context.WithTimeout(ctx, remoteScanTimeout)
	defer cancel()
	s, err := r.Workspace.Open(sctx, workspace)
	if err != nil {
		return drepo.Skill{}, "", err
	}
	defer s.Close()
	rel := path.Join(".agents", "skills", rs.folder, "SKILL.md")
	raw, err := readRemoteFile(s, rel)
	if errors.Is(err, fs.ErrNotExist) {
		// The skill left the machine since the scan: whatever the base
		// catalog answers under the name is the effective skill now.
		if r.Base == nil {
			return drepo.Skill{}, "", fmt.Errorf("unknown skill %q", rs.skill.Name)
		}
		return r.Base.Read(ctx, "", rs.skill.Name)
	}
	if err != nil {
		return drepo.Skill{}, "", err
	}
	declared, description, _, fm, perr := parseSkillFile(raw)
	if perr != nil {
		return drepo.Skill{}, "", perr
	}
	skill := rs.skill
	skill.Name = declared
	skill.Description = description
	skill.Digest = valueobject.SkillDigest(string(raw))
	skill.Frontmatter = skillFrontmatterFields(fm)
	return skill, string(raw), nil
}

// readRemoteFile reads one file through the session under the same cap
// the local scan applies; OpenRegular already refuses non-regular files.
func readRemoteFile(s drepo.WorkspaceSession, name string) ([]byte, error) {
	f, info, err := s.OpenRegular(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if info.Size() > skillFileCap {
		return nil, fmt.Errorf("file exceeds %d bytes", skillFileCap)
	}
	raw, err := io.ReadAll(io.LimitReader(f, skillFileCap+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > skillFileCap {
		return nil, fmt.Errorf("file exceeds %d bytes", skillFileCap)
	}
	return raw, nil
}

// displayDir is the skills folder's path for diagnostics when no scan has
// learned the machine's dialect yet.
func (r *Remote) displayDir(workspace string) string {
	if workspace == "" || r.Workspace == nil {
		return ""
	}
	return r.Workspace.Paths().Join(workspace, ".agents", "skills")
}
