package repository

import (
	"context"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// ProviderSecretKey names the vault entry shared by provider management and
// persistence. Both use this contract when writing a "secret:" reference.
func ProviderSecretKey(providerID string) string {
	return "provider/" + providerID + "/api_key"
}

// ProviderCloudIdentityKey names the vault entry holding a cloud-identity
// provider's service-account JSON document — a second secret beside the
// credential record at ProviderSecretKey. ADC sources have no entry.
func ProviderCloudIdentityKey(providerID string) string {
	return "provider/" + providerID + "/cloud_identity"
}

// WebSearchSecretKey names the vault entry of a web search source's key
// (brave, serper, tavily, github).
func WebSearchSecretKey(source string) string {
	return "websearch/" + source + "/api_key"
}

// PluginSecretKey names the vault entry of one sensitive plugin user-config value.
func PluginSecretKey(id valueobject.PluginID, key string) string {
	return "plugin/" + id.String() + "/" + key
}

// AutomationWebhookSecretKey names the vault entry of a webhook automation's
// secret, the one its senders sign or present.
func AutomationWebhookSecretKey(automationID string) string {
	return "automation/" + automationID + "/webhook_secret"
}

// SSHPasswordSecretKey names the vault entry of an SSH machine's password.
func SSHPasswordSecretKey(targetID string) string { return "ssh/" + targetID + "/password" }

// SSHPrivateKeySecretKey names the vault entry of a private key the owner
// pasted for an SSH machine.
func SSHPrivateKeySecretKey(targetID string) string { return "ssh/" + targetID + "/private_key" }

// SSHPassphraseSecretKey names the vault entry of that key's passphrase.
func SSHPassphraseSecretKey(targetID string) string { return "ssh/" + targetID + "/passphrase" }

// SecretStore is a key-value port for credential material — api keys,
// passwords, tokens. Records elsewhere carry a "secret:<key>" reference
// instead of plaintext; the value resolves through this port at load.
type SecretStore interface {
	// Get returns the stored value — not found, with a stable error identity, for an unknown key.
	Get(ctx context.Context, key string) (string, error)
	// Set upserts key → value.
	Set(ctx context.Context, key, value string) error
	// Delete removes key — not found, with a stable error identity, when absent.
	Delete(ctx context.Context, key string) error
	// Close releases the backing store (sqlite handle, connection pool).
	Close() error
}
