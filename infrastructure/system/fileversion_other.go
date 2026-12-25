//go:build !windows && !darwin

package system

// FileVersion reads an installed app's version as MAJOR.MINOR.PATCH. Only
// Windows executables and macOS app bundles declare one.
func FileVersion(string) (string, error) {
	return "", ErrUnsupported
}
