//go:build windows

package repobinary

// commitStaged replaces the installed executable while it may still be
// running: the running image moves aside and the staged file takes the path.
func commitStaged(staged, path string) error {
	return replaceAside(staged, path)
}
