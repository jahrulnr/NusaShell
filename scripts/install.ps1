<#
.SYNOPSIS
    NusaShell installer for Windows.

.DESCRIPTION
    Downloads the latest NusaShell release binaries for this machine —
    the CLI and nusashellw.exe, the windowless launcher the logon task
    runs — verifies them against the published SHA256SUMS, then runs the
    CLI's `serve install`, which copies both to
    %LOCALAPPDATA%\NusaShell\bin, puts that folder on your user PATH,
    registers a hidden logon task, and adds a Start Menu entry that opens
    the WebUI.

    Quick install (latest release):
        irm https://raw.githubusercontent.com/jahrulnr/NusaShell/master/scripts/install.ps1 | iex

    On Windows x64 with an interactive desktop session the installer offers
    NusaShell Desktop after Core finishes — the NSIS .exe, installed
    per-user without elevation. -Desktop and -NoDesktop choose explicitly.
    `irm | iex` cannot pass parameters; for automation use:
        & ([scriptblock]::Create((irm https://raw.githubusercontent.com/jahrulnr/NusaShell/master/scripts/install.ps1))) -Desktop

    Binary only, no scheduled task:
        powershell -ExecutionPolicy Bypass -File install.ps1 -NoService

    Without the question about importing NusaMation data:
        powershell -ExecutionPolicy Bypass -File install.ps1 -NoMigrate

    Uninstall (keeps config and data):
        powershell -ExecutionPolicy Bypass -File install.ps1 -Uninstall

    NUSASHELL_RELEASE_MIRROR=<base URL> points every download and the releases API at a server laid out like github.com, for testing with scripts/release-mirror.ps1.
#>
[CmdletBinding()]
param(
    [string]$Version,
    [switch]$NoService,
    [switch]$NoMigrate,
    [switch]$Uninstall,
    [switch]$Desktop,
    [switch]$NoDesktop
)

$ErrorActionPreference = 'Stop'
[Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12

# $IsWindows is $null on Windows PowerShell 5.1, so only throw when it is
# explicitly $false (PowerShell Core on non-Windows).
if ($IsWindows -eq $false) {
    throw 'install.ps1 supports Windows only; on Linux run: curl -fsSL https://raw.githubusercontent.com/jahrulnr/NusaShell/master/scripts/install.sh | bash'
}
if ($Desktop -and $NoDesktop) {
    throw 'use only one of -Desktop or -NoDesktop'
}

$repo = 'jahrulnr/NusaShell'
$mirror = $env:NUSASHELL_RELEASE_MIRROR
$githubUrl = 'https://github.com'
$githubApiUrl = 'https://api.github.com'
if (-not [string]::IsNullOrWhiteSpace($mirror)) {
    $githubUrl = $mirror
    $githubApiUrl = $mirror
}
$taskName = 'nusashell'
$installDir = Join-Path $env:LOCALAPPDATA 'NusaShell\bin'
$binary = Join-Path $installDir 'nusashell.exe'
$configDir = Join-Path $env:APPDATA 'nusashell'
$dataDir = Join-Path $env:LOCALAPPDATA 'nusashell'
$shortcut = Join-Path $env:APPDATA 'Microsoft\Windows\Start Menu\Programs\NusaShell.url'

function Get-ReleaseUrl([string]$Asset) {
    if ([string]::IsNullOrWhiteSpace($Version) -or $Version -eq 'latest') {
        "$githubUrl/$repo/releases/latest/download/$Asset"
    } else {
        # CI tags bare semver (0.1.0), no v prefix.
        $tag = $Version.TrimStart('v')
        "$githubUrl/$repo/releases/download/$tag/$Asset"
    }
}

# Newest desktop-vX.Y.Z release version, or $null when the releases API
# cannot be read or lists no Desktop release.
function Resolve-DesktopRelease {
    $api = "$githubApiUrl/repos/$repo/releases?per_page=100"
    try {
        $releases = Invoke-WebRequest -Uri $api -UseBasicParsing |
            Select-Object -ExpandProperty Content | ConvertFrom-Json
    } catch {
        return $null
    }
    $best = $null
    foreach ($release in @($releases)) {
        $tag = [string]$release.tag_name
        if ($tag -match '^desktop-v(\d+)\.(\d+)\.(\d+)$') {
            $v = [version]("{0}.{1}.{2}" -f $Matches[1], $Matches[2], $Matches[3])
            if ($null -eq $best -or $v -gt $best) { $best = $v }
        }
    }
    if ($null -eq $best) { return $null }
    return $best.ToString()
}

# Wait until the installed image accepts a writer — a running .exe is
# locked against overwrite, and Task Scheduler lets go of it a moment
# after the task ends.
function Wait-Installable([string]$Path) {
    for ($i = 0; $i -lt 60; $i++) {
        if (-not (Test-Path -LiteralPath $Path)) { return }
        try {
            $probe = [IO.File]::Open($Path, 'Open', 'ReadWrite', 'None')
            $probe.Close()
            return
        } catch {
            Start-Sleep -Milliseconds 250
        }
    }
    throw "$Path is still in use by a running process - close it and re-run"
}

# Take $installDir out of the user's own PATH, as `nusashell uninstall` does.
# Entries are read unexpanded, so the others keep their %NAME% references.
function Remove-FromUserPath {
    $key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment', $true)
    if ($null -eq $key) { return }
    try {
        $list = $key.GetValue('Path', $null, [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
        if ($list -isnot [string]) { return }
        $entries = $list.Split(';')
        $kept = @($entries | Where-Object {
            [Environment]::ExpandEnvironmentVariables($_).Trim().Trim('"').TrimEnd('\', '/') -ne $installDir
        })
        if ($kept.Count -eq $entries.Count) { return }
        if ($kept.Count -eq 0) {
            $key.DeleteValue('Path')
        } else {
            $key.SetValue('Path', ($kept -join ';'), $key.GetValueKind('Path'))
        }
    } finally {
        $key.Close()
    }
    # Clearing a variable that does not exist changes nothing but tells
    # running programs to read the environment again.
    [Environment]::SetEnvironmentVariable('NUSASHELL_PATH_REFRESH', $null, 'User')
    Write-Host "Removed $installDir from your PATH"
}

if ($Uninstall) {
    # schtasks reports a task that is not running or not there on stderr,
    # which Windows PowerShell 5.1 turns into a terminating error under Stop.
    $ErrorActionPreference = 'Continue'
    schtasks /End /TN $taskName 2>$null | Out-Null
    schtasks /Delete /TN $taskName /F 2>$null | Out-Null
    if ($LASTEXITCODE -eq 0) { Write-Host "Removed scheduled task '$taskName'." }
    $ErrorActionPreference = 'Stop'
    Wait-Installable $binary
    if (Test-Path -LiteralPath $binary) {
        Remove-Item -LiteralPath $binary -Force
        Write-Host "Removed $binary"
    }
    # Stale images parked by an earlier self-uninstall go too.
    Remove-Item -Path "$binary.old-*" -Force -ErrorAction SilentlyContinue
    Remove-Item -LiteralPath $shortcut -Force -ErrorAction SilentlyContinue
    Remove-FromUserPath
    Write-Host "Kept config $configDir"
    Write-Host "Kept data   $dataDir"
    Write-Host 'Delete them manually to purge.'
    # return instead of exit: exit would terminate the caller's session
    # when the script is invoked with & or piped through iex.
    return
}

# A 32-bit PowerShell host on ARM64 reports x86 — ARCHITEW6432 names the
# real machine arch then.
$procArch = $env:PROCESSOR_ARCHITEW6432
if ([string]::IsNullOrWhiteSpace($procArch)) {
    $procArch = $env:PROCESSOR_ARCHITECTURE
}
if ([string]::IsNullOrWhiteSpace($procArch)) {
    $procArch = [System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString()
}
# PROCESSOR_ARCHITECTURE says AMD64/ARM64; OSArchitecture says X64/Arm64.
switch ($procArch.ToUpperInvariant()) {
    { $_ -in 'AMD64', 'X64' } { $arch = 'amd64'; break }
    { $_ -in 'ARM64' }        { $arch = 'arm64'; break }
    default { throw "unsupported architecture: $procArch" }
}

$isX64 = $arch -eq 'amd64'
$desktopVersion = $null
$desktopInstall = $false

# -Desktop is an explicit request: every precondition is checked up front
# so an impossible install fails before Core is touched.
if ($Desktop) {
    if (-not $isX64) {
        throw '-Desktop: Desktop has no Windows x64 build for this machine'
    }
    $session = $env:SESSIONNAME
    if (-not ($session -eq 'Console' -or $session -like 'RDP-*')) {
        throw '-Desktop needs an interactive desktop session (SESSIONNAME is not Console or RDP-*)'
    }
    $desktopVersion = Resolve-DesktopRelease
    if (-not $desktopVersion) {
        throw '-Desktop: no NusaShell Desktop release is published'
    }
    $desktopInstall = $true
}

$assetName = "nusashell-windows-$arch.exe"
$tmp = Join-Path $env:TEMP ("nusashell-" + [guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $tmp | Out-Null
try {
    $binUrl = Get-ReleaseUrl $assetName
    $sumUrl = Get-ReleaseUrl 'SHA256SUMS'
    Write-Host "nusashell install: downloading $assetName"
    Invoke-WebRequest -Uri $binUrl -OutFile (Join-Path $tmp $assetName) -UseBasicParsing
    Invoke-WebRequest -Uri $sumUrl -OutFile (Join-Path $tmp 'SHA256SUMS') -UseBasicParsing

    $expected = Get-Content (Join-Path $tmp 'SHA256SUMS') |
        Where-Object { ($_ -split '\s+')[-1] -eq $assetName } |
        ForEach-Object { ($_ -split '\s+')[0] } |
        Select-Object -First 1
    if (-not $expected) { throw "no checksum found for $assetName in SHA256SUMS" }
    $actual = (Get-FileHash (Join-Path $tmp $assetName) -Algorithm SHA256).Hash
    if ($actual -ne $expected) { throw "checksum mismatch for $assetName" }
    Write-Host 'nusashell install: checksum verified (SHA-256)'

    # serve install needs the launcher beside the CLI: the logon task runs
    # nusashellw.exe, which starts the server without a console window.
    # --no-service installs skip it.
    if (-not $NoService) {
        $launcherAsset = "nusashellw-windows-$arch.exe"
        $launcherPath = Join-Path $tmp 'nusashellw.exe'
        Write-Host "nusashell install: downloading $launcherAsset"
        Invoke-WebRequest -Uri (Get-ReleaseUrl $launcherAsset) -OutFile $launcherPath -UseBasicParsing
        $expectedLauncher = Get-Content (Join-Path $tmp 'SHA256SUMS') |
            Where-Object { ($_ -split '\s+')[-1] -eq $launcherAsset } |
            ForEach-Object { ($_ -split '\s+')[0] } |
            Select-Object -First 1
        if (-not $expectedLauncher) { throw "no checksum found for $launcherAsset in SHA256SUMS" }
        $actualLauncher = (Get-FileHash $launcherPath -Algorithm SHA256).Hash
        if ($actualLauncher -ne $expectedLauncher) { throw "checksum mismatch for $launcherAsset" }
        Write-Host 'nusashell install: launcher checksum verified (SHA-256)'
    }

    # The downloaded binary installs itself: serve install copies it to
    # %LOCALAPPDATA%\NusaShell\bin, registers the logon task, and writes
    # the Start Menu entry. A running task is stopped there, the same
    # way install.sh works on Linux.
    $installArgs = @('serve', 'install')
    if ($NoService) { $installArgs += '--no-service' }
    if ($NoMigrate) { $installArgs += '--no-migrate' }
    # serve install puts the folder on PATH for new terminals. This one, where
    # `irm | iex` runs in the caller's session, gets it here.
    if (($env:Path -split ';').TrimEnd('\') -notcontains $installDir) { $env:Path += ";$installDir" }
    & (Join-Path $tmp $assetName) @installArgs
    if ($LASTEXITCODE -ne 0) { throw "serve install exited with code $LASTEXITCODE" }
}
finally {
    Remove-Item -LiteralPath $tmp -Recurse -Force -ErrorAction SilentlyContinue
}

# jq is a small program agents use to read JSON files. winget is on current
# Windows and puts it on PATH; without winget, a terminal, or a yes, nothing
# happens, and NusaShell works without it.
if (-not (Get-Command jq -ErrorAction SilentlyContinue) -and (Get-Command winget -ErrorAction SilentlyContinue) -and
    ($env:SESSIONNAME -eq 'Console' -or $env:SESSIONNAME -like 'RDP-*') -and -not [Console]::IsInputRedirected) {
    $jqAnswer = ''
    do {
        Write-Host 'Agents read JSON files faster with jq, which this PC does not have. Install it with winget? [y/n, default: y]: ' -NoNewline
        $jqAnswer = [Console]::ReadLine()
    } while ($null -ne $jqAnswer -and $jqAnswer -notin '', 'y', 'yes', 'n', 'no')
    if ($null -ne $jqAnswer -and $jqAnswer -in '', 'y', 'yes') {
        # winget writes progress to stderr, which Windows PowerShell 5.1
        # turns into a terminating error under Stop.
        $ErrorActionPreference = 'Continue'
        winget install --id jqlang.jq --exact --source winget --scope user --silent --disable-interactivity --accept-package-agreements --accept-source-agreements
        $jqExit = $LASTEXITCODE
        $ErrorActionPreference = 'Stop'
        if ($jqExit -ne 0) {
            Write-Warning 'nusashell install: could not install jq. NusaShell works without it; to try again: winget install jqlang.jq'
        }
    }
}

# -NoDesktop already forced Core only; -Desktop forced the install above.
# With neither switch, offer Desktop only on Windows x64 in an interactive
# desktop session with a terminal and a published Desktop release.
if (-not $Desktop -and -not $NoDesktop -and $isX64) {
    $offerVersion = Resolve-DesktopRelease
    if ($offerVersion) {
        $desktopSession = ($env:SESSIONNAME -eq 'Console' -or $env:SESSIONNAME -like 'RDP-*')
        $desktopTerminal = -not [Console]::IsInputRedirected
        if ($desktopSession -and $desktopTerminal) {
            $answered = $false
            while (-not $answered) {
                Write-Host 'Do you want desktop app? [y/n, default: y]: ' -NoNewline
                $answer = [Console]::ReadLine()
                if ($null -eq $answer) { break }
                switch ($answer) {
                    { $_ -in '', 'y', 'Y', 'yes', 'Yes' } { $desktopInstall = $true; $desktopVersion = $offerVersion; $answered = $true }
                    { $_ -in 'n', 'N', 'no', 'No' } { $answered = $true }
                    default { Write-Host 'Please answer y or n.' }
                }
            }
        } elseif (-not $desktopSession -or -not $desktopTerminal) {
            Write-Host 'NusaShell Desktop skipped (no desktop session or no terminal). Re-run with -Desktop when one is available.'
        }
    }
}

if ($desktopInstall) {
    $exeName = "NusaShell-Desktop-$desktopVersion-win-x64.exe"
    $assetBase = "$githubUrl/$repo/releases/download/desktop-v$desktopVersion"
    $dtmp = Join-Path $env:TEMP ("nusashell-desktop-" + [guid]::NewGuid().ToString('N'))
    New-Item -ItemType Directory -Path $dtmp | Out-Null
    try {
        Write-Host "nusashell install: downloading $exeName"
        Invoke-WebRequest -Uri "$assetBase/$exeName" -OutFile (Join-Path $dtmp $exeName) -UseBasicParsing
        Invoke-WebRequest -Uri "$assetBase/SHA256SUMS" -OutFile (Join-Path $dtmp 'SHA256SUMS') -UseBasicParsing

        $expected = Get-Content (Join-Path $dtmp 'SHA256SUMS') |
            Where-Object { ($_ -split '\s+')[-1] -eq $exeName } |
            ForEach-Object { ($_ -split '\s+')[0] } |
            Select-Object -First 1
        if (-not $expected) { throw "no checksum found for $exeName in SHA256SUMS" }
        $actual = (Get-FileHash (Join-Path $dtmp $exeName) -Algorithm SHA256).Hash
        if ($actual -ne $expected) { throw "checksum mismatch for $exeName" }
        Write-Host 'nusashell install: checksum verified (SHA-256)'

        # electron-builder's NSIS target defaults to a per-user install, so
        # /S needs no elevation. Start-Process -Wait holds the temp dir
        # until the installer exits — & returns immediately for a
        # GUI-subsystem exe and the cleanup would race it.
        $p = Start-Process -FilePath (Join-Path $dtmp $exeName) -ArgumentList '/S' -Wait -PassThru
        if ($p.ExitCode -ne 0) { throw "installer exited with code $($p.ExitCode)" }
        Write-Host "NusaShell Desktop $desktopVersion installed."
        & $binary serve shortcut
        if ($LASTEXITCODE -ne 0) {
            Write-Warning 'nusashell install: could not update the launcher entry; run: nusashell serve shortcut'
        }
    } catch {
        Write-Host 'NusaShell Core is installed; Desktop was not. Re-run with -NoDesktop to skip it.'
        throw "Desktop install failed: $($_.Exception.Message)"
    } finally {
        Remove-Item -LiteralPath $dtmp -Recurse -Force -ErrorAction SilentlyContinue
    }
}

Write-Host ''
Write-Host 'NusaShell is installed.'
Write-Host "  binary: $binary"
Write-Host '  command: nusashell (in any new terminal)'
Write-Host "  data:   $dataDir"
if (-not $NoService) {
    Write-Host "  task:   $taskName (logon autostart)"
    Write-Host '  stop:   schtasks /End /TN nusashell'
    Write-Host '  start:  schtasks /Run /TN nusashell'
    Write-Host '  uninstall: nusashell uninstall'
}
