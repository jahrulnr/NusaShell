// seed-growth fills an empty data dir with deterministic rows across every
// list-backed collection, so the web growth harness (web/tests/growth.mjs)
// and the windowed list have real data to page through. It is a development
// tool, not a product mode: it writes only through the same repository seams
// the server uses, holds the storage lease exclusively while it runs, and
// refuses the owner's own data directory and any non-empty target.
//
//	go run ./scripts/seed-growth -data-dir /tmp/nusashell-growth-demo -n 5000
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/delivery/cli/admin"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoboard "github.com/jahrulnr/nusashell/infrastructure/repository/board"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	repoleaderboard "github.com/jahrulnr/nusashell/infrastructure/repository/leaderboard"
	repomemory "github.com/jahrulnr/nusashell/infrastructure/repository/memory"
	repoproject "github.com/jahrulnr/nusashell/infrastructure/repository/project"
	repoprovider "github.com/jahrulnr/nusashell/infrastructure/repository/provider"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
	reposkill "github.com/jahrulnr/nusashell/infrastructure/repository/skill"
	"github.com/jahrulnr/nusashell/infrastructure/repository/storagelease"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

// ownerDataDirs resolves every storage dir the owner's installs could be
// using: the dir this invocation's config context resolves to (CONFIG_PATH,
// .env, then the user config, then tag defaults — the same loader serve
// uses), plus the installed user config's storage.dir read directly, so a
// source-build .env cannot hide the real owner dir from the refusal. Tests
// replace it so no real config is read.
var ownerDataDirs = func() ([]string, error) {
	var dirs []string
	cfg, _, err := admin.LoadConfig(false)
	if err != nil {
		return nil, err
	}
	dirs = append(dirs, cfg.Storage.Dir)
	if home, err := os.UserHomeDir(); err == nil {
		raw, err := os.ReadFile(filepath.Join(home, ".config", "nusashell", "config.json"))
		if err == nil {
			var doc struct {
				Storage struct {
					Dir string `json:"dir"`
				} `json:"storage"`
			}
			if err := json.Unmarshal(raw, &doc); err == nil && doc.Storage.Dir != "" {
				dirs = append(dirs, doc.Storage.Dir)
			}
		}
	}
	return dirs, nil
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("seed-growth", flag.ContinueOnError)
	flags.SetOutput(stderr)
	dataDir := flags.String("data-dir", "", "empty data directory to seed (required)")
	n := flags.Int("n", 5000, "rows per collection")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if *dataDir == "" {
		fmt.Fprintln(stderr, "seed-growth: -data-dir is required")
		return 2
	}
	if *n < 1 {
		fmt.Fprintln(stderr, "seed-growth: -n must be at least 1")
		return 2
	}

	// Refuse the owner's storage before any write: equal to, inside, or
	// containing any dir an owner install could be using.
	owners, err := ownerDataDirs()
	if err != nil {
		fmt.Fprintf(stderr, "seed-growth: cannot resolve the owner's data directory: %v\n", err)
		return 1
	}
	for _, owner := range owners {
		if overlapsDataDir(*dataDir, owner) {
			fmt.Fprintf(stderr, "refusing: %s is the owner's data directory\n", *dataDir)
			return 2
		}
	}

	// The same lease serve takes, in the mode a bulk writer needs: Exclusive
	// conflicts with the server's Shared hold, so a running serve (or another
	// seeder) makes this fail before a single row is written.
	lease, err := storagelease.Acquire(*dataDir, storagelease.Exclusive, storagelease.Options{
		Role: storagelease.RoleStorageCLI, Command: "seed-growth",
	})
	if err != nil {
		var leaseErr *storagelease.Error
		if errors.As(err, &leaseErr) && leaseErr.Code == storagelease.CodeBusy {
			fmt.Fprintln(stderr, "storage is in use by a running serve: stop it, or seed another -data-dir")
		} else {
			fmt.Fprintf(stderr, "seed-growth: storage lease failed: %v\n", err)
		}
		return 1
	}
	defer func() { _ = lease.Close() }()
	if err := lease.CheckNoMarker(); err != nil {
		fmt.Fprintf(stderr, "seed-growth: %v\n", err)
		return 1
	}
	dir := lease.Path()

	if err := ensureEmptyDir(dir); err != nil {
		if errors.Is(err, errDirNotEmpty) {
			fmt.Fprintf(stderr, "data dir is not empty: %s\n", dir)
		} else {
			fmt.Fprintf(stderr, "seed-growth: %v\n", err)
		}
		return 1
	}

	ctx := context.Background()
	if err := seed(ctx, dir, *n, stderr); err != nil {
		fmt.Fprintf(stderr, "seed-growth: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "seeded %d rows per collection into %s\n", *n, dir)
	return 0
}

var errDirNotEmpty = errors.New("data dir is not empty")

// overlapsDataDir reports whether target equals the owner's dir, sits inside
// it, or contains it — the three spellings that would let a seed touch the
// owner's real storage. Both sides are compared as cleaned absolute paths
// with symlinks resolved where they exist.
func overlapsDataDir(target, owner string) bool {
	t, o := cleanAbs(target), cleanAbs(owner)
	if t == o {
		return true
	}
	return withinDir(t, o) || withinDir(o, t)
}

func withinDir(path, root string) bool {
	if root == string(filepath.Separator) {
		return true // every absolute path lives under the filesystem root
	}
	return strings.HasPrefix(path, root+string(filepath.Separator))
}

func cleanAbs(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		abs = p
	}
	abs = filepath.Clean(abs)
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolved
	}
	return abs
}

// ensureEmptyDir creates dir when absent and refuses a non-empty one, so a
// seed run is deterministic: the dir starts empty or the run does not start.
func ensureEmptyDir(dir string) error {
	info, err := os.Stat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return os.MkdirAll(dir, 0o700)
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a directory", dir)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	if len(entries) > 0 {
		return errDirNotEmpty
	}
	return nil
}

// seed writes n rows into every list-backed collection through the same
// repository methods the server calls — no raw SQL. Titles, names, and
// bodies are deterministic so a count or a spot check can find them.
func seed(ctx context.Context, dir string, n int, log io.Writer) error {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	at := func(i int) time.Time { return base.Add(time.Duration(i) * time.Second) }

	db, err := store.Open(ctx, filepath.Join(dir, "nusashell.db"), migration.Files)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer func() { _ = db.Close() }()

	secrets, err := reposecret.New(filepath.Join(dir, "secrets.db"))
	if err != nil {
		return fmt.Errorf("open secret store: %w", err)
	}
	defer func() { _ = secrets.Close() }()

	providers := repoprovider.NewProviderRepository(filepath.Join(dir, "providers"), secrets)
	convs := repoconversation.NewConversationRepository(filepath.Join(dir, "conversations"))
	memories := repomemory.New(db)
	projects := repoproject.New(db)
	board := repoboard.New(db)
	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("resolve home dir: %w", err)
	}
	skills := reposkill.NewLocal(home, filepath.Join(dir, "skills"), filepath.Join(dir, "builtin-skills"),
		func(context.Context) ([]drepo.PluginSkillDir, error) { return nil, nil })
	leaderboard, err := repoleaderboard.New(filepath.Join(dir, "leaderboard", "cache.json"))
	if err != nil {
		return fmt.Errorf("open leaderboard cache: %w", err)
	}

	if err := seedProviders(ctx, providers, n); err != nil {
		return err
	}
	fmt.Fprintf(log, "seed-growth: providers' models: %d\n", n)

	project, err := aggregate.NewProject("p_growth", "Growth project", []string{os.TempDir()}, base)
	if err != nil {
		return fmt.Errorf("project: %w", err)
	}
	if err := projects.Create(ctx, project); err != nil {
		return fmt.Errorf("project: %w", err)
	}

	if err := seedSkills(ctx, skills, n); err != nil {
		return err
	}
	fmt.Fprintf(log, "seed-growth: skills: %d\n", n)

	if err := seedMemories(ctx, memories, n, at); err != nil {
		return err
	}
	fmt.Fprintf(log, "seed-growth: memories: %d\n", n)

	if err := seedTickets(ctx, board, project, n, at); err != nil {
		return err
	}
	fmt.Fprintf(log, "seed-growth: tickets (+comments, activity): %d\n", n)

	if err := seedThreads(ctx, convs, n); err != nil {
		return err
	}
	fmt.Fprintf(log, "seed-growth: threads: %d\n", n)

	if err := seedLeaderboard(ctx, leaderboard, n); err != nil {
		return err
	}
	fmt.Fprintf(log, "seed-growth: leaderboard rows: %d\n", n)
	return nil
}

// seedProviders writes n models spread over a few provider records — the
// collection the model picker pages is the models, the providers are only
// their storage shape.
func seedProviders(ctx context.Context, repo drepo.Provider, n int) error {
	const providerCount = 4
	for p := range providerCount {
		prov, err := aggregate.NewProvider(
			fmt.Sprintf("prov_growth%02d", p),
			fmt.Sprintf("Growth Provider %02d", p),
			fmt.Sprintf("https://provider-%02d.growth.example.com", p),
			enum.StyleMessages,
		)
		if err != nil {
			return fmt.Errorf("provider %d: %w", p, err)
		}
		var models []entity.Model
		for i := p; i < n; i += providerCount {
			m, err := entity.NewModel(fmt.Sprintf("growth-model-%05d", i))
			if err != nil {
				return fmt.Errorf("model %d: %w", i, err)
			}
			m.SetName(fmt.Sprintf("Growth Model %05d", i))
			m.SetStyle(enum.StyleMessages)
			models = append(models, m)
		}
		prov.SetModels(models)
		if err := repo.Save(ctx, &prov); err != nil {
			return fmt.Errorf("provider %d: %w", p, err)
		}
	}
	return nil
}

func seedSkills(ctx context.Context, repo *reposkill.Local, n int) error {
	// The learned root is an ordinary skill root: a folder per skill with a
	// SKILL.md is all the catalog reads.
	root := repo.Dir()
	for i := range n {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := fmt.Sprintf("growth-skill-%05d", i)
		dir := filepath.Join(root, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("skill %d: %w", i, err)
		}
		content := fmt.Sprintf(`---
name: %s
description: Growth skill %05d — deterministic seed row for the data-growth harness.
---

# Growth skill %05d

Deterministic body written by scripts/seed-growth. It exists so the skills
catalog has enough rows to exercise windowed lists and paged collections.

## Steps

1. Do the seeded thing %05d.
2. Report the seeded result.
`, name, i, i, i)
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(content), 0o644); err != nil {
			return fmt.Errorf("skill %d: %w", i, err)
		}
	}
	return nil
}

func seedMemories(ctx context.Context, repo *repomemory.Repository, n int, at func(int) time.Time) error {
	types := []enum.MemoryType{enum.MemoryTypeUser, enum.MemoryTypeFeedback, enum.MemoryTypeProject, enum.MemoryTypeReference}
	for i := range n {
		m, err := aggregate.NewMemory(
			fmt.Sprintf("mem_growth%05d", i),
			valueobject.GlobalMemoryScope(),
			valueobject.SharedMemoryMachine(),
			types[i%len(types)],
			fmt.Sprintf("growth-memory-%05d", i),
			fmt.Sprintf("Seeded memory %05d — description.", i),
			fmt.Sprintf("Seeded memory %05d — body written by scripts/seed-growth.", i),
			enum.MemorySourceOwner,
			"",
			at(i),
		)
		if err != nil {
			return fmt.Errorf("memory %d: %w", i, err)
		}
		if err := repo.Save(ctx, m); err != nil {
			return fmt.Errorf("memory %d: %w", i, err)
		}
	}
	return nil
}

// seedTickets writes each ticket the way the board's create path does —
// CreateTicket with its created activity — then two comments, each recorded
// with its own activity line.
func seedTickets(ctx context.Context, repo *repoboard.Repository, project *aggregate.Project, n int, at func(int) time.Time) error {
	kinds := []enum.TicketKind{enum.TicketKindFeature, enum.TicketKindBug, enum.TicketKindTask}
	priorities := []enum.TicketPriority{enum.TicketPriorityLow, enum.TicketPriorityMedium, enum.TicketPriorityHigh, enum.TicketPriorityUrgent}
	for i := range n {
		t, err := aggregate.NewTicket(
			fmt.Sprintf("tk_growth%05d", i),
			project.ID(),
			fmt.Sprintf("Growth ticket %05d", i),
			fmt.Sprintf("Seeded ticket %05d — body written by scripts/seed-growth.", i),
			kinds[i%len(kinds)],
			priorities[i%len(priorities)],
			valueobject.OwnerActor(),
			at(i),
		)
		if err != nil {
			return fmt.Errorf("ticket %d: %w", i, err)
		}
		if err := repo.CreateTicket(ctx, t, []entity.TicketActivity{t.NoteCreated()}, nil, valueobject.OwnerActor(), at(i)); err != nil {
			return fmt.Errorf("ticket %d: %w", i, err)
		}
		for c := range 2 {
			comment, err := entity.NewTicketComment("", t.ID(), valueobject.OwnerActor(),
				fmt.Sprintf("Growth comment %05d.%d — seeded.", i, c), nil, at(i))
			if err != nil {
				return fmt.Errorf("ticket %d comment %d: %w", i, c, err)
			}
			if err := repo.AddComment(ctx, t, comment, t.NoteComment(valueobject.OwnerActor(), at(i))); err != nil {
				return fmt.Errorf("ticket %d comment %d: %w", i, c, err)
			}
		}
	}
	return nil
}

func seedThreads(ctx context.Context, repo *repoconversation.ConversationRepository, n int) error {
	for i := range n {
		c, err := aggregate.NewConversation("")
		if err != nil {
			return fmt.Errorf("thread %d: %w", i, err)
		}
		c.SetTitle(fmt.Sprintf("Growth thread %05d", i))
		if err := repo.Save(ctx, c); err != nil {
			return fmt.Errorf("thread %d: %w", i, err)
		}
	}
	return nil
}

func seedLeaderboard(ctx context.Context, repo drepo.Leaderboard, n int) error {
	entries := make([]valueobject.BenchmarkEntry, n)
	for i := range entries {
		entries[i] = valueobject.BenchmarkEntry{
			Source:       valueobject.SourceArena,
			ModelDisplay: fmt.Sprintf("Growth Model %05d", i),
			Key:          fmt.Sprintf("growth-%05d", i),
			Score:        float64((i*37)%1000) / 10,
			Submitted:    "2026-01-01",
		}
	}
	// FetchedAt is the seed time, not the deterministic epoch: a snapshot
	// older than the service's maxCacheAge makes the next serve refresh
	// from upstream and replace these rows before anyone can count them.
	if err := repo.Save(ctx, valueobject.SourceSnapshot{Entries: entries, FetchedAt: time.Now()}); err != nil {
		return fmt.Errorf("leaderboard: %w", err)
	}
	return nil
}
