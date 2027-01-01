package system

import "strings"

// windowsPathExtensions normalizes PATHEXT. The default is cmd's executable
// extension order when the variable is absent.
func windowsPathExtensions(value string) []string {
	if value == "" {
		return []string{".com", ".exe", ".bat", ".cmd"}
	}
	var out []string
	for ext := range strings.SplitSeq(value, ";") {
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

// windowsPathHas reports whether a PATH list names dir, compared the way
// mergeWindowsPathLists does and after expanding the entry's %NAME%s.
func windowsPathHas(list, dir string, vars map[string]string) bool {
	return windowsPathWithout(list, dir, vars) != list
}

// windowsPathWithout is a PATH list without the entries that name dir. Every
// other entry keeps its exact text.
func windowsPathWithout(list, dir string, vars map[string]string) string {
	entries := strings.Split(list, ";")
	kept := make([]string, 0, len(entries))
	for _, entry := range entries {
		plain := strings.Trim(expandWindowsEnvVars(strings.TrimSpace(entry), vars), `"`)
		if !strings.EqualFold(strings.TrimRight(plain, `\/`), strings.TrimRight(dir, `\/`)) {
			kept = append(kept, entry)
		}
	}
	if len(kept) == len(entries) {
		return list
	}
	return strings.Join(kept, ";")
}

// windowsPathWith is a PATH list with dir as its last entry.
func windowsPathWith(list, dir string) string {
	if list == "" || strings.HasSuffix(list, ";") {
		return list + dir
	}
	return list + ";" + dir
}
