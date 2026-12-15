package enum

// Connection is how a provider authenticates. api_key: a key the owner
// sets by hand. oauth: a sign-in NusaShell registered with the vendor.
type Connection string

const (
	ConnectionAPIKey Connection = "api_key"
	ConnectionOAuth  Connection = "oauth"
)
