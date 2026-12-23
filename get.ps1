# Installs carbon on Windows, in PowerShell (no admin rights needed):
#   irm https://raw.githubusercontent.com/tejus-devstree/carbon/HEAD/get.ps1 | iex
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
[Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

$arch = if ($env:PROCESSOR_ARCHITECTURE -eq 'ARM64') { 'arm64' } else { 'amd64' }
$name = "carbon-windows-$arch.exe"
# not .../latest/download: those links can lag behind a new release
# (GitHub redirects this page to .../tag/<version>; its API has a low hourly limit)
$res = [Net.WebRequest]::Create('https://github.com/tejus-devstree/carbon/releases/latest').GetResponse()
$version = $res.ResponseUri.Segments[-1]
$res.Close()
if ($version -notmatch '^v\d+\.\d+\.\d+$') { throw "could not find the latest release (got '$version')" }
$from = "https://github.com/tejus-devstree/carbon/releases/download/$version"
$dir = Join-Path $env:LOCALAPPDATA 'Programs\carbon'
$exe = Join-Path $dir 'carbon.exe'
$tmp = Join-Path $dir 'carbon-download.exe'
New-Item -ItemType Directory -Force $dir | Out-Null

Invoke-WebRequest -UseBasicParsing "$from/$name" -OutFile $tmp
$sums = Join-Path $dir 'SHA256SUMS'
Invoke-WebRequest -UseBasicParsing "$from/SHA256SUMS" -OutFile $sums
$line = Get-Content $sums | Where-Object { $_ -match "\s$([regex]::Escape($name))$" }
$want = if ($line) { ($line -split '\s+')[0] } else { '' }
$have = (Get-FileHash $tmp -Algorithm SHA256).Hash
Remove-Item $sums
if ($want -ne $have) { Remove-Item $tmp; throw "checksum of $name does not match: not installed" }
Move-Item -Force $tmp $exe

$path = [Environment]::GetEnvironmentVariable('Path', 'User')
if (($path -split ';') -notcontains $dir) {
    [Environment]::SetEnvironmentVariable('Path', (@($path, $dir) | Where-Object { $_ }) -join ';', 'User')
}
if (($env:Path -split ';') -notcontains $dir) { $env:Path += ";$dir" }
Write-Host "installed $(& $exe --version) to $exe"
Write-Host 'Other terminals that are already open need a restart to find it.'
