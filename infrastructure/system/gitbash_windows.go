//go:build windows

package system

import (
	"os"
	"os/exec"

	"golang.org/x/sys/windows/registry"
)

// GitBash is the bash.exe of an installed Git for Windows, or "". It never
// answers System32\bash.exe, which is WSL.
func GitBash() string {
	var gitExe string
	if p, err := exec.LookPath("git"); err == nil {
		gitExe = p
	}
	for _, root := range gitBashRoots(gitBashInstallPaths(), gitExe, os.Getenv) {
		bash := root + `\bin\bash.exe`
		if isFile(bash) && (isFile(root+`\cmd\git.exe`) || isFile(root+`\usr\bin\bash.exe`)) {
			return bash
		}
	}
	return ""
}

// gitBashInstallPaths reads InstallPath of SOFTWARE\GitForWindows from
// HKLM, HKLM's 32-bit view, and HKCU — what the Git for Windows installer
// recorded, best evidence first.
func gitBashInstallPaths() []string {
	var out []string
	for _, access := range []uint32{registry.QUERY_VALUE, registry.QUERY_VALUE | registry.WOW64_32KEY} {
		if k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\GitForWindows`, access); err == nil {
			if v, _, err := k.GetStringValue("InstallPath"); err == nil {
				out = append(out, v)
			}
			_ = k.Close()
		}
	}
	if k, err := registry.OpenKey(registry.CURRENT_USER, `SOFTWARE\GitForWindows`, registry.QUERY_VALUE); err == nil {
		if v, _, err := k.GetStringValue("InstallPath"); err == nil {
			out = append(out, v)
		}
		_ = k.Close()
	}
	return out
}

func isFile(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}

func resolveGit(path string, err error) (string, error) {
	if err == nil {
		return path, nil
	}
	for _, root := range gitBashRoots(gitBashInstallPaths(), "", os.Getenv) {
		if exe := root + `\cmd\git.exe`; isFile(exe) {
			return exe, nil
		}
	}
	return "", err
}
