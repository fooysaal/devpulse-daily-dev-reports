# Install devpulse and run its setup.
#   irm https://raw.githubusercontent.com/fooysaal/devpulse-daily-dev-reports/main/install.ps1 | iex
# With values from your manager:
#   & ([scriptblock]::Create((irm .../install.ps1))) -Name 'Your Name' -Token TOKEN -Server http://<manager-ip>:7777
param([string]$Name, [string]$Token, [string]$Server)
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'

$repo = 'fooysaal/devpulse-daily-dev-reports'
$api = "https://api.github.com/repos/$repo/releases"
$version = if ($env:DEVPULSE_VERSION) { $env:DEVPULSE_VERSION } else {
    try { (Invoke-RestMethod "$api/latest").tag_name } catch { (Invoke-RestMethod "${api}?per_page=1")[0].tag_name }
}
if (-not $version) { throw "devpulse: no release found at github.com/$repo" }

$arch = if ($env:PROCESSOR_ARCHITECTURE -eq 'ARM64') { 'arm64' } else { 'amd64' }
$asset = "devpulse-windows-$arch.exe"
$base = "https://github.com/$repo/releases/download/$version"
$dir = Join-Path $env:LOCALAPPDATA 'devpulse'
$exe = Join-Path $dir 'devpulse.exe'
$download = "$exe.download"
$checksums = Join-Path $dir 'checksums.txt'
New-Item -ItemType Directory -Force -Path $dir | Out-Null

Write-Host "Downloading devpulse $version (windows/$arch)..."
Invoke-WebRequest "$base/$asset" -OutFile $download -UseBasicParsing
Invoke-WebRequest "$base/checksums.txt" -OutFile $checksums -UseBasicParsing

$line = Get-Content $checksums | Where-Object { $_ -match " $([regex]::Escape($asset))$" } | Select-Object -First 1
$expected = if ($line) { ($line -split '\s+')[0] } else { '' }
$actual = (Get-FileHash $download -Algorithm SHA256).Hash.ToLower()
Remove-Item $checksums
if (-not $expected -or $expected -ne $actual) {
    Remove-Item $download
    throw 'devpulse: checksum mismatch, not installing'
}
# Windows locks a running exe but lets it be renamed, so move the old one aside; stopping the dashboard lets setup restart it on the new binary.
$old = "$exe.old"
try { schtasks /end /tn devpulse-serve 2>$null | Out-Null } catch {}
Remove-Item $old -Force -ErrorAction SilentlyContinue
if (Test-Path $exe) { Move-Item -Force $exe $old }
Move-Item -Force $download $exe

$userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
if (($userPath -split ';') -notcontains $dir) {
    [Environment]::SetEnvironmentVariable('Path', "$userPath;$dir", 'User')
    $env:Path += ";$dir"
}
Write-Host "Installed $exe`n"

$setupArgs = @('setup')
if ($Name) { $setupArgs += @('-name', $Name) }
if ($Token) { $setupArgs += @('-token', $Token) }
if ($Server) { $setupArgs += @('-server', $Server) }
& $exe @setupArgs
