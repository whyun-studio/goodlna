# Builds goodlna.exe (tray) and goodlna-cli.exe into dist\, with the icon and
# version info embedded. Used by CI and for local builds:
#
#   pwsh scripts/build.ps1                 # version from main.go
#   pwsh scripts/build.ps1 -Version 0.4.0
param(
  [string]$Version = '',
  [string]$OutDir = 'dist'
)
$ErrorActionPreference = 'Stop'
Set-Location (Split-Path $PSScriptRoot -Parent)

if (-not $Version) {
  $m = Select-String -Path main.go -Pattern '^var version = "(.+)"'
  $Version = $m.Matches[0].Groups[1].Value
}
if ($Version -notmatch '^\d+\.\d+\.\d+$') { throw "version must be X.Y.Z, got '$Version'" }
New-Item -ItemType Directory -Force $OutDir | Out-Null

# Icon, version info and manifest (DPI awareness, visual styles) as a .syso
# that "go build" links into package main. Generated, never committed.
go run github.com/tc-hib/go-winres@v0.3.3 simply --arch amd64 --manifest gui `
  --icon assets/icon.ico --product-name GooDLNA --file-description GooDLNA `
  --product-version "$Version.0" --file-version "$Version.0" --copyright 'Copyright (c) whyun'
if ($LASTEXITCODE) { throw 'go-winres failed' }

try {
  $env:GOOS = 'windows'; $env:GOARCH = 'amd64'
  $ld = "-s -w -X main.version=$Version"
  go build -trimpath -ldflags "$ld -H windowsgui -X main.guiBuild=true" -o "$OutDir/goodlna.exe" .
  if ($LASTEXITCODE) { throw 'building goodlna.exe failed' }
  go build -trimpath -ldflags $ld -o "$OutDir/goodlna-cli.exe" .
  if ($LASTEXITCODE) { throw 'building goodlna-cli.exe failed' }
} finally {
  Remove-Item rsrc_windows_*.syso -ErrorAction SilentlyContinue
}
Get-ChildItem "$OutDir/*.exe" | ForEach-Object { '{0}  {1:N0} KB' -f $_.Name, ($_.Length / 1KB) }
