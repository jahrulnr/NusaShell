package repository

import (
	"context"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
)

// DockerSecretKey names the vault entry of one secret variable of a Docker
// template.
func DockerSecretKey(templateID, name string) string {
	return "docker/" + templateID + "/env/" + name
}

// Names of DockerStore's single values.
const (
	// DockerEndpointState is the Docker the owner chose; empty follows the
	// docker command.
	DockerEndpointState = "endpoint"
	// DockerInstallState is an installation to go on with after a restart.
	DockerInstallState = "install"
)

// DockerStore keeps templates, containers, and the few single values about
// Docker. A missing id is not found, with a stable error identity.
type DockerStore interface {
	// Templates lists every template by name.
	Templates(ctx context.Context) ([]aggregate.DockerTemplate, error)
	Template(ctx context.Context, id string) (aggregate.DockerTemplate, error)
	// PutTemplate inserts or replaces a template.
	PutTemplate(ctx context.Context, t aggregate.DockerTemplate) error
	// PutBuild replaces a template's build alone, so a build that ends
	// does not undo an edit made meanwhile.
	PutBuild(ctx context.Context, t aggregate.DockerTemplate) error
	DeleteTemplate(ctx context.Context, id string) error

	// Containers lists every container, the most recently used first.
	Containers(ctx context.Context) ([]aggregate.DockerContainer, error)
	Container(ctx context.Context, id string) (aggregate.DockerContainer, error)
	PutContainer(ctx context.Context, c aggregate.DockerContainer) error
	DeleteContainer(ctx context.Context, id string) error

	// Hosts lists the saved Dockers by name.
	Hosts(ctx context.Context) ([]aggregate.DockerHost, error)
	Host(ctx context.Context, id string) (aggregate.DockerHost, error)
	PutHost(ctx context.Context, h aggregate.DockerHost) error
	// DeleteHost removes a host with its containers' records, and brings its
	// templates back to this computer.
	DeleteHost(ctx context.Context, id string) error

	// State answers a single value, "" when it was never set.
	State(ctx context.Context, name string) (string, error)
	SetState(ctx context.Context, name, value string) error
}
