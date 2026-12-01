#requires -Version 5.1
<#
Prepares the Windows native helpers used by subtitle auto-calibration:
alass.exe, ffmpeg.exe and ffprobe.exe.

The binaries are downloaded from upstream projects, verified (when a SHA256 is
provided) and copied next to javdbserver.exe. FFmpeg is the LGPL build from
BtbN/FFmpeg-Builds so the packaged app stays LGPL-only.

Usage:
  pwsh tools/native/build_windows.ps1 [-OutDir <dir>]

Environment pins (optional but recommended in CI):
  ALASS_SHA256, FFMPEG_SHA256
#>
[CmdletBinding()]
param(
    [string]$OutDir = "",
    [string]$WorkDir = "",
    [string]$AlassVersion = "2.0.0",
    [string]$AlassUrl = "",
    [string]$FFmpegUrl = "https://github.com/BtbN/FFmpeg-Builds/releases/download/autobuild-2026-11-30-12-45/ffmpeg-n8.1.3-1018-g945159fc5b-win64-lgpl-8.1.zip",
    [string]$AlassSha256 = $(if ($env:ALASS_SHA256) { $env:ALASS_SHA256 } else { "e81a72f97f592910e909a2352d6b8c0de0801c51ac1383bad4ebf3f2ecdd2fd8" }),
    [string]$FFmpegSha256 = $(if ($env:FFMPEG_SHA256) { $env:FFMPEG_SHA256 } else { "a38f0e8a61686838186ac51e7b81afe3e23a5950b5e9346b38114689da8e02bc" })
)

$ErrorActionPreference = "Stop"
$ProgressPreference = "SilentlyContinue"
Set-StrictMode -Version Latest

$Root = (Resolve-Path (Join-Path $PSScriptRoot "..\..")).Path
if (-not $OutDir) { $OutDir = Join-Path $Root "build\native\windows" }
if (-not $WorkDir) { $WorkDir = Join-Path $PSScriptRoot ".build-windows" }
if (-not $AlassUrl) {
    $AlassUrl = "https://github.com/kaegi/alass/releases/download/v$AlassVersion/alass-windows64.zip"
}

New-Item -ItemType Directory -Force -Path $OutDir, $WorkDir | Out-Null

function Get-VerifiedArchive {
    param([string]$Url, [string]$Dest, [string]$ExpectedSha256)

    if (-not (Test-Path -LiteralPath $Dest)) {
        Write-Host "==> downloading $Url"
        Invoke-WebRequest -Uri $Url -OutFile $Dest -UseBasicParsing
    }
    $hash = (Get-FileHash -Algorithm SHA256 -LiteralPath $Dest).Hash.ToLowerInvariant()
    if ($ExpectedSha256) {
        if ($hash -ne $ExpectedSha256.ToLowerInvariant()) {
            throw "SHA256 mismatch for $Dest (expected $ExpectedSha256, got $hash)"
        }
        Write-Host "==> sha256 ok: $hash"
    }
    else {
        Write-Warning "SHA256 not pinned for $Dest; computed $hash"
    }
}

function Expand-Fresh {
    param([string]$Zip, [string]$Dest)

    if (Test-Path -LiteralPath $Dest) { Remove-Item -LiteralPath $Dest -Recurse -Force }
    New-Item -ItemType Directory -Force -Path $Dest | Out-Null
    Expand-Archive -LiteralPath $Zip -DestinationPath $Dest -Force
}

function Find-Tool {
    param([string]$Dir, [string]$Name)

    $item = Get-ChildItem -LiteralPath $Dir -Recurse -File -Filter $Name |
        Select-Object -First 1
    if (-not $item) { throw "$Name not found under $Dir" }
    return $item.FullName
}

$alassZip = Join-Path $WorkDir "alass-windows64.zip"
$ffmpegZip = Join-Path $WorkDir "ffmpeg-lgpl-win64.zip"
Get-VerifiedArchive -Url $AlassUrl -Dest $alassZip -ExpectedSha256 $AlassSha256
Get-VerifiedArchive -Url $FFmpegUrl -Dest $ffmpegZip -ExpectedSha256 $FFmpegSha256

$alassDir = Join-Path $WorkDir "alass"
$ffmpegDir = Join-Path $WorkDir "ffmpeg"
Expand-Fresh -Zip $alassZip -Dest $alassDir
Expand-Fresh -Zip $ffmpegZip -Dest $ffmpegDir

$sources = @{
    "alass.exe"   = Find-Tool -Dir $alassDir -Name "alass-cli.exe"
    "ffmpeg.exe"  = Find-Tool -Dir $ffmpegDir -Name "ffmpeg.exe"
    "ffprobe.exe" = Find-Tool -Dir $ffmpegDir -Name "ffprobe.exe"
}
foreach ($name in $sources.Keys) {
    Copy-Item -LiteralPath $sources[$name] -Destination (Join-Path $OutDir $name) -Force
}

$noticesDest = Join-Path $OutDir "notices"
if (Test-Path -LiteralPath $noticesDest) { Remove-Item -LiteralPath $noticesDest -Recurse -Force }
Copy-Item -LiteralPath (Join-Path $Root "third_party\notices") -Destination $noticesDest -Recurse -Force

$versionInfo = @(
    "alass $AlassVersion",
    "source: $AlassUrl",
    "ffmpeg (LGPL): $FFmpegUrl"
) -join [Environment]::NewLine
Set-Content -LiteralPath (Join-Path $OutDir "NATIVE-TOOLS.txt") -Value $versionInfo -Encoding UTF8

Write-Host "==> smoke test"
& (Join-Path $OutDir "alass.exe") --version
if ($LASTEXITCODE -ne 0) { throw "alass.exe --version failed with exit code $LASTEXITCODE" }
$ffmpegVersion = & (Join-Path $OutDir "ffmpeg.exe") -version 2>&1 | Select-Object -First 1
if ($LASTEXITCODE -ne 0) { throw "ffmpeg.exe -version failed with exit code $LASTEXITCODE" }
Write-Host $ffmpegVersion

Write-Host "==> done: $OutDir"
Get-ChildItem -LiteralPath $OutDir -File | Format-Table Name, Length -AutoSize