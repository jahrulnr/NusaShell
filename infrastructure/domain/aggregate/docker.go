package aggregate

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

const (
	// DockerFolder is where a container's threads work unless the template
	// names another folder.
	DockerFolder = "/workspace"
	// DockerIdleDefault is how long an unused container keeps running.
	DockerIdleDefault = 30 * time.Minute

	dockerfileMax   = 512 << 10
	dockerSetupMax  = 64 << 10
	dockerMemoryMin = 64 // MB: below this a shell with a package manager dies
)

// DockerSettings is what a container is made with. A template holds the
// settings for the next one, a container those it was made from.
type DockerSettings struct {
	// Folder is the working folder, kept on a volume of its own.
	Folder string `json:"folder"`
	// MemoryMB and CPUs are limits; 0 is none.
	MemoryMB int     `json:"memoryMb"`
	CPUs     float64 `json:"cpus"`
	Internet bool    `json:"internet"`
	// Setup runs once in a new container, in the working folder.
	Setup string            `json:"setup"`
	Env   map[string]string `json:"env"`
	// Secrets names variables whose values the vault holds.
	Secrets []string `json:"secrets"`
	// IdleMinutes stops an unused container; 0 is the default, -1 never.
	IdleMinutes int `json:"idleMinutes"`
}

// Idle is how long an unused container keeps running, 0 for always.
func (s DockerSettings) Idle() time.Duration {
	switch {
	case s.IdleMinutes < 0:
		return 0
	case s.IdleMinutes == 0:
		return DockerIdleDefault
	}
	return time.Duration(s.IdleMinutes) * time.Minute
}

func (s DockerSettings) normalized() (DockerSettings, error) {
	s.Folder = strings.TrimSpace(s.Folder)
	if s.Folder == "" {
		s.Folder = DockerFolder
	}
	if !path.IsAbs(s.Folder) || strings.ContainsFunc(s.Folder, unicode.IsControl) || strings.Contains(s.Folder, ":") {
		return s, fmt.Errorf("the folder %q is not an absolute path like %s", s.Folder, DockerFolder)
	}
	s.Folder = path.Clean(s.Folder)
	// A volume over one of these hides the image's own system.
	if top := "/" + strings.SplitN(s.Folder[1:], "/", 2)[0]; s.Folder == top && slices.Contains([]string{
		"/", "/bin", "/boot", "/dev", "/etc", "/lib", "/lib64", "/proc", "/run", "/sbin", "/sys", "/tmp", "/usr", "/var", "/root", "/home"}, top) ||
		slices.Contains([]string{"/dev", "/proc", "/sys"}, top) {
		return s, fmt.Errorf("the folder %s belongs to the image's system; use a folder of its own like %s", s.Folder, DockerFolder)
	}
	if s.MemoryMB != 0 && s.MemoryMB < dockerMemoryMin {
		return s, fmt.Errorf("the memory limit is at least %d MB, or empty for none", dockerMemoryMin)
	}
	if s.CPUs < 0 {
		return s, errors.New("the processor limit cannot be negative")
	}
	if len(s.Setup) > dockerSetupMax {
		return s, errors.New("the setup command is too long")
	}
	s.Setup = strings.TrimSpace(strings.ReplaceAll(s.Setup, "\r\n", "\n"))
	env := make(map[string]string, len(s.Env))
	for k, v := range s.Env {
		if k = strings.TrimSpace(k); k == "" && v == "" {
			continue
		}
		if !envName.MatchString(k) {
			return s, fmt.Errorf("%q cannot be a variable name: use letters, digits, and _", k)
		}
		if strings.ContainsRune(v, 0) {
			return s, fmt.Errorf("the value of %s has a character no variable can hold", k)
		}
		env[k] = v
	}
	s.Env = env
	var secrets []string
	for _, k := range s.Secrets {
		if k = strings.TrimSpace(k); k == "" {
			continue
		}
		if !envName.MatchString(k) {
			return s, fmt.Errorf("%q cannot be a variable name: use letters, digits, and _", k)
		}
		if _, both := env[k]; both {
			return s, fmt.Errorf("%s is both a variable and a secret", k)
		}
		secrets = append(secrets, k)
	}
	slices.Sort(secrets)
	s.Secrets = slices.Compact(secrets)
	if s.IdleMinutes < -1 {
		s.IdleMinutes = -1
	}
	return s, nil
}

// DockerTemplateSpec is a template as the owner writes it: a Dockerfile, or
// the name of an image that exists.
type DockerTemplateSpec struct {
	Name       string
	Dockerfile string
	Image      string
	// HostID is the saved Docker host it is built on and its containers run
	// on; empty is the Docker of this computer.
	HostID   string
	Settings DockerSettings
}

// Source is what the template's image is made from.
func (s DockerTemplateSpec) Source() string {
	kind, text := "image", s.Image
	if s.Dockerfile != "" {
		kind, text = "dockerfile", s.Dockerfile
	}
	sum := sha256.Sum256([]byte(kind + "\x00" + text))
	return hex.EncodeToString(sum[:])
}

// imageRef accepts what docker pull does, without spaces or a leading dash
// that a command line would read as a flag.
var imageRef = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:/@\-\[\]]*$`)

func (s DockerTemplateSpec) normalized() (DockerTemplateSpec, error) {
	var err error
	if s.Name, err = dockerName(s.Name); err != nil {
		return s, err
	}
	s.Dockerfile = strings.ReplaceAll(s.Dockerfile, "\r\n", "\n")
	if strings.TrimSpace(s.Dockerfile) == "" {
		s.Dockerfile = ""
	}
	s.Image = strings.TrimSpace(s.Image)
	switch {
	case s.Dockerfile != "" && s.Image != "":
		return s, errors.New("use a Dockerfile or an image, not both")
	case s.Dockerfile == "" && s.Image == "":
		return s, errors.New("write a Dockerfile, or name an image")
	case len(s.Dockerfile) > dockerfileMax:
		return s, errors.New("the Dockerfile is larger than 512 KB")
	case !utf8.ValidString(s.Dockerfile) || strings.ContainsRune(s.Dockerfile, 0):
		return s, errors.New("the Dockerfile is not plain text")
	case s.Image != "" && !imageRef.MatchString(s.Image):
		return s, fmt.Errorf("%q is not an image name like ubuntu:24.04 or ghcr.io/owner/name:tag", s.Image)
	}
	s.Settings, err = s.Settings.normalized()
	return s, err
}

func dockerName(name string) (string, error) {
	name = strings.TrimSpace(name)
	switch {
	case name == "":
		return "", errors.New("give it a name")
	case utf8.RuneCountInString(name) > 80:
		return "", errors.New("the name is longer than 80 characters")
	case strings.ContainsFunc(name, unicode.IsControl):
		return "", errors.New("the name has a line break or control character")
	}
	return name, nil
}

// DockerBuild is the last image a template got, and what it came from.
// Image is empty while nothing was built.
type DockerBuild struct {
	Endpoint string    // the Docker that holds the image
	Image    string    // its id
	Source   string    // DockerTemplateSpec.Source it was made from
	Arch     string    // the processor it is for
	Git      bool      // whether it has git
	At       time.Time // when it was made
	// Error is the newest build's failure; the image above is then an
	// older one that still works. ErrorSource is what failed.
	Error       string
	ErrorCode   string
	ErrorSource string
}

// DockerTemplate is what new containers are made from.
type DockerTemplate struct {
	id        string
	spec      DockerTemplateSpec
	build     DockerBuild
	createdAt time.Time
	updatedAt time.Time
}

// NewDockerTemplate builds a template. An empty id mints dtpl_<random>.
func NewDockerTemplate(id string, spec DockerTemplateSpec, build DockerBuild, createdAt, updatedAt time.Time) (DockerTemplate, error) {
	vo, err := valueobject.NewID("dtpl", id)
	if err != nil {
		return DockerTemplate{}, err
	}
	if spec, err = spec.normalized(); err != nil {
		return DockerTemplate{}, err
	}
	return DockerTemplate{id: vo.String(), spec: spec, build: build, createdAt: createdAt.UTC(), updatedAt: updatedAt.UTC()}, nil
}

func (t DockerTemplate) ID() string               { return t.id }
func (t DockerTemplate) Spec() DockerTemplateSpec { return t.spec }
func (t DockerTemplate) Build() DockerBuild       { return t.build }
func (t DockerTemplate) CreatedAt() time.Time     { return t.createdAt }
func (t DockerTemplate) UpdatedAt() time.Time     { return t.updatedAt }

// Configure applies an edit. The image stays until another is built.
func (t *DockerTemplate) Configure(spec DockerTemplateSpec, now time.Time) error {
	next, err := spec.normalized()
	if err != nil {
		return err
	}
	t.spec, t.updatedAt = next, now.UTC()
	return nil
}

// Built records a finished build.
func (t *DockerTemplate) Built(b DockerBuild) { t.build = b }

// BuildFailed records a failed build and keeps the image before it.
func (t *DockerTemplate) BuildFailed(source, code, message string) {
	t.build.Error, t.build.ErrorCode, t.build.ErrorSource = message, code, source
}

// Current reports whether the image on endpoint matches what the template
// says now.
func (t DockerTemplate) Current(endpoint string) bool {
	return t.build.Image != "" && t.build.Endpoint == endpoint && t.build.Source == t.spec.Source()
}

// DockerSetupState is how far a container's setup command got.
type DockerSetupState string

const (
	DockerSetupNone    DockerSetupState = ""        // there is none, or it has not run
	DockerSetupRunning DockerSetupState = "running" // it runs, or was cut short
	DockerSetupDone    DockerSetupState = "done"
	DockerSetupFailed  DockerSetupState = "failed"
)

// DockerContainer is one container threads work in. Endpoint, image, and
// settings are fixed when it is made: an edited template changes the next
// one.
type DockerContainer struct {
	id         string
	name       string
	templateID string
	endpoint   string
	image      string
	settings   DockerSettings
	setup      DockerSetupState
	setupLog   string
	// made says Docker was asked for it once, so a missing one was deleted
	// by somebody.
	made      bool
	createdAt time.Time
	usedAt    time.Time
}

// DockerContainerRecord is a container as storage holds it.
type DockerContainerRecord struct {
	ID, Name, TemplateID, Endpoint, Image string
	Settings                              DockerSettings
	Setup                                 DockerSetupState
	SetupLog                              string
	Made                                  bool
	CreatedAt, UsedAt                     time.Time
}

// NewDockerContainer makes a container of a template's newest image.
func NewDockerContainer(name string, t DockerTemplate, now time.Time) (DockerContainer, error) {
	if t.build.Image == "" {
		return DockerContainer{}, errors.New("the template has no image yet; build it first")
	}
	settings := t.spec.Settings
	settings.Env = maps.Clone(settings.Env)
	settings.Secrets = slices.Clone(settings.Secrets)
	return RestoreDockerContainer(DockerContainerRecord{Name: name, TemplateID: t.id, Endpoint: t.build.Endpoint,
		Image: t.build.Image, Settings: settings, CreatedAt: now, UsedAt: now})
}

// RestoreDockerContainer rebuilds a stored container; an empty id mints
// dkr_<random>.
func RestoreDockerContainer(r DockerContainerRecord) (DockerContainer, error) {
	vo, err := valueobject.NewID("dkr", r.ID)
	if err != nil {
		return DockerContainer{}, err
	}
	name, err := dockerName(r.Name)
	if err != nil {
		return DockerContainer{}, err
	}
	settings, err := r.Settings.normalized()
	if err != nil {
		return DockerContainer{}, err
	}
	return DockerContainer{id: vo.String(), name: name, templateID: r.TemplateID, endpoint: r.Endpoint, image: r.Image,
		settings: settings, setup: r.Setup, setupLog: r.SetupLog, made: r.Made,
		createdAt: r.CreatedAt.UTC(), usedAt: r.UsedAt.UTC()}, nil
}

func (c DockerContainer) Record() DockerContainerRecord {
	return DockerContainerRecord{ID: c.id, Name: c.name, TemplateID: c.templateID, Endpoint: c.endpoint, Image: c.image,
		Settings: c.settings, Setup: c.setup, SetupLog: c.setupLog, Made: c.made, CreatedAt: c.createdAt, UsedAt: c.usedAt}
}

func (c DockerContainer) ID() string               { return c.id }
func (c DockerContainer) Name() string             { return c.name }
func (c DockerContainer) TemplateID() string       { return c.templateID }
func (c DockerContainer) Endpoint() string         { return c.endpoint }
func (c DockerContainer) Image() string            { return c.image }
func (c DockerContainer) Settings() DockerSettings { return c.settings }
func (c DockerContainer) Setup() DockerSetupState  { return c.setup }
func (c DockerContainer) SetupLog() string         { return c.setupLog }
func (c DockerContainer) Made() bool               { return c.made }
func (c DockerContainer) CreatedAt() time.Time     { return c.createdAt }
func (c DockerContainer) UsedAt() time.Time        { return c.usedAt }

// Rename gives it another name.
func (c *DockerContainer) Rename(name string) error {
	name, err := dockerName(name)
	if err == nil {
		c.name = name
	}
	return err
}
