package enum

// SSHAuth is how NusaShell signs in to an SSH machine.
type SSHAuth string

const (
	// SSHAuthLocal uses what this computer already has: ssh-agent, the
	// default keys in ~/.ssh, or a key file the target names.
	SSHAuthLocal SSHAuth = "local"
	// SSHAuthPrivateKey uses a key the owner pasted, kept in the vault.
	SSHAuthPrivateKey SSHAuth = "private_key"
	// SSHAuthPassword uses a password kept in the vault.
	SSHAuthPassword SSHAuth = "password"
)

func (a SSHAuth) String() string { return string(a) }

// ParseSSHAuth reads a stored or submitted method; empty is local.
func ParseSSHAuth(v string) (SSHAuth, bool) {
	switch a := SSHAuth(v); a {
	case "":
		return SSHAuthLocal, true
	case SSHAuthLocal, SSHAuthPrivateKey, SSHAuthPassword:
		return a, true
	}
	return "", false
}
