# Packages dist\goodlna.exe + goodlna-cli.exe and a pinned mpv build into an
# MSIX for the Microsoft Store. The package is unsigned: the Store signs it
# with the publisher certificate on submission. (To sideload it for testing,
# sign it with a certificate whose subject equals the manifest Publisher.)
#
#   pwsh scripts/build.ps1 -Version 0.1.0
#   pwsh scripts/package-msix.ps1 -Version 0.1.0
param(
  [Parameter(Mandatory)][string]$Version,
  [string]$DistDir = 'dist'
)
$ErrorActionPreference = 'Stop'
Set-Location (Split-Path $PSScriptRoot -Parent)
if ($Version -notmatch '^\d+\.\d+\.\d+$') { throw "version must be X.Y.Z, got '$Version'" }

# Pinned mpv (shinchiro/mpv-winbuild-cmake, baseline x86_64, mpv commit
# bcde6b93cc). When updating, change all of these and the commit in
# THIRD-PARTY-NOTICES.md and packaging/licenses/mpv/.
$mpvUrl = 'https://github.com/shinchiro/mpv-winbuild-cmake/releases/download/20261111/mpv-x86_64-20261111-git-bcde6b93cc.7z'
$mpvSha256 = 'f259b5fd4b5c395617c948a4fadcdf55bba1c5282fb7c13e88626b3f71072baf'

foreach ($f in 'goodlna.exe', 'goodlna-cli.exe') {
  if (-not (Test-Path "$DistDir/$f")) { throw "$DistDir/$f missing: run scripts/build.ps1 first" }
}

# mpv: download once into dist\mpv-download, verify, extract.
$dl = Join-Path $DistDir 'mpv-download'
New-Item -ItemType Directory -Force $dl | Out-Null
$archive = Join-Path $dl 'mpv.7z'
if (-not (Test-Path $archive) -or (Get-FileHash $archive -Algorithm SHA256).Hash -ne $mpvSha256) {
  Write-Host "downloading $mpvUrl"
  Invoke-WebRequest $mpvUrl -OutFile $archive -UseBasicParsing
}
$hash = (Get-FileHash $archive -Algorithm SHA256).Hash
if ($hash -ne $mpvSha256) { throw "mpv sha256 mismatch: got $hash" }
$mpvX = Join-Path $dl 'x'
Remove-Item -Recurse -Force $mpvX -ErrorAction SilentlyContinue
New-Item -ItemType Directory -Force $mpvX | Out-Null
& "$env:SystemRoot\System32\tar.exe" -xf $archive -C $mpvX mpv.exe
if ($LASTEXITCODE) { throw 'extracting mpv failed' }

# Stage the package layout.
$stage = Join-Path $DistDir 'msix'
Remove-Item -Recurse -Force $stage -ErrorAction SilentlyContinue
New-Item -ItemType Directory -Force "$stage/Assets", "$stage/mpv", "$stage/licenses" | Out-Null
Copy-Item "$DistDir/goodlna.exe", "$DistDir/goodlna-cli.exe", LICENSE, THIRD-PARTY-NOTICES.md $stage
Copy-Item "$mpvX/mpv.exe" "$stage/mpv/"
Copy-Item -Recurse packaging/licenses/mpv "$stage/licenses/"
# Only the unqualified logos: the targetsize variants need a resources.pri.
Get-ChildItem assets/store/*.png | Where-Object Name -notmatch 'targetsize' | Copy-Item -Destination "$stage/Assets"
$manifest = (Get-Content packaging/AppxManifest.xml -Raw -Encoding UTF8).Replace('{{VERSION}}', "$Version.0")
[IO.File]::WriteAllText((Resolve-Path $stage).Path + '\AppxManifest.xml', $manifest, (New-Object Text.UTF8Encoding $false))

# makeappx from the newest Windows SDK.
$makeappx = Get-ChildItem "${env:ProgramFiles(x86)}\Windows Kits\10\bin\*\x64\makeappx.exe" -ErrorAction SilentlyContinue |
  Sort-Object FullName -Descending | Select-Object -First 1
if (-not $makeappx) { throw 'makeappx.exe not found: install the Windows SDK' }
$out = Join-Path $DistDir "GooDLNA_$($Version).0_x64.msix"
& $makeappx.FullName pack /o /h SHA256 /d $stage /p $out
if ($LASTEXITCODE) { throw 'makeappx failed' }
Write-Host "wrote $out"
