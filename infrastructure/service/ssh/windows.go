package ssh

import (
	"encoding/base64"
	"unicode/utf16"
)

// powershellEncoded is script as a PowerShell -EncodedCommand argument:
// UTF-16LE base64, the only encoding that survives every character a
// command or path may carry through cmd.exe's own quoting.
func powershellEncoded(script string) string {
	return "powershell -NoProfile -NonInteractive -EncodedCommand " + base64.StdEncoding.EncodeToString(utf16LE(script))
}

// remoteLine wraps an exec string for the machine's default shell: cmd
// takes it verbatim; a PowerShell DefaultShell gets it run through cmd so
// quoting and exit codes stay cmd's either way.
func (c *Conn) remoteLine(line string) string {
	if c.psShell {
		return "cmd /c '" + line + "'; exit $LASTEXITCODE"
	}
	return line
}

func utf16LE(s string) []byte {
	u := utf16.Encode([]rune(s))
	b := make([]byte, 2*len(u))
	for i, c := range u {
		b[2*i], b[2*i+1] = byte(c), byte(c>>8)
	}
	return b
}

// windowsWrapper is the constant script every command on a Windows
// machine runs under. It reads ONE line from stdin — base64 of a JSON
// {nonce, dir, env, args} — leaving the rest of stdin for the command,
// sets UTF-8 output, applies the environment, reports the pid with the
// same marker the POSIX preamble prints, then starts cmd.exe and exits
// with its code. The child's arguments come from system.CmdArgs, the one
// rule for running a command line through cmd.exe.
const windowsWrapper = `$ProgressPreference='SilentlyContinue'
$ErrorActionPreference='Stop'
[Console]::OutputEncoding=New-Object System.Text.UTF8Encoding($false)
$line=''
while(($ch=[Console]::In.Read()) -ge 0){if($ch -eq 10){break};$line+=[char]$ch}
$job=[Text.Encoding]::UTF8.GetString([Convert]::FromBase64String($line))|ConvertFrom-Json
if($job.env){foreach($p in $job.env.PSObject.Properties){[Environment]::SetEnvironmentVariable($p.Name,$p.Value,'Process')}}
$dir=$job.dir
if($dir -eq '' -or $dir -eq '~'){$dir=$env:USERPROFILE}elseif($dir.StartsWith('~/') -or $dir.StartsWith('~\')){$dir=Join-Path $env:USERPROFILE $dir.Substring(2)}
if(-not(Test-Path -LiteralPath $dir -PathType Container)){exit 125}
$m=[char]30
[Console]::Out.Write($m.ToString()+$job.nonce+':'+$PID+$m.ToString()+[char]10)
$psi=[Diagnostics.ProcessStartInfo]::new()
$psi.FileName='cmd.exe'
$psi.Arguments=$job.args
$psi.UseShellExecute=$false
$psi.WorkingDirectory=$dir
$proc=[Diagnostics.Process]::Start($psi)
$proc.WaitForExit()
exit $proc.ExitCode
`
