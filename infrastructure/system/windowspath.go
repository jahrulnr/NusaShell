package system

import "strings"

// windowsPathExtensions normalizes PATHEXT. The default is cmd's executable
// extension order when the variable is absent.
func windowsPathExtensions(value string) []string {
	if value == "" {
		return []string{".com", ".exe", ".bat", ".cmd"}
	}
	var out []string
	for _, ext := range strings.Split(value, ";") {
		if ext == "" {
			continue
		}
		if !strings.HasPrefix(ext, ".") {
			ext = "." + ext
		}
		out = append(out, strings.ToLower(ext))
	}
	return out
}

// windowsExecutableCandidates is the name order Windows uses for a command:
// an explicitly suffixed name first, then each PATHEXT suffix. An extension
// is text after the last dot in the final path element.
func windowsExecutableCandidates(file, pathExt string) []string {
	exts := windowsPathExtensions(pathExt)
	var out []string
	base := file[strings.LastIndexAny(file, `:\/`)+1:]
	if i := strings.LastIndex(base, "."); i >= 0 {
		out = append(out, file)
	}
	for _, ext := range exts {
		out = append(out, file+ext)
	}
	return out
}
