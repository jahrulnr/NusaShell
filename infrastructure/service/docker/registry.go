package docker

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/system"
)

// dockerHub is Docker Hub's name in the docker command's own files.
const dockerHub = "https://index.docker.io/v1/"

const hubName = "docker.io"

// config is the part of the docker command's settings that says where it is
// signed in. Secrets in it are never read out.
type config struct {
	Auths map[string]struct {
		Auth string `json:"auth"`
	} `json:"auths"`
	CredsStore  string            `json:"credsStore"`
	CredHelpers map[string]string `json:"credHelpers"`
}

func readConfig() (config, error) {
	dir := os.Getenv("DOCKER_CONFIG")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return config{}, err
		}
		dir = filepath.Join(home, ".docker")
	}
	data, err := os.ReadFile(filepath.Join(dir, "config.json"))
	if errors.Is(err, os.ErrNotExist) {
		return config{}, nil
	}
	var c config
	if err == nil {
		err = json.Unmarshal(data, &c)
	}
	return c, err
}

// Registries lists where the docker command is signed in, by name and user.
func (e *Engine) Registries(ctx context.Context, _ string) ([]dservice.DockerRegistry, error) {
	c, err := readConfig()
	if err != nil {
		return nil, err
	}
	users := map[string]string{}
	if c.CredsStore != "" {
		for host, user := range helperList(ctx, c.CredsStore) {
			users[host] = user
		}
	}
	for host, a := range c.Auths {
		user := users[host]
		if raw, err := base64.StdEncoding.DecodeString(a.Auth); err == nil {
			if name, _, ok := strings.Cut(string(raw), ":"); ok {
				user = name
			}
		}
		users[host] = user
	}
	for host := range c.CredHelpers {
		if _, known := users[host]; !known {
			users[host] = ""
		}
	}
	seen := map[string]bool{}
	var out []dservice.DockerRegistry
	for host, user := range users {
		// Docker Desktop keeps tokens of its own beside the sign-in.
		if strings.HasPrefix(host, dockerHub+"access-token") || strings.HasPrefix(host, dockerHub+"refresh-token") {
			continue
		}
		name := registryName(host)
		if seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, dservice.DockerRegistry{Host: name, Username: user})
	}
	slices.SortFunc(out, func(a, b dservice.DockerRegistry) int { return cmp.Compare(a.Host, b.Host) })
	return out, nil
}

func registryName(host string) string {
	if strings.Contains(host, "index.docker.io") {
		return hubName
	}
	host = strings.TrimPrefix(strings.TrimPrefix(host, "https://"), "http://")
	return strings.TrimSuffix(host, "/")
}

// helperList asks a credential helper for names and users, not secrets.
func helperList(ctx context.Context, store string) map[string]string {
	_, env, err := program()
	if err != nil {
		return nil
	}
	bin, err := system.LookPathInEnv("docker-credential-"+store, env)
	if err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	var out bytes.Buffer
	cmd := execCommand(ctx, bin, "list")
	cmd.Env, cmd.Stdout, cmd.WaitDelay = env, &out, time.Second
	if cmd.Run() != nil {
		return nil
	}
	list := map[string]string{}
	_ = json.Unmarshal(out.Bytes(), &list)
	return list
}

var registryHost = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9.\-]*[a-zA-Z0-9])?(:[0-9]{1,5})?(/[a-zA-Z0-9._\-/]+)?$`)

// SignIn is docker login: the docker command checks the account and keeps
// it where it keeps all of them.
func (e *Engine) SignIn(ctx context.Context, endpoint, host, username, password string) error {
	host = registryName(strings.TrimSpace(host))
	if !registryHost.MatchString(host) {
		return errors.New("write the registry as its address, like ghcr.io or registry.example.com:5000")
	}
	c, err := e.client(ctx, endpoint)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	args := []string{"login", "--username", username, "--password-stdin"}
	if host != hubName {
		args = append(args, "--", host)
	}
	said := &tail{}
	err = c.run(ctx, strings.NewReader(password), said, args...)
	if dservice.DockerCode(err) == dservice.DockerCodeSignIn {
		return &dservice.DockerCallError{Code: dservice.DockerCodeSignIn, Err: errors.New(host + " did not accept this user name and password")}
	}
	return err
}

func (e *Engine) SignOut(ctx context.Context, endpoint, host string) error {
	c, err := e.client(ctx, endpoint)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	args := []string{"logout"}
	if host = registryName(host); host != hubName {
		if !registryHost.MatchString(host) {
			return errors.New("this is not a registry's address")
		}
		args = append(args, "--", host)
	}
	return c.run(ctx, nil, &tail{}, args...)
}
