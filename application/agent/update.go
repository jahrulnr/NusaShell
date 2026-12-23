package appagent

import (
	"context"
	"strings"
	"sync"
	"time"

	"golang.org/x/mod/semver"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// UpdateStatus is where one agent's installation stands against the
// published version.
type UpdateStatus struct {
	State            string `json:"state"`
	InstalledVersion string `json:"installedVersion"`
	LatestVersion    string `json:"latestVersion"`
	Message          string `json:"message"`
}

// The update states. checking, waiting and updating are in progress; the
// rest are finished results that stay fresh for updateResultFresh.
const (
	updateChecking  = "checking"
	updateUnknown   = "unknown"
	updateCurrent   = "current"
	updateAvailable = "available"
	updateWaiting   = "waiting"
	updateUpdating  = "updating"
	updateUpdated   = "updated"
	updateError     = "error"
)

// updateResultFresh is how long a finished check or update result answers
// reads as it is before the next read starts a new check.
const updateResultFresh = 10 * time.Second

// updateCheckTimeout bounds one background check end to end: command
// resolution, installation read, detector probe, registry read.
const updateCheckTimeout = 30 * time.Second

// updateInstallTimeout bounds the package manager run inside an update.
const updateInstallTimeout = 10 * time.Minute

// updateRecord is one agent's update state. Agents whose commands inspect
// to the same installation share one record once an update starts, so they
// all show the same progress.
type updateRecord struct {
	state     string
	installed string
	latest    string
	message   string
	// finished is when a finished result was written; zero while the
	// record is checking, waiting, or updating.
	finished time.Time
	// The claim an available record carries into its update: the command
	// and installation the check saw, and the version to install.
	command      string
	installation drepo.AgentInstallation
	target       string
}

func (r *updateRecord) view() UpdateStatus {
	return UpdateStatus{State: r.state, InstalledVersion: r.installed, LatestVersion: r.latest, Message: r.message}
}

func updateInProgress(state string) bool {
	return state == updateChecking || state == updateWaiting || state == updateUpdating
}

// updateState holds every agent's update record and the sign-in count
// that gates updates, behind its own mutex. No lock is held while calling
// a port.
type updateState struct {
	mu      sync.Mutex
	records map[string]*updateRecord
	signing map[string]int
}

func newUpdateState() *updateState {
	return &updateState{records: map[string]*updateRecord{}, signing: map[string]int{}}
}

// beginCheck returns the agent's record and whether the caller must start
// a background check: no record, or a finished result older than
// updateResultFresh, starts one; anything else answers as it is.
func (u *updateState) beginCheck(id string) (*updateRecord, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	rec := u.records[id]
	if rec != nil {
		if updateInProgress(rec.state) || time.Since(rec.finished) <= updateResultFresh {
			return rec, false
		}
	} else {
		rec = &updateRecord{}
		u.records[id] = rec
	}
	*rec = updateRecord{state: updateChecking}
	return rec, true
}

// finishCheck writes a check's result into rec, unless the agent's record
// was dropped or replaced while the check ran.
func (u *updateState) finishCheck(id string, rec *updateRecord, result updateRecord) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.records[id] != rec {
		return
	}
	result.finished = time.Now()
	*rec = result
}

// get returns the agent's record snapshot for reads, the record itself
// for identity checks under the mutex, and a copy of its fields — the
// record can be reset by a fresh check while a caller works with it.
func (u *updateState) get(id string) (UpdateStatus, *updateRecord, updateRecord) {
	u.mu.Lock()
	defer u.mu.Unlock()
	rec := u.records[id]
	if rec == nil {
		return UpdateStatus{}, nil, updateRecord{}
	}
	return rec.view(), rec, *rec
}

// viewOf snapshots a record under the mutex.
func (u *updateState) viewOf(rec *updateRecord) UpdateStatus {
	u.mu.Lock()
	defer u.mu.Unlock()
	return rec.view()
}

// setState moves a record between in-progress states.
func (u *updateState) setState(rec *updateRecord, state string) {
	u.mu.Lock()
	rec.state = state
	u.mu.Unlock()
}

// finishUpdate writes an update's terminal result.
func (u *updateState) finishUpdate(rec *updateRecord, result updateRecord) {
	u.mu.Lock()
	defer u.mu.Unlock()
	result.finished = time.Now()
	*rec = result
}

// claim turns the available record into one shared waiting record for
// every agent on the installation, atomically: a second call finds the
// record already waiting and conflicts. A member already waiting or
// updating conflicts as a running update; a member mid-sign-in conflicts
// as signing in.
func (u *updateState) claim(id string, rec *updateRecord, members []string) (*updateRecord, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if cur := u.records[id]; cur != rec {
		return nil, updateClaimConflict(cur)
	}
	if rec.state != updateAvailable {
		return nil, updateClaimConflict(rec)
	}
	for _, m := range members {
		if r := u.records[m]; r != nil && (r.state == updateWaiting || r.state == updateUpdating) {
			return nil, updateConflict("agent_update_running", "An update or check is already running for this agent.")
		}
		if u.signing[m] > 0 {
			return nil, updateConflict("agent_signing_in", "Finish signing in to this agent first.")
		}
	}
	shared := &updateRecord{
		state:        updateWaiting,
		installed:    rec.installed,
		latest:       rec.latest,
		message:      rec.message,
		command:      rec.command,
		installation: rec.installation,
		target:       rec.latest,
	}
	for _, m := range members {
		u.records[m] = shared
	}
	return shared, nil
}

// updateClaimConflict classifies a claim that lost the race for the
// record: the record was replaced, moved on, or is gone.
func updateClaimConflict(rec *updateRecord) error {
	if rec == nil {
		return updateConflict("agent_update_unavailable", "There is no update to install for this agent.")
	}
	if updateInProgress(rec.state) {
		return updateConflict("agent_update_running", "An update or check is already running for this agent.")
	}
	return updateConflict("agent_update_unavailable", "There is no update to install for this agent.")
}

// beginSignIn counts one sign-in attempt and refuses it while the agent's
// record is waiting or updating. The count releases once — on the first of
// SignIn failing, the shell's Wait returning, or the shell's Close.
func (u *updateState) beginSignIn(id string) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	if r := u.records[id]; r != nil && (r.state == updateWaiting || r.state == updateUpdating) {
		return updateConflict("agent_update_running", "This agent is being updated. Sign in when it finishes.")
	}
	u.signing[id]++
	return nil
}

func (u *updateState) endSignIn(id string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.signing[id] > 1 {
		u.signing[id]--
	} else {
		delete(u.signing, id)
	}
}

// dropUnlessRunning forgets the agent's record on an edit or delete,
// unless an update is waiting or running on it.
func (u *updateState) dropUnlessRunning(id string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if r := u.records[id]; r != nil && (r.state == updateWaiting || r.state == updateUpdating) {
		return
	}
	delete(u.records, id)
}

func updateConflict(code, message string) error {
	return apperror.NewCoded(409, code, message, nil)
}

func updatesUnavailable() error {
	return apperror.New(503, "agent updates are unavailable", nil)
}

// updatesReady reports whether the update ports are wired and a runtime
// exists to resolve commands and hold the update barrier.
func (app *AgentApp) updatesReady() bool {
	return app.runtime != nil && app.installations != nil && app.packages != nil
}

// WithUpdates enables update checks and installs through the given ports;
// without it the update endpoints answer 503.
func WithUpdates(installations drepo.AgentInstallations, packages dservice.AgentPackages) Option {
	return func(a *AgentApp) { a.installations = installations; a.packages = packages }
}

// UpdateStatus answers GET /agents/:id/update: the agent's record as it
// stands, starting a background check when there is none or the finished
// result went stale.
func (app *AgentApp) UpdateStatus(ctx context.Context, id string) (UpdateStatus, error) {
	if !app.updatesReady() {
		return UpdateStatus{}, updatesUnavailable()
	}
	if _, err := app.agents.Inspect(ctx, id); err != nil {
		return UpdateStatus{}, err
	}
	rec, start := app.updates.beginCheck(id)
	if !start {
		return app.updates.viewOf(rec), nil
	}
	go app.runUpdateCheck(id, rec)
	return UpdateStatus{State: updateChecking}, nil
}

// StartUpdate answers POST /agents/:id/update: it claims the installation
// behind the agent's available record for every agent that resolves to it
// and runs the update behind the runtime's exclusive barrier.
func (app *AgentApp) StartUpdate(ctx context.Context, id string) (UpdateStatus, error) {
	if !app.updatesReady() {
		return UpdateStatus{}, updatesUnavailable()
	}
	if _, err := app.agents.Inspect(ctx, id); err != nil {
		return UpdateStatus{}, err
	}
	status, rec, snap := app.updates.get(id)
	if rec == nil {
		return UpdateStatus{}, updateConflict("agent_update_unavailable", "There is no update to install for this agent.")
	}
	switch status.State {
	case updateChecking, updateWaiting, updateUpdating:
		return UpdateStatus{}, updateConflict("agent_update_running", "An update or check is already running for this agent.")
	case updateAvailable:
	default:
		return UpdateStatus{}, updateConflict("agent_update_unavailable", "There is no update to install for this agent.")
	}
	members, err := app.updateMembers(ctx, id, snap.installation.Executable)
	if err != nil {
		return UpdateStatus{}, err
	}
	shared, err := app.updates.claim(id, rec, members)
	if err != nil {
		return UpdateStatus{}, err
	}
	go app.runUpdate(context.WithoutCancel(ctx), shared, members)
	return app.updates.viewOf(shared), nil
}

// updateMembers finds every stored agent whose command inspects to the
// same installation executable, with the posting agent always included.
func (app *AgentApp) updateMembers(ctx context.Context, id, executable string) ([]string, error) {
	agents, err := app.agents.List(ctx)
	if err != nil {
		return nil, err
	}
	members := []string{id}
	seen := map[string]bool{id: true}
	for _, g := range agents {
		gid := g.ID()
		if seen[gid] {
			continue
		}
		a, err := app.agents.Load(ctx, gid)
		if err != nil {
			continue
		}
		command, err := app.runtime.Command(a)
		if err != nil {
			continue
		}
		in, found, err := app.installations.Inspect(command)
		if err != nil || !found {
			continue
		}
		if in.Executable == executable {
			members = append(members, gid)
			seen[gid] = true
		}
	}
	return members, nil
}

// runUpdateCheck is the background half of UpdateStatus: it resolves the
// agent's command, reads its installation, asks the detector and the
// registry, and writes the finished state — on its own bounded context,
// never the request's.
func (app *AgentApp) runUpdateCheck(id string, rec *updateRecord) {
	ctx, cancel := context.WithTimeout(context.Background(), updateCheckTimeout)
	defer cancel()

	a, err := app.agents.Load(ctx, id)
	if err == nil {
		var command string
		command, err = app.runtime.Command(a)
		if err == nil {
			app.finishUpdateCheck(ctx, id, rec, a, command)
			return
		}
	}
	app.log.Warn("agent update check could not resolve the command", "agent", id, "error", err)
	app.updates.finishCheck(id, rec, updateRecord{
		state: updateError, message: "The agent's command was not found.", finished: time.Now()})
}

// finishUpdateCheck runs the recognized-installation branch of a check:
// registry latest, semver compare, and the adapter-only note.
func (app *AgentApp) finishUpdateCheck(ctx context.Context, id string, rec *updateRecord, a *aggregate.Agent, command string) {
	in, found, err := app.installations.Inspect(command)
	if err != nil {
		app.log.Warn("agent update check could not read the installation", "agent", id, "error", err)
		app.updates.finishCheck(id, rec, updateRecord{
			state: updateError, message: "Could not read the agent's installation.", finished: time.Now()})
		return
	}
	if !found {
		var version string
		known := false
		if app.detector != nil {
			version, known = app.detector.Version(ctx, command)
		}
		if known {
			app.updates.finishCheck(id, rec, updateRecord{
				state: updateUnknown, installed: version,
				message: "NusaShell can't update this agent yet. Use the agent's own update command.", finished: time.Now()})
		} else {
			app.updates.finishCheck(id, rec, updateRecord{
				state: updateUnknown, message: "NusaShell can't tell how this agent was installed.", finished: time.Now()})
		}
		return
	}
	latest, err := app.packages.Latest(ctx, in.Package)
	if err != nil {
		app.log.Warn("agent update check could not reach the registry", "agent", id, "error", err)
		app.updates.finishCheck(id, rec, updateRecord{
			state: updateError, installed: in.Version,
			message: "Could not reach the npm registry.", finished: time.Now()})
		return
	}
	installed, published := "v"+in.Version, "v"+latest
	result := updateRecord{
		installed: in.Version, latest: latest,
		command: command, installation: in, target: latest, finished: time.Now(),
	}
	switch {
	case !semver.IsValid(installed):
		result.state = updateUnknown
		result.message = "NusaShell can't update this agent yet. Use the agent's own update command."
	case !semver.IsValid(published):
		result.state = updateError
		result.message = "Could not reach the npm registry."
	case semver.Compare(installed, published) < 0:
		result.state = updateAvailable
		if name := adapterEnvName(in.Package); name != "" && a.Env()[name] != "" {
			result.message = "This updates the ACP adapter only. The agent itself runs from " + name + "."
		}
	default:
		result.state = updateCurrent
	}
	app.updates.finishCheck(id, rec, result)
}

// adapterEnvName names the environment variable an agent's own runtime
// path hides behind, per package — empty for a package with none.
func adapterEnvName(pkg string) string {
	switch pkg {
	case "@agentclientprotocol/claude-agent-acp":
		return "CLAUDE_CODE_EXECUTABLE"
	case "@agentclientprotocol/codex-acp":
		return "CODEX_PATH"
	}
	return ""
}

// runUpdate is the background half of StartUpdate: it holds the
// installation's executable exclusively, re-verifies the installation
// inside the barrier, installs the target, reads the result back, and
// warms the resident agents afterwards.
func (app *AgentApp) runUpdate(ctx context.Context, rec *updateRecord, members []string) {
	exclusiveErr := app.runtime.Exclusive(ctx, rec.installation.Executable, func(ectx context.Context) error {
		app.updates.setState(rec, updateUpdating)
		in, found, err := app.installations.Inspect(rec.command)
		if err != nil {
			app.updates.finishUpdate(rec, updateRecord{
				state: updateError, latest: rec.target,
				message: "Could not read the agent's installation.", finished: time.Now()})
			return nil
		}
		if !found || in.Package != rec.installation.Package || in.Prefix != rec.installation.Prefix {
			installed := ""
			if found {
				installed = in.Version
			}
			app.updates.finishUpdate(rec, updateRecord{
				state: updateError, installed: installed, latest: rec.target,
				message: "The installation changed. Check again.", finished: time.Now()})
			return nil
		}
		var installErr error
		if in.Version != rec.target {
			ictx, cancel := context.WithTimeout(ectx, updateInstallTimeout)
			installErr = app.packages.Install(ictx, rec.installation.Prefix, rec.installation.Package, rec.target)
			cancel()
		}
		after, foundAfter, errAfter := app.installations.Inspect(rec.command)
		switch {
		case errAfter != nil:
			app.updates.finishUpdate(rec, updateRecord{
				state: updateError, latest: rec.target,
				message: "Could not read the agent's installation.", finished: time.Now()})
		case !foundAfter:
			app.log.Warn("agent update left no recognizable installation", "agent", members, "package", rec.installation.Package, "target", rec.target, "error", installErr)
			app.updates.finishUpdate(rec, updateRecord{
				state: updateError, latest: rec.target,
				message: "The update failed and the agent is missing. Run: npm install -g " +
					rec.installation.Package + "@" + rec.target, finished: time.Now()})
		case after.Version == rec.target:
			if installErr != nil {
				app.log.Warn("agent update reported a failure but the target version is installed",
					"agent", members, "error", installErr)
			}
			app.updates.finishUpdate(rec, updateRecord{
				state: updateUpdated, installed: rec.target, latest: rec.target,
				message: "The next message starts the new version.", finished: time.Now()})
		case installErr != nil:
			app.log.Warn("agent update failed", "agent", members, "package", rec.installation.Package, "target", rec.target, "error", installErr)
			app.updates.finishUpdate(rec, updateRecord{
				state: updateError, installed: after.Version, latest: rec.target,
				message: "The update failed: " + trimPeriod(installErr.Error()) +
					". Version " + after.Version + " is still installed.", finished: time.Now()})
		default:
			app.updates.finishUpdate(rec, updateRecord{
				state: updateError, installed: after.Version, latest: rec.target,
				message: "npm finished, but version " + after.Version + " is installed.", finished: time.Now()})
		}
		return nil
	})
	if exclusiveErr != nil {
		app.updates.finishUpdate(rec, updateRecord{
			state: updateError, latest: rec.target,
			message: "The update did not run: " + trimPeriod(exclusiveErr.Error()), finished: time.Now()})
	}
	for _, mid := range members {
		a, err := app.agents.Load(ctx, mid)
		if err != nil || !a.AutoStart() {
			continue
		}
		go app.warm(mid)
	}
}

func trimPeriod(s string) string {
	return strings.TrimSuffix(s, ".")
}
