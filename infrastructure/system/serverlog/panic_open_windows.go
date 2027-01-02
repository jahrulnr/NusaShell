//go:build windows

package serverlog

import (
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

// openPanicFile opens panic.log refusing a final-component reparse point
// (symlink, junction, mount point): FILE_FLAG_OPEN_REPARSE_POINT makes
// CreateFile open the reparse point itself rather than its target, and
// the attribute check refuses it — a handle-based Stat cannot see the
// reparse tag, so the attributes are checked explicitly.
func openPanicFile(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0o600)
	if err != nil {
		return nil, err
	}
	var fi windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &fi); err != nil {
		_ = f.Close()
		return nil, err
	}
	if fi.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		_ = f.Close()
		return nil, fmt.Errorf("%s is a reparse point", path)
	}
	return f, nil
}
