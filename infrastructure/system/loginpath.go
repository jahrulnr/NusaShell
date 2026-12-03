package system

import "strings"

// windowsEnvValue is one environment value. expand marks REG_EXPAND_SZ;
// registry SZ values and process environment values stay literal until the
// Path lookup itself is expanded.
type windowsEnvValue struct {
	value  string
	expand bool
}

// mergeWindowsPathLists joins PATH lists in precedence order, dropping
// duplicates the way a Windows user means them: case-insensitively and
// without regard to a trailing slash. Later lists contribute only entries
// the earlier ones do not already have.
func mergeWindowsPathLists(lists ...string) string {
	seen := map[string]bool{}
	var out []string
	for _, list := range lists {
		for _, entry := range strings.Split(list, ";") {
			if entry == "" {
				continue
			}
			key := strings.ToLower(strings.TrimRight(entry, `\/`))
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, entry)
		}
	}
	return strings.Join(out, ";")
}

// expandWindowsEnvVars performs one Windows-style %NAME% expansion pass.
// Names are case-insensitive; an unknown or unterminated variable remains
// exactly as written, the same visible behavior cmd.exe and the environment
// expansion API have for names they cannot resolve.
func expandWindowsEnvVars(s string, vars map[string]string) string {
	var b strings.Builder
	for {
		i := strings.IndexByte(s, '%')
		if i < 0 {
			return b.String() + s
		}
		b.WriteString(s[:i])
		rest := s[i+1:]
		j := strings.IndexByte(rest, '%')
		if j < 0 {
			return b.String() + s[i:]
		}
		name := rest[:j]
		if value, ok := vars[strings.ToUpper(name)]; ok {
			b.WriteString(value)
		} else {
			b.WriteString(s[i : i+j+2])
		}
		s = rest[j+1:]
	}
}

// windowsEnvironmentMap overlays process, machine, and user environment
// values in increasing precedence. Registry values marked REG_EXPAND_SZ get
// one expansion pass against the unexpanded overlay, independently of how
// stale the service process's own environment is.
func windowsEnvironmentMap(environ []string, machine, user map[string]windowsEnvValue) map[string]string {
	merged := map[string]windowsEnvValue{}
	for _, e := range environ {
		name, value, _ := strings.Cut(e, "=")
		if name != "" {
			merged[strings.ToUpper(name)] = windowsEnvValue{value: value}
		}
	}
	for _, values := range []map[string]windowsEnvValue{machine, user} {
		for name, value := range values {
			if name != "" {
				merged[strings.ToUpper(name)] = value
			}
		}
	}
	raw := make(map[string]string, len(merged))
	for name, value := range merged {
		raw[name] = value.value
	}
	out := make(map[string]string, len(merged))
	for name, value := range merged {
		if value.expand {
			out[name] = expandWindowsEnvVars(value.value, raw)
		} else {
			out[name] = value.value
		}
	}
	return out
}

func windowsRawEnvValue(values map[string]windowsEnvValue, name string) string {
	for key, value := range values {
		if strings.EqualFold(key, name) {
			return value.value
		}
	}
	return ""
}
