<#
.SYNOPSIS
    Static file server that mimics a github.com release layout, for testing
    the installers without touching GitHub.

.DESCRIPTION
    Serves $Root over http://localhost:$Port/ with GET and HEAD only. The
    URL path maps to a file under $Root; missing files, directories, and
    paths that escape $Root get 404, other methods get 405. One line per
    request is appended to $LogFile as
    "<ISO-8601 time> <METHOD> <path> <status> <bytes>".

    Expected tree under $Root (see scripts/install.sh and install.ps1):

        install.ps1                              installer script
        install.sh                               installer script
        repos/jahrulnr/NusaShell/releases        JSON array of releases
        jahrulnr/NusaShell/releases/latest/download/   Core release assets
        jahrulnr/NusaShell/releases/download/desktop-v<ver>/  Desktop assets

    Usage:
        $env:NUSASHELL_RELEASE_MIRROR = 'http://localhost:8080'
        irm http://localhost:8080/install.ps1 | iex
#>
[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)][string]$Root,
    [int]$Port = 8080,
    [string]$LogFile = (Join-Path $Root 'mirror.log')
)

$ErrorActionPreference = 'Stop'
$rootFull = [IO.Path]::GetFullPath($Root)
if (-not (Test-Path -LiteralPath $rootFull -PathType Container)) {
    throw "release-mirror: root not found: $rootFull"
}

$listener = New-Object System.Net.HttpListener
$listener.Prefixes.Add("http://localhost:$Port/")
try {
    $listener.Start()
} catch {
    $listener.Close()
    throw "release-mirror: cannot listen on http://localhost:$Port/ — $($_.Exception.Message)"
}
Write-Host "release-mirror: serving $rootFull on http://localhost:$Port/ (log: $LogFile)"

function ContentTypeFor([string]$Path) {
    if ($Path.StartsWith('/repos/')) { return 'application/json' }
    if ($Path.EndsWith('.ps1') -or $Path.EndsWith('.sh')) { return 'text/plain; charset=utf-8' }
    return 'application/octet-stream'
}

try {
    while ($listener.IsListening) {
        $ctx = $listener.GetContext()
        $req = $ctx.Request
        $res = $ctx.Response
        $method = $req.HttpMethod
        $path = [uri]::UnescapeDataString($req.Url.AbsolutePath)
        $status = 200
        $bytes = 0
        $file = $null

        if ($method -ne 'GET' -and $method -ne 'HEAD') {
            $status = 405
        } else {
            $rel = $path.TrimStart('/')
            $candidate = [IO.Path]::GetFullPath((Join-Path $rootFull $rel))
            $inside = $candidate.Equals($rootFull, [StringComparison]::OrdinalIgnoreCase) -or
                $candidate.StartsWith($rootFull + [IO.Path]::DirectorySeparatorChar, [StringComparison]::OrdinalIgnoreCase)
            if ($inside -and (Test-Path -LiteralPath $candidate -PathType Leaf)) {
                $file = $candidate
            } else {
                $status = 404
            }
        }

        if ($null -ne $file) {
            $length = (Get-Item -LiteralPath $file).Length
            $res.ContentType = ContentTypeFor $path
            $res.ContentLength64 = $length
            if ($method -eq 'GET') {
                $stream = [IO.File]::OpenRead($file)
                $stream.CopyTo($res.OutputStream)
                $stream.Close()
            }
            $bytes = $length
        } else {
            $res.StatusCode = $status
            $bytes = 0
        }
        $res.Close()

        $line = '{0} {1} {2} {3} {4}' -f ([DateTime]::UtcNow.ToString('o')), $method, $path, $status, $bytes
        Add-Content -LiteralPath $LogFile -Value $line -Encoding utf8
    }
} finally {
    $listener.Stop()
    $listener.Close()
}
