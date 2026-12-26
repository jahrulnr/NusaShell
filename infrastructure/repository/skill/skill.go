// Package reposkill discovers filesystem skills and installs shipped assets.
package reposkill

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"syscall"

	"github.com/goccy/go-yaml"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// skillFileCap bounds one SKILL.md — a skill is prompt prose, so a file
// past a megabyte is misconfigured, not documentation.
const skillFileCap = 1 << 20

// readSkillDir lists one skill root. Tests replace it to count how many
// times each root is read; production leaves it as os.ReadDir.
var readSkillDir = os.ReadDir

// parseSkillFile parses one SKILL.md during discovery. Tests replace it to
// count parses; production leaves it as frontmatterFile.
var parseSkillFile = frontmatterFile

// digestSkillManifest is the learned root's identity digest during
// discovery. Tests replace it to count digests; production leaves it as
// valueobject.SkillManifestDigest.
var digestSkillManifest = valueobject.SkillManifestDigest

// readSkillManifest reads a learned skill's manifest during discovery.
// Tests replace it to count reads; production leaves it as readManifestFiles.
var readSkillManifest = readManifestFiles

// readSkillFile reads one SKILL.md through a non-blocking open: a FIFO or
// device parked at the path cannot stall discovery the way os.ReadFile
// would, and the regular-file check plus size cap keep a stray special or
// giant file out of memory.
func readSkillFile(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("not a regular file")
	}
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

type Local struct {
	home, nusashell, builtin string
	plugins                  func(context.Context) ([]drepo.PluginSkillDir, error)

	scanMu    sync.Mutex
	scanCache map[string]map[string]skillScanEntry
	onChange  func(id string, deleted bool)
}

// NewLocal discovers skills across the roots in precedence order: builtin,
// nusashell — the learned skills, empty while the feature is unwired — global,
// workspace. It also implements the writer port for the nusashell root: the
// same type reads and writes the format so the two cannot drift apart.
func NewLocal(home, nusashell, builtin string, plugins func(context.Context) ([]drepo.PluginSkillDir, error)) *Local {
	return &Local{home: home, nusashell: nusashell, builtin: builtin, plugins: plugins}
}

// OnChange registers the write notice; a nil fn leaves writes silent.
func (s *Local) OnChange(fn func(string, bool)) { s.onChange = fn }

func (s *Local) changed(id string, deleted bool) {
	if s.onChange != nil {
		s.onChange(id, deleted)
	}
}

func (s *Local) List(ctx context.Context, workspace string) (drepo.SkillCatalog, error) {
	catalog, _, err := s.ListAcross(ctx, workspace, nil)
	return catalog, err
}

// ListAcross reads builtin, nusashell, and global once, then focus, then
// each other workspace folder once. Stacking List per workspace would read
// the fixed roots again for every folder.
func (s *Local) ListAcross(ctx context.Context, focus string, others []string) (drepo.SkillCatalog, map[string]string, error) {
	catalog := drepo.SkillCatalog{Skills: []drepo.Skill{}}
	byName := map[string]drepo.Skill{}
	taken := map[string]string{}
	// Later roots replace earlier entries by declared name. The sources are
	// the enum values themselves: decide compares catalog rows against
	// enum.SkillRoot, and a literal drifting from it would fail closed
	// forever with no compile-time signal.
	applyFound := func(found []drepo.Skill, diags []string, source string, intoCatalog bool) {
		catalog.Diagnostics = append(catalog.Diagnostics, diags...)
		for _, skill := range found {
			if intoCatalog {
				byName[skill.Name] = skill
			}
			// taken prefers a holder outside nusashell. The loop writes only
			// nusashell, so a name another root holds is a collision whatever
			// nusashell holds under it; the catalog's own precedence (a learned
			// skill over a builtin one) must not hide that holder from taken.
			cur, held := taken[skill.Name]
			switch {
			case !held:
				taken[skill.Name] = source
			case source == string(enum.SkillRootNusashell):
				// a learned file never displaces a holder outside nusashell
			case cur == string(enum.SkillRootNusashell):
				taken[skill.Name] = source
			case intoCatalog:
				// later fixed roots replace earlier ones, as byName does
				taken[skill.Name] = source
			}
		}
	}
	apply := func(path, source string, intoCatalog bool) error {
		found, diags, err := s.scanSkillRoot(ctx, path, source)
		applyFound(found, diags, source, intoCatalog)
		return err
	}
	roots := []struct{ path, source string }{{s.builtin, string(enum.SkillRootBuiltin)}}
	if s.nusashell != "" {
		roots = append(roots, struct{ path, source string }{s.nusashell, string(enum.SkillRootNusashell)})
	}
	if s.home != "" {
		roots = append(roots, struct{ path, source string }{filepath.Join(s.home, ".agents", "skills"), string(enum.SkillRootGlobal)})
	}
	for _, root := range roots[:1] {
		if err := apply(root.path, root.source, true); err != nil {
			return catalog, nil, err
		}
	}
	if s.plugins != nil {
		pluginRoots, err := s.plugins(ctx)
		if err != nil {
			catalog.Diagnostics = append(catalog.Diagnostics, fmt.Sprintf("plugin skills: %v", err))
		} else {
			for _, root := range pluginRoots {
				found, diags, scanErr := s.scanPluginSkillRoot(ctx, root)
				applyFound(found, diags, string(enum.SkillRootPlugin), true)
				if scanErr != nil {
					return catalog, nil, scanErr
				}
			}
		}
	}
	for _, root := range roots[1:] {
		if err := apply(root.path, root.source, true); err != nil {
			return catalog, nil, err
		}
	}
	focus = cleanWorkspace(focus)
	if focus != "" {
		if err := apply(filepath.Join(focus, ".agents", "skills"), string(enum.SkillRootWorkspace), true); err != nil {
			return catalog, nil, err
		}
	}
	seen := map[string]bool{}
	if focus != "" {
		seen[focus] = true
	}
	rest := make([]string, 0, len(others))
	for _, other := range others {
		other = cleanWorkspace(other)
		if other == "" || seen[other] {
			continue
		}
		seen[other] = true
		rest = append(rest, other)
	}
	sort.Strings(rest)
	for _, other := range rest {
		if err := apply(filepath.Join(other, ".agents", "skills"), string(enum.SkillRootWorkspace), false); err != nil {
			return catalog, nil, err
		}
	}
	for _, skill := range byName {
		catalog.Skills = append(catalog.Skills, skill)
	}
	sort.Slice(catalog.Skills, func(i, j int) bool { return catalog.Skills[i].Name < catalog.Skills[j].Name })
	if err := ctx.Err(); err != nil {
		return catalog, nil, err
	}
	return catalog, taken, nil
}

func cleanWorkspace(dir string) string {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return ""
	}
	return filepath.Clean(dir)
}

// skillScanEntry is one skill's reusable scan result, keyed by SKILL.md path
// inside a root's cache table. Nothing but the bytes read validates it: raw
// is the SKILL.md the parse and digest were computed over, and manifest —
// the learned root only — is the supporting-file map the digest covers.
// Every other root leaves manifest nil.
type skillScanEntry struct {
	raw         []byte
	name        string
	description string
	fields      []drepo.SkillField
	digest      string
	manifest    map[string]string
}

// skillScanSnapshot returns the table the root's last scan left. Stored
// tables are never mutated — a scan builds a fresh one and commits it whole
// — so the snapshot needs no lock past the lookup.
func (s *Local) skillScanSnapshot(abs string) map[string]skillScanEntry {
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	return s.scanCache[abs]
}

// skillScanCommit replaces the root's table with the entries this scan saw,
// so a deleted skill's entry cannot outlive it.
func (s *Local) skillScanCommit(abs string, entries map[string]skillScanEntry) {
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	if s.scanCache == nil {
		s.scanCache = map[string]map[string]skillScanEntry{}
	}
	s.scanCache[abs] = entries
}

// scanSkillRoot reads one root directory. An empty path is not a root. A
// missing directory is an empty root. A context cancellation returns the
// skills already accepted so the caller can hand back a partial catalog
// with the error, which is what List did before the read was shared.
func (s *Local) scanSkillRoot(ctx context.Context, path, source string) ([]drepo.Skill, []string, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if path == "" {
		return nil, nil, nil
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, nil, err
	}
	dirs, err := readSkillDir(abs)
	if os.IsNotExist(err) {
		s.skillScanCommit(abs, nil)
		return nil, nil, nil
	}
	if err != nil {
		return nil, []string{fmt.Sprintf("%s: %v", abs, err)}, nil
	}
	var rels []string
	for _, dir := range dirs {
		if !dir.IsDir() && dir.Type()&os.ModeSymlink == 0 {
			continue
		}
		rels = append(rels, dir.Name())
	}
	return s.scanSkillEntries(ctx, abs, rels, source, "", valueobject.PluginVars{})
}

// scanPluginSkillRoot reads one plugin scan root. Ordinary roots contain skill
// subdirectories; a Single root is itself the one skill directory. Skill names
// are namespaced by plugin so a plugin cannot silently replace a built-in or
// owner skill by frontmatter name alone.
func (s *Local) scanPluginSkillRoot(ctx context.Context, root drepo.PluginSkillDir) ([]drepo.Skill, []string, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	abs, err := filepath.Abs(root.Dir)
	if err != nil {
		return nil, nil, err
	}
	rels := []string{"."}
	if !root.Single {
		dirs, err := readSkillDir(abs)
		if os.IsNotExist(err) {
			return nil, nil, nil
		}
		if err != nil {
			return nil, []string{fmt.Sprintf("%s: %v", abs, err)}, nil
		}
		rels = nil
		for _, dir := range dirs {
			if !dir.IsDir() && dir.Type()&os.ModeSymlink == 0 {
				continue
			}
			rels = append(rels, dir.Name())
		}
	}
	skills, diags, err := s.scanSkillEntries(ctx, abs, rels, string(enum.SkillRootPlugin), root.Plugin+":", root.Vars)
	if err != nil {
		return skills, diags, err
	}
	skillNames := map[string]bool{}
	for _, skill := range skills {
		skillNames[skill.Name] = true
	}
	commandSeen := map[string]bool{}
	for _, commandPath := range root.Commands {
		if err := ctx.Err(); err != nil {
			return skills, diags, err
		}
		raw, err := readSkillFile(commandPath)
		if err != nil {
			diags = append(diags, fmt.Sprintf("%s: %v", commandPath, err))
			continue
		}
		name, description, _, err := pluginCommandFile(raw, commandBaseName(commandPath))
		if err != nil {
			diags = append(diags, fmt.Sprintf("%s: %v", commandPath, err))
			continue
		}
		name = root.Plugin + ":" + name
		if skillNames[name] {
			diags = append(diags, fmt.Sprintf("%s: command %q hidden by plugin skill of the same name", commandPath, name))
			continue
		}
		if commandSeen[name] {
			diags = append(diags, fmt.Sprintf("%s: duplicate command name %q", commandPath, name))
			continue
		}
		commandSeen[name] = true
		skills = append(skills, drepo.Skill{Name: name, Description: description, Path: commandPath, Source: string(enum.SkillRootPlugin), Digest: valueobject.SkillDigest(string(raw)), Vars: root.Vars, Command: true})
	}
	return skills, diags, nil
}

func commandBaseName(path string) string {
	base := filepath.Base(path)
	return strings.TrimSuffix(base, filepath.Ext(base))
}

// pluginCommandFile reads a harness command. Unlike SKILL.md, frontmatter is
// optional: Claude commands are often plain Markdown, while Cursor may name
// and describe the command in YAML. The returned body excludes frontmatter.
func pluginCommandFile(raw []byte, fallbackName string) (string, string, string, error) {
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	lines := strings.Split(text, "\n")
	if len(lines) == 0 || lines[0] != "---" {
		return fallbackName, commandDescription(text), text, nil
	}
	for i := 1; i < len(lines); i++ {
		if lines[i] != "---" {
			continue
		}
		var meta struct {
			Name        string `yaml:"name"`
			Description string `yaml:"description"`
		}
		if err := yaml.Unmarshal([]byte(strings.Join(lines[1:i], "\n")), &meta); err != nil {
			return "", "", "", fmt.Errorf("invalid frontmatter: %w", err)
		}
		body := strings.Join(lines[i+1:], "\n")
		body = strings.TrimPrefix(body, "\n")
		name := strings.TrimSpace(meta.Name)
		if name == "" {
			name = fallbackName
		}
		description := strings.TrimSpace(meta.Description)
		if description == "" {
			description = commandDescription(body)
		}
		return name, description, body, nil
	}
	return "", "", "", fmt.Errorf("unclosed YAML frontmatter")
}

func commandDescription(body string) string {
	for line := range strings.SplitSeq(body, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		runes := []rune(line)
		if len(runes) > 200 {
			line = string(runes[:200])
		}
		return line
	}
	return ""
}

func (s *Local) scanSkillEntries(ctx context.Context, abs string, rels []string, source, prefix string, vars valueobject.PluginVars) ([]drepo.Skill, []string, error) {
	var skills []drepo.Skill
	var diags []string
	seen := map[string]bool{}
	learned := source == string(enum.SkillRootNusashell)
	prev := s.skillScanSnapshot(abs)
	next := map[string]skillScanEntry{}
	defer func() { s.skillScanCommit(abs, next) }()
	for _, rel := range rels {
		if err := ctx.Err(); err != nil {
			return skills, diags, err
		}
		skillPath := filepath.Join(abs, rel, "SKILL.md")
		raw, err := readSkillFile(skillPath)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			diags = append(diags, fmt.Sprintf("%s: %v", skillPath, err))
			continue
		}
		// The parse is reused only when the bytes just read are the bytes it
		// was computed over — no path metadata, size, or clock ever vouches
		// for it — and a SKILL.md that fails to parse is never cached. A
		// non-learned scan also refuses an entry the learned root produced:
		// its digest is a manifest digest, not the file digest this root
		// reports. (The learned branch needs no mirror guard — an empty
		// manifest digests to the same file digest, and a non-empty one
		// fails the member comparison and recomputes.)
		entry, hit := prev[skillPath]
		reuse := hit && bytes.Equal(entry.raw, raw) && (learned || entry.manifest == nil)
		var declared, description string
		var fields []drepo.SkillField
		if reuse {
			declared, description = entry.name, entry.description
			fields = slices.Clone(entry.fields)
		} else {
			var fm map[string]any
			var perr error
			declared, description, _, fm, perr = parseSkillFile(raw)
			if perr != nil {
				diags = append(diags, fmt.Sprintf("%s: %v", skillPath, perr))
				continue
			}
			fields = skillFrontmatterFields(fm)
		}
		name := prefix + declared
		if seen[name] {
			diags = append(diags, fmt.Sprintf("%s: duplicate skill name %q in %s", skillPath, name, abs))
			continue
		}
		seen[name] = true
		var digest string
		if learned {
			// The learned root's identity is the whole manifest: SKILL.md plus
			// its supporting files, so a change to one reference moves the
			// digest a patch is read against and a revert verifies. The files
			// are read live on every scan; the digest is reused only when
			// they are the same paths with the same contents the cached digest
			// was computed over. A manifest that cannot be read keeps the file
			// digest and says why — and is not cached.
			files, merr := readSkillManifest(filepath.Dir(skillPath))
			if merr != nil {
				diags = append(diags, fmt.Sprintf("%s: %v", skillPath, merr))
				digest = valueobject.SkillDigest(string(raw))
			} else {
				if reuse && sameManifestFiles(files, entry.manifest) {
					digest = entry.digest
					next[skillPath] = entry
				} else {
					digest = digestSkillManifest(string(raw), manifestSlice(files))
					next[skillPath] = skillScanEntry{raw: raw, name: declared, description: description, fields: slices.Clone(fields), digest: digest, manifest: files}
				}
			}
		} else {
			if reuse {
				digest = entry.digest
				next[skillPath] = entry
			} else {
				digest = valueobject.SkillDigest(string(raw))
				next[skillPath] = skillScanEntry{raw: raw, name: declared, description: description, fields: slices.Clone(fields), digest: digest}
			}
		}
		skills = append(skills, drepo.Skill{Name: name, Description: description, Path: skillPath, Source: source, Digest: digest, Vars: vars, Frontmatter: fields})
	}
	return skills, diags, nil
}

// sameManifestFiles reports whether two manifest reads hold the same paths
// with the same contents — the only comparison the digest reuse trusts.
func sameManifestFiles(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for p, c := range a {
		bc, ok := b[p]
		if !ok || bc != c {
			return false
		}
	}
	return true
}

// splitFrontmatter cuts a SKILL.md's text at its frontmatter block: the YAML
// between the opening and closing "---" lines, and the body after it. One
// blank line after the closing delimiter is layout, not body — it is the
// blank line renderSkill always writes.
func splitFrontmatter(text string) (block, body string, err error) {
	lines := strings.Split(text, "\n")
	if len(lines) == 0 || lines[0] != "---" {
		return "", "", fmt.Errorf("missing YAML frontmatter")
	}
	for i := 1; i < len(lines); i++ {
		if lines[i] != "---" {
			continue
		}
		return strings.Join(lines[1:i], "\n"), strings.TrimPrefix(strings.Join(lines[i+1:], "\n"), "\n"), nil
	}
	return "", "", fmt.Errorf("unclosed YAML frontmatter")
}

// frontmatterFile parses the frontmatter and returns the body byte-for-byte as
// the file carries it, plus the decoded frontmatter document.
//
// The block is decoded twice: once into the name/description struct, whose
// error text callers already report, and once into a map for the declared
// keys and their values — the struct would drop every other key silently,
// which is exactly what the file-frontmatter rule exists to catch.
func frontmatterFile(raw []byte) (name, description, body string, doc map[string]any, err error) {
	block, body, err := splitFrontmatter(strings.ReplaceAll(string(raw), "\r\n", "\n"))
	if err != nil {
		return "", "", "", nil, err
	}
	var meta struct {
		Name        string `yaml:"name"`
		Description string `yaml:"description"`
	}
	if err := yaml.Unmarshal([]byte(block), &meta); err != nil {
		return "", "", "", nil, fmt.Errorf("invalid frontmatter: %w", err)
	}
	name, description = strings.TrimSpace(meta.Name), strings.TrimSpace(meta.Description)
	if name == "" || description == "" {
		return "", "", "", nil, fmt.Errorf("frontmatter requires name and description")
	}
	doc = map[string]any{}
	if err := yaml.Unmarshal([]byte(block), &doc); err != nil {
		return "", "", "", nil, fmt.Errorf("invalid frontmatter: %w", err)
	}
	return name, description, body, doc, nil
}

// discoverSkillNames lists the discoverable skill names directly in one
// root, by the same rule the catalog scan uses — a SKILL.md that reads and
// declares a name and description, first of a duplicate name only — without
// reading supporting files or digesting anything. An empty path is no root
// and a missing directory is an empty one.
func discoverSkillNames(ctx context.Context, path string) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if path == "" {
		return nil, nil
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	dirs, err := readSkillDir(abs)
	if err != nil {
		// An unreadable root is an empty one here: the catalog scan turns the
		// same failure into a diagnostic the reset summary never read.
		return nil, nil
	}
	var names []string
	seen := map[string]bool{}
	for _, dir := range dirs {
		if err := ctx.Err(); err != nil {
			return names, err
		}
		if !dir.IsDir() && dir.Type()&os.ModeSymlink == 0 {
			continue
		}
		raw, err := readSkillFile(filepath.Join(abs, dir.Name(), "SKILL.md"))
		if err != nil {
			continue
		}
		name, _, _, _, err := frontmatterFile(raw)
		if err != nil {
			continue
		}
		if seen[name] {
			continue
		}
		seen[name] = true
		names = append(names, name)
	}
	return names, nil
}

// frontmatterKeys is the declared key list CheckSkillFileFrontmatter reads,
// sorted so the rule's answer does not depend on map order.
func frontmatterKeys(doc map[string]any) []string {
	keys := make([]string, 0, len(doc))
	for k := range doc {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// skillFrontmatterFields is the catalog's extra-keys projection: every
// declared key but name and description, sorted by key, each value rendered
// for display — a scalar as its plain text, null as empty, a nested map or
// list as compact JSON so the page never shows raw YAML structure.
func skillFrontmatterFields(doc map[string]any) []drepo.SkillField {
	var out []drepo.SkillField
	for _, k := range frontmatterKeys(doc) {
		if k == "name" || k == "description" {
			continue
		}
		out = append(out, drepo.SkillField{Key: k, Value: frontmatterValue(doc[k])})
	}
	return out
}

func frontmatterValue(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case map[string]any, []any:
		if raw, err := json.Marshal(t); err == nil {
			return string(raw)
		}
	}
	return fmt.Sprintf("%v", v)
}

func (s *Local) Read(ctx context.Context, workspace, name string) (drepo.Skill, string, error) {
	catalog, err := s.List(ctx, workspace)
	if err != nil {
		return drepo.Skill{}, "", err
	}
	for _, skill := range catalog.Skills {
		if skill.Name != name {
			continue
		}
		if err := ctx.Err(); err != nil {
			return drepo.Skill{}, "", err
		}
		raw, err := readSkillFile(skill.Path)
		if err == nil && skill.Source == string(enum.SkillRootPlugin) {
			if skill.Command {
				_, _, body, parseErr := pluginCommandFile(raw, commandBaseName(skill.Path))
				if parseErr != nil {
					return skill, "", parseErr
				}
				header := "This is the plugin command /" + skill.Name + ". $ARGUMENTS stands for the text the user wrote with it; $1, $2, … for its words in order."
				return skill, header + "\n\n" + skill.Vars.Expand(body), nil
			}
			return skill, expandPluginSkillBody(string(raw), skill.Vars), nil
		}
		return skill, string(raw), err
	}
	return drepo.Skill{}, "", fmt.Errorf("unknown skill %q", name)
}

func expandPluginSkillBody(raw string, vars valueobject.PluginVars) string {
	lines := strings.SplitAfter(raw, "\n")
	if len(lines) == 0 || strings.TrimRight(lines[0], "\r\n") != "---" {
		return vars.Expand(raw)
	}
	for i := 1; i < len(lines); i++ {
		if strings.TrimRight(lines[i], "\r\n") != "---" {
			continue
		}
		return strings.Join(lines[:i+1], "") + vars.Expand(strings.Join(lines[i+1:], ""))
	}
	return vars.Expand(raw)
}

// InstallBuiltins materializes embedded assets in the application's own skill
// root. Shipped files follow the binary's contents: paths the binary no longer
// ships are pruned, and user roots are untouched.
func InstallBuiltins(dir string, assets fs.FS) error {
	shipped := map[string]bool{}
	if err := fs.WalkDir(assets, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		dest := filepath.Join(dir, filepath.FromSlash(path))
		if entry.IsDir() {
			return os.MkdirAll(dest, 0755)
		}
		shipped[path] = true
		raw, err := fs.ReadFile(assets, path)
		if err != nil {
			return err
		}
		prior, err := readSkillFile(dest)
		if err == nil && bytes.Equal(prior, raw) {
			return nil
		}
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		// Readers can discover skills while another engine bootstraps. Publish
		// each shipped file atomically so they never see a partial document.
		tmp, err := os.CreateTemp(filepath.Dir(dest), ".skill-*")
		if err != nil {
			return err
		}
		defer os.Remove(tmp.Name())
		_, writeErr := tmp.Write(raw)
		closeErr := tmp.Close()
		if writeErr != nil {
			return writeErr
		}
		if closeErr != nil {
			return closeErr
		}
		if err := os.Chmod(tmp.Name(), 0644); err != nil {
			return err
		}
		return os.Rename(tmp.Name(), dest)
	}); err != nil {
		return err
	}
	var dirs []string
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if os.IsNotExist(err) && path == dir {
			return nil
		}
		if err != nil {
			return err
		}
		if path == dir {
			return nil
		}
		if entry.IsDir() {
			dirs = append(dirs, path)
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		// Skip publish temps a concurrent bootstrap may still be writing.
		if !shipped[filepath.ToSlash(rel)] && !strings.HasPrefix(entry.Name(), ".skill-") {
			return os.Remove(path)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, dir := range slices.Backward(dirs) {
		// Deepest-first so emptied parents collapse after their children.
		// Dirs still holding shipped files or anything unreadable stay.
		if entries, err := os.ReadDir(dir); err == nil && len(entries) == 0 {
			_ = os.Remove(dir)
		}
	}
	return nil
}
