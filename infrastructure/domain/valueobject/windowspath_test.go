package valueobject

import "testing"

func TestIsWindowsPath(t *testing.T) {
	for _, s := range []string{`C:\`, `C:\x`, `C:/x`, `c:\a\b`, `D:/`} {
		if !IsWindowsPath(s) {
			t.Errorf("IsWindowsPath(%q) = false", s)
		}
	}
	for _, s := range []string{"", "C:", "C:relative", `\\server\share`, "/srv/app", "c", `C:x`, "/C:/x", "~/x"} {
		if IsWindowsPath(s) {
			t.Errorf("IsWindowsPath(%q) = true", s)
		}
	}
}

func TestIsSFTPDrivePath(t *testing.T) {
	for _, s := range []string{"/C:", "/C:/", "/C:/Users/x", "/d:/a"} {
		if !IsSFTPDrivePath(s) {
			t.Errorf("IsSFTPDrivePath(%q) = false", s)
		}
	}
	for _, s := range []string{"", "/C:foo", "/x/y", "C:/x", "/1:/x"} {
		if IsSFTPDrivePath(s) {
			t.Errorf("IsSFTPDrivePath(%q) = true", s)
		}
	}
}

func TestWindowsSFTPRoundTrip(t *testing.T) {
	for _, tc := range []struct{ native, sftp string }{
		{`C:\`, "/C:/"},
		{`C:\Users\Test User`, "/C:/Users/Test User"},
		{`C:/a/b`, "/C:/a/b"},
		{`d:\x`, "/D:/x"},
		{"/srv/app", "/srv/app"},
		{"rel/x", "rel/x"},
	} {
		if got := WindowsToSFTP(tc.native); got != tc.sftp {
			t.Errorf("WindowsToSFTP(%q) = %q, want %q", tc.native, got, tc.sftp)
		}
	}
	// The SFTP spelling comes back canonical: upper-case drive letter,
	// backslashes.
	for _, tc := range []struct{ sftp, native string }{
		{"/C:/", `C:\`},
		{"/C:/Users/Test User", `C:\Users\Test User`},
		{"/c:/a/b", `C:\a\b`},
		{"/D:/x", `D:\x`},
		{"/srv/app", "/srv/app"},
	} {
		if got := SFTPToWindows(tc.sftp); got != tc.native {
			t.Errorf("SFTPToWindows(%q) = %q, want %q", tc.sftp, got, tc.native)
		}
	}
	if got := WindowsToSFTP(`/C:\already`); got != `/C:\already` {
		t.Errorf("WindowsToSFTP passthrough = %q", got)
	}
}
