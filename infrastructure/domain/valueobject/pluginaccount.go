package valueobject

import (
	"errors"
	"regexp"
)

// pluginAccountID is the alias shape an account-scoped plugin accepts. The
// alias is used in vault key names and on-disk data paths, so it stays a
// plain lowercase slug.
var pluginAccountID = regexp.MustCompile(`^[a-z][a-z0-9_]{0,15}$`)

// ValidatePluginAccountID reports whether alias is a usable account id.
func ValidatePluginAccountID(alias string) error {
	if !pluginAccountID.MatchString(alias) {
		return errors.New("account id is 1-16 lowercase letters, digits or underscore, starting with a letter")
	}
	return nil
}

// PluginAccount is one named credential set of an account-scoped plugin.
// Config holds the declared non-sensitive settings only; PasswordRef is the
// opaque vault key the password lives under — it is never projected into
// arguments, rendered files, or views.
type PluginAccount struct {
	ID          string             `json:"id"`
	Config      PluginConfigValues `json:"config,omitempty"`
	PasswordRef string             `json:"passwordRef,omitempty"`
}
