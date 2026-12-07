//go:build windows

package system

import (
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf16"
)

// Restart on Windows cannot replace the running image: the executable is
// locked while this process lives. The update has already put the new image
// at the path — the running one was renamed aside (see repository/binary);
// this method starts a background PowerShell helper that waits for this
// process to exit, removes the moved-aside images, and re-registers and
// starts the service (or restarts the foreground process).
//
// The helper is started before os.Exit so it outlives the server; the
// update's "restarting" progress frame has already been sent by the caller.
func (r Restarter) Restart(mode string) error {
	if mode != "service" {
		mode = "process"
	}
	args := make([]string, 0, max(len(r.argv)-1, 0))
	if len(r.argv) > 1 {
		for _, a := range r.argv[1:] {
			args = append(args, winArgQuote(a))
		}
	}
	cwd, _ := os.Getwd()
	script := fmt.Sprintf(`$ErrorActionPreference = 'Continue'
$exe = %s
$parentPid = %d
$mode = %s
$task = %s
$argLine = %s
$cwd = %s
$logDir = Join-Path $env:LOCALAPPDATA 'nusashell\logs'
New-Item -ItemType Directory -Path $logDir -Force | Out-Null
$log = Join-Path $logDir 'update-helper.log'
function Log($m) { Add-Content -LiteralPath $log -Value ((Get-Date).ToString('o') + ' ' + $m) }
Log "start parent=$parentPid mode=$mode task=$task"
while (Get-Process -Id $parentPid -ErrorAction SilentlyContinue) { Start-Sleep -Milliseconds 300 }
Log 'parent exited'
for ($i = 0; $i -lt 10; $i++) {
  $old = Get-ChildItem -LiteralPath (Split-Path -LiteralPath $exe) -Filter '*.exe.old-*' -ErrorAction SilentlyContinue
  if (-not $old) { break }
  $removed = 0
  foreach ($f in $old) { Remove-Item -LiteralPath $f.FullName -Force -ErrorAction SilentlyContinue; if (-not (Test-Path -LiteralPath $f.FullName)) { $removed++ } }
  Log "moved-aside images removed=$removed"
  if ($removed -eq $old.Count) { break }
  Start-Sleep -Milliseconds 300
}
$started = $false
if ($mode -eq 'service' -and $task) {
  & $exe serve install *>> $log
  Log "serve install exit=$LASTEXITCODE"
  if ($LASTEXITCODE -eq 0) { $started = $true }
  else {
    Log 'serve install failed; falling back to task run'
    schtasks /End /TN $task 2>$null | Out-Null
    for ($i = 0; $i -lt 60; $i++) {
      schtasks /Run /TN $task 2>$null | Out-Null
      if ($LASTEXITCODE -eq 0) { $started = $true; break }
      Log ('task run failed: ' + $LASTEXITCODE)
      Start-Sleep -Milliseconds 500
    }
  }
}
Log "task started=$started"
if (-not $started) {
  if ($argLine) { Start-Process -FilePath $exe -ArgumentList $argLine -WorkingDirectory $cwd }
  else { Start-Process -FilePath $exe -WorkingDirectory $cwd }
  Log 'process start requested'
}`, psQuote(r.path), os.Getpid(), psQuote(mode), psQuote(r.name),
		psQuote(strings.Join(args, " ")), psQuote(cwd))
	logDir := filepath.Join(os.Getenv("LOCALAPPDATA"), "nusashell", "logs")
	if logDir == "nusashell\\logs" {
		logDir = os.TempDir()
	}
	_ = os.MkdirAll(logDir, 0o700)
	// The helper appends to update-helper.log in the server's log directory;
	// a failed re-register or start leaves the reason there after this
	// process exits.
	// It must be spawned outside this task's job — a child process dies at
	// the schtasks /End the helper itself issues (see spawnOutsideJob).
	helper := "powershell -NoProfile -NonInteractive -WindowStyle Hidden -EncodedCommand " + encodePS(script)
	if err := spawnOutsideJob(helper); err != nil {
		return fmt.Errorf("start update helper: %w", err)
	}
	os.Exit(0)
	return nil // unreachable
}

// encodePS makes the UTF-16LE base64 -EncodedCommand expects.
func encodePS(s string) string {
	u := utf16.Encode([]rune(s))
	b := make([]byte, 0, len(u)*2)
	for _, c := range u {
		b = append(b, byte(c), byte(c>>8))
	}
	return base64.StdEncoding.EncodeToString(b)
}
