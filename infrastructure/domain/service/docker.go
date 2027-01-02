package service

import (
	"context"
	"errors"
	"io"
	"strconv"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
)

// DockerState is how usable a Docker is for this process right now.
// "Installed" and "usable" differ, and each gap has its own way out.
type DockerState string

const (
	DockerReady DockerState = "ready"
	// DockerMissing: there is no docker command here.
	DockerMissing DockerState = "missing"
	// DockerStopped: it is installed and nothing answers.
	DockerStopped DockerState = "stopped"
	// DockerNoAccess: it runs, and this user may not use it.
	DockerNoAccess DockerState = "no_access"
	// DockerRelogin: this user has been let in, and this process started
	// before that.
	DockerRelogin DockerState = "relogin"
	// DockerWindowsContainers: Docker Desktop runs Windows containers.
	DockerWindowsContainers DockerState = "windows_containers"
	// DockerError: it answered something else.
	DockerError DockerState = "error"
)

// DockerEndpoint is one Docker this computer can talk to.
type DockerEndpoint struct {
	// ID is what the setting and a container keep: "unix:///…",
	// "context/<name>", or "host/<id>" for a saved host.
	ID   string `json:"id"`
	Name string `json:"name"`
	Host string `json:"host"`
	// Certs is the folder with the certificates of a tcp address.
	Certs string `json:"-"`
	// MachineID is the SSH machine the connection goes through, and Socket
	// the path of Docker's socket there, "" for the one that is found.
	MachineID string `json:"-"`
	Socket    string `json:"-"`
}

// DockerLimits says which limits this Docker enforces.
type DockerLimits struct {
	Memory bool `json:"memory"`
	CPU    bool `json:"cpu"`
	Pids   bool `json:"pids"`
}

// DockerStatus is what one look at a Docker found.
type DockerStatus struct {
	State    DockerState
	Message  string
	Endpoint DockerEndpoint
	Version  string
	// Product is "Docker", "Docker Desktop", "Podman", … as it names itself.
	Product string
	Arch    string
	// Rootless: the service runs as an ordinary user.
	Rootless bool
	// Remote: it runs on another computer.
	Remote bool
	// HostLoopback: a container can reach services that listen on this
	// computer's loopback only, which Docker Desktop allows by design.
	HostLoopback bool
	Limits       DockerLimits
	CPUs         int
	Memory       int64
	// Group says the access of DockerReady comes from the docker group,
	// which is as good as root.
	Group bool
}

// DockerCallError is a failed call to Docker. Code names the ones the screen
// answers with an action.
type DockerCallError struct {
	Code string
	Err  error
}

func (e *DockerCallError) Error() string { return e.Err.Error() }
func (e *DockerCallError) Unwrap() error { return e.Err }

// Codes of DockerCallError.
const (
	DockerCodeUnavailable  = "docker_unavailable"   // Docker does not answer
	DockerCodeSignIn       = "docker_sign_in"       // the registry wants a sign-in
	DockerCodeCertificate  = "docker_certificate"   // the registry's certificate is not trusted
	DockerCodeDiskFull     = "docker_disk_full"     // no space left where Docker keeps its data
	DockerCodeNoNetwork    = "docker_no_network"    // the registry cannot be reached
	DockerCodeNoImage      = "docker_no_image"      // the image is not in this Docker
	DockerCodeNoShell      = "docker_no_shell"      // the image has no sh
	DockerCodeArchitecture = "docker_architecture"  // the image is for another processor
	DockerCodeBuildContext = "docker_build_context" // COPY from a folder a build does not have
)

// DockerCode answers the code an error carries, "" for none.
func DockerCode(err error) string {
	if e, ok := errors.AsType[*DockerCallError](err); ok {
		return e.Code
	}
	return ""
}

// DockerUseError is a call that never reached its container.
type DockerUseError struct {
	Container string
	Err       error
}

func (e *DockerUseError) Error() string {
	return "cannot use the container " + strconv.Quote(e.Container) + ": " + e.Err.Error()
}
func (e *DockerUseError) Unwrap() error { return e.Err }

// DockerImage is what a build or pull left.
type DockerImage struct {
	ID    string
	Arch  string
	User  string
	Size  int64
	Shell bool
	Git   bool
}

// DockerPresence is what Docker holds of one container.
type DockerPresence struct {
	Container bool
	Running   bool
	Volume    bool
}

// DockerUsage is the disk our own things take, in bytes.
type DockerUsage struct {
	Images     map[string]int64 // by template id
	Containers map[string]int64 // by container id, its volume included
	Cache      int64            // the build cache, which is shared with other builds
}

// DockerRegistry is a place images come from.
type DockerRegistry struct {
	Host     string `json:"host"`
	Username string `json:"username,omitempty"`
}

// DockerEngine is everything asked of a Docker outside a running command.
// endpoint is a DockerEndpoint id; "" is the one the docker command uses.
type DockerEngine interface {
	Endpoints(ctx context.Context) []DockerEndpoint
	Status(ctx context.Context, endpoint string) DockerStatus

	// Build builds dockerfile with an empty context and tags the result
	// for template. Pull fetches image and tags it the same way. Both write
	// what Docker prints to log.
	Build(ctx context.Context, endpoint, template, dockerfile string, log io.Writer) (DockerImage, error)
	Pull(ctx context.Context, endpoint, template, image string, log io.Writer) (DockerImage, error)
	HasImage(ctx context.Context, endpoint, image string) (bool, error)
	// RemoveImage drops an image nothing uses; one in use stays.
	RemoveImage(ctx context.Context, endpoint, image string) error
	// RemoveTemplateImage drops the name a template's image goes by, and
	// the image with it when nothing uses it.
	RemoveTemplateImage(ctx context.Context, endpoint, template string) error

	Presence(ctx context.Context, c aggregate.DockerContainer) (DockerPresence, error)
	// Ensure makes what is missing of c and starts it. fresh says what had
	// to be made.
	Ensure(ctx context.Context, c aggregate.DockerContainer) (fresh DockerFresh, err error)
	Stop(ctx context.Context, c aggregate.DockerContainer) error
	// Remove deletes the container and its files.
	Remove(ctx context.Context, c aggregate.DockerContainer) error
	// Archive streams a folder of c as a tar.
	Archive(ctx context.Context, c aggregate.DockerContainer, folder string) (io.ReadCloser, error)
	// Listening answers the TCP ports something in c listens on.
	Listening(ctx context.Context, c aggregate.DockerContainer) ([]int, error)
	// Dial opens a connection to a port inside c.
	Dial(ctx context.Context, c aggregate.DockerContainer, port int) (io.ReadWriteCloser, error)
	// Run runs a script in c as the container's own user and answers its
	// exit code; output goes to log.
	Run(ctx context.Context, c aggregate.DockerContainer, script string, env map[string]string, log io.Writer) (int, error)
	Usage(ctx context.Context, endpoint string, templates []string) (DockerUsage, error)

	Registries(ctx context.Context, endpoint string) ([]DockerRegistry, error)
	SignIn(ctx context.Context, endpoint, host, username, password string) error
	SignOut(ctx context.Context, endpoint, host string) error
}

// DockerFresh says what Ensure had to make.
type DockerFresh struct {
	// Started: it was not running before.
	Started bool
	// Container: made now, so nothing but the working folder is older.
	Container bool
	// Volume: the working folder was made now too, and is empty.
	Volume bool
}

// Actions of DockerSetupOffer.
const (
	DockerActionInstall = "install"
	DockerActionStart   = "start"
	// DockerActionJoin lets this user into the docker group.
	DockerActionJoin = "join"
	// DockerActionLinux switches Docker Desktop to Linux containers.
	DockerActionLinux = "linux"
	// DockerActionNone: only the owner can take the next step.
	DockerActionNone = ""
)

// DockerTerms are terms the owner accepts before NusaShell may pass an
// accept flag on.
type DockerTerms struct {
	Text string `json:"text"`
	URL  string `json:"url"`
}

// DockerSetupOffer is the next step toward a usable Docker: what one click
// would do here, and the commands that do the same by hand.
type DockerSetupOffer struct {
	Action string `json:"action"`
	// CanRun: NusaShell can take the step itself.
	CanRun bool `json:"canRun"`
	// Title says the step in a few words, Text what stands in the way.
	Title string `json:"title"`
	Text  string `json:"text"`
	// Steps are what the click does, in order.
	Steps []string `json:"steps,omitempty"`
	// Notes are said before the click: a password window, a restart.
	Notes []string `json:"notes,omitempty"`
	// Commands do it by hand.
	Commands []string     `json:"commands,omitempty"`
	Terms    *DockerTerms `json:"terms,omitempty"`
}

// DockerGuide is the written way to install Docker on this computer.
type DockerGuide struct {
	System   string               `json:"system"`
	Sections []DockerGuideSection `json:"sections"`
}

// DockerGuideSection is one part of the guide.
type DockerGuideSection struct {
	Title    string   `json:"title"`
	Text     string   `json:"text,omitempty"`
	Commands []string `json:"commands,omitempty"`
	LinkText string   `json:"linkText,omitempty"`
	LinkURL  string   `json:"linkUrl,omitempty"`
}

// Restarts a setup can end with.
const (
	DockerRestartComputer = "computer"
	DockerRestartSession  = "session"
)

// DockerSetupRun is one click.
type DockerSetupRun struct {
	Action string `json:"action"`
	// AcceptTerms: the owner accepted DockerSetupOffer.Terms in the dialog.
	AcceptTerms bool `json:"acceptTerms"`
}

// DockerSetup installs Docker and mends what keeps it from being used.
type DockerSetup interface {
	Offer(ctx context.Context, st DockerStatus) DockerSetupOffer
	Guide(ctx context.Context) DockerGuide
	// Run takes the step st asks for. restart names what has to happen before Docker can
	// answer, "" for nothing. ready is asked whether Docker answers yet.
	Run(ctx context.Context, st DockerStatus, in DockerSetupRun, ready func(context.Context) bool, step func(string), log io.Writer) (restart string, err error)
}
