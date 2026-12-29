package valueobject

import "strings"

// IsWindowsPath reports whether s is a Windows drive-absolute path —
// "C:\x" or "C:/x". "C:relative" and UNC paths are not: the first keeps
// the drive's own directory, the second names another machine's share.
func IsWindowsPath(s string) bool {
	return len(s) >= 3 && s[1] == ':' && isDriveLetter(s[0]) && (s[2] == '\\' || s[2] == '/')
}

// IsSFTPDrivePath reports whether s is the SFTP server's spelling of a
// Windows drive path — "/C:/x", or the bare root "/C:". It is the only
// place that form exists: callers speak native paths everywhere else.
func IsSFTPDrivePath(s string) bool {
	return len(s) >= 3 && s[0] == '/' && s[2] == ':' && isDriveLetter(s[1]) &&
		(len(s) == 3 || s[3] == '/' || s[3] == '\\')
}

func isDriveLetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }

// WindowsToSFTP converts a native Windows path to the form a Windows
// SFTP server canonicalizes: "C:\a\b" and "C:/a/b" become "/C:/a/b".
// Anything else — including a path already in SFTP form — passes through.
func WindowsToSFTP(s string) string {
	if !IsWindowsPath(s) {
		return s
	}
	return "/" + strings.ToUpper(s[:1]) + ":/" + strings.ReplaceAll(s[3:], `\`, "/")
}

// SFTPToWindows converts "/C:/a/b" back to the native spelling
// "C:\a\b" with an upper-case drive letter. Anything else passes through.
func SFTPToWindows(s string) string {
	if !IsSFTPDrivePath(s) {
		return s
	}
	rest := strings.ReplaceAll(strings.TrimLeft(s[3:], `/\`), "/", `\`)
	if rest == "" {
		return strings.ToUpper(s[1:2]) + `:\`
	}
	return strings.ToUpper(s[1:2]) + `:\` + rest
}
