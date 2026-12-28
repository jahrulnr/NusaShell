package skill

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// BuildRequest is one skill build the owner, or a review nomination, asks for.
type BuildRequest struct {
	Topic   string // the class of task: one line, at most 200 characters
	Brief   string // why the build exists and what is already known: at most 8000 characters
	Project string // optional reference project id
	Source  string // valueobject.SkillBuildOwner or the nominating review room's id
}

// BuildRuntime is one language runtime a builder's exec can run (ADR-0019 §7).
type BuildRuntime struct {
	Name    string // "python" or "node"
	Command string // the name to call it by
}

// BuildExec is what the host's sandbox can do for a builder room.
type BuildExec struct {
	Available       bool
	NetworkConfined bool
	Reason          string         // why exec is unavailable
	Runtimes        []BuildRuntime // empty when exec is unavailable or nothing was found
}

// BuildLaunch is a builder room's first turn.
type BuildLaunch struct {
	RoomID, ProviderID, ModelID, Title, LabelBase, Workspace, Message string
	Build                                                             valueobject.SkillBuild
}

type BuildDeps struct {
	Instructions string // prompt.UserPrompt("skill-build")
	Projects     drepo.Project
	Staging      func(roomID string) (dir string, err error) // creates <storage>/skill-staging/<roomID>, mode 0700
	Model        func(ctx context.Context) (providerID, modelID string, err error)
	// Library answers the learned-skill bytes in use and the byte budget, so
	// a build that could never install its skill is refused before it runs.
	Library   func(ctx context.Context) (used, budget int, err error)
	Exec      func() BuildExec
	Launch    func(ctx context.Context, l BuildLaunch) error // runs the turn and blocks until it settles
	NewRoomID func() string
	Gate      *BuildGate
	Log       *slog.Logger
}

// BuildGate admits one build at a time in this process.
type BuildGate struct {
	mu      sync.Mutex
	running string // the room id of the build in flight
}

// claim admits roomID when no build runs; it answers the room already
// running otherwise, so the refusal can name it.
func (g *BuildGate) claim(roomID string) (string, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.running != "" {
		return g.running, false
	}
	g.running = roomID
	return "", true
}

// release frees the gate when the named room's build ends. A release from
// a room that does not hold the gate is a no-op.
func (g *BuildGate) release(roomID string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.running == roomID {
		g.running = ""
	}
}

// StartBuild validates the request, prepares the staging folder, and runs
// the builder room's first turn in the background. It answers the room id
// at once.
func StartBuild(ctx context.Context, deps BuildDeps, req BuildRequest) (string, error) {
	topic := strings.TrimSpace(req.Topic)
	if topic == "" || strings.Contains(topic, "\n") || utf8.RuneCountInString(topic) > 200 {
		return "", apperror.New(400, "a build topic is one line of at most 200 characters", nil)
	}
	if utf8.RuneCountInString(req.Brief) > 8000 {
		return "", apperror.New(400, "a build brief is at most 8000 characters", nil)
	}
	build, err := valueobject.NewSkillBuild(req.Source, req.Project)
	if err != nil {
		return "", apperror.New(400, err.Error(), err)
	}
	// The reference project's folders are the sandboxed exec's read-only
	// roots; an unknown project is the repository's not-found.
	var reference []string
	projectName := ""
	if req.Project != "" {
		project, err := deps.Projects.Get(ctx, req.Project)
		if err != nil {
			return "", err
		}
		reference = project.Folders()
		projectName = project.Name()
	}
	used, budget, err := deps.Library(ctx)
	if err != nil {
		return "", err
	}
	if !aggregate.LearnedLibraryHasRoom(used, budget) {
		text := fmt.Sprintf("the skill library is full: learned skills use %d of %d bytes, and a new skill needs up to %d; remove a learned skill you do not need, or raise skills.catalog_max_bytes", used, budget, aggregate.SkillCreateReserve)
		if budget <= 0 {
			text = "no learned-skill budget is set, so a new skill cannot be installed; set skills.catalog_max_bytes"
		}
		return "", apperror.NewCoded(409, "library_full", text, nil)
	}
	providerID, modelID, err := deps.Model(ctx)
	if err != nil {
		return "", apperror.NewCoded(409, "builder_unavailable", err.Error(), err)
	}
	roomID := deps.NewRoomID()
	held, ok := deps.Gate.claim(roomID)
	if !ok {
		return "", apperror.NewCoded(409, "busy", "a skill build is already running in room "+held, nil)
	}
	workspace, err := deps.Staging(roomID)
	if err != nil {
		deps.Gate.release(roomID)
		return "", err
	}
	exec := deps.Exec()
	execText := "is not available on this host (" + exec.Reason + "). Work with the file tools and web research, and ship no scripts/: a script needs a run that passed as its evidence."
	switch {
	case exec.Available && exec.NetworkConfined:
		execText = "runs your commands in a sandbox. It reads the system and the reference folders below, writes only inside your working folder (its HOME and TMPDIR are there), and reaches the network on ports 80 and 443. Nothing else on this machine is visible to it."
	case exec.Available:
		execText = "runs your commands in a sandbox. It reads the system and the reference folders below and writes only inside your working folder (its HOME and TMPDIR are there). Nothing else on this machine is visible to it."
	}
	readonly := "none"
	if len(reference) > 0 {
		quoted := make([]string, len(reference))
		for i, f := range reference {
			quoted[i] = "`" + f + "`"
		}
		readonly = strings.Join(quoted, ", ")
	}
	runtimes := "none"
	if exec.Available && len(exec.Runtimes) > 0 {
		quoted := make([]string, len(exec.Runtimes))
		for i, rt := range exec.Runtimes {
			quoted[i] = "`" + rt.Command + "` (" + rt.Name + ")"
		}
		runtimes = strings.Join(quoted, ", ")
	}
	brief := req.Brief
	if strings.TrimSpace(brief) == "" {
		brief = "The owner gave no further brief."
	}
	message := strings.NewReplacer(
		"{{topic}}", topic,
		"{{brief}}", brief,
		"{{staging}}", workspace,
		"{{readonly}}", readonly,
		"{{exec}}", execText,
		"{{runtimes}}", runtimes,
	).Replace(deps.Instructions)
	// The room is named for the project it builds against, else for the
	// topic it was asked about.
	labelName := projectName
	if labelName == "" {
		labelName = topic
	}
	launch := BuildLaunch{
		RoomID:     roomID,
		ProviderID: providerID,
		ModelID:    modelID,
		Title:      "Skill build · " + topic,
		LabelBase:  valueobject.RoleLabel("skill-builder", labelName),
		Workspace:  workspace,
		Message:    message,
		Build:      build,
	}
	go func() {
		defer deps.Gate.release(roomID)
		// The request's context may be done by the time the turn settles;
		// the room's work is the server's, not the caller's.
		if err := deps.Launch(context.WithoutCancel(ctx), launch); err != nil && deps.Log != nil {
			deps.Log.Warn("skill_build", "room", roomID, "err", err)
		}
	}()
	return roomID, nil
}
