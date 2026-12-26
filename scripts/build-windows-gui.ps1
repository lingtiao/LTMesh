[CmdletBinding()]
param(
    [string]$Source = (Join-Path (Split-Path -Parent $PSScriptRoot) 'windows-gui\LTMeshGui.cs'),
    [string]$Manifest = (Join-Path (Split-Path -Parent $PSScriptRoot) 'windows-gui\app.manifest'),
    [string]$Icon = (Join-Path (Split-Path -Parent $PSScriptRoot) 'windows-gui\ltmesh.ico'),
    [string]$OutFile = (Join-Path (Split-Path -Parent $PSScriptRoot) 'windows-gui\LTMeshGui.exe')
)
$ErrorActionPreference = 'Stop'
$csc = Join-Path $env:WINDIR 'Microsoft.NET\Framework64\v4.0.30319\csc.exe'
if (-not (Test-Path $csc)) { throw "csc.exe not found: $csc" }
$outDir = Split-Path -Parent $OutFile
if ($outDir -and -not (Test-Path $outDir)) { New-Item -ItemType Directory -Force -Path $outDir | Out-Null }
& $csc /nologo /target:winexe /platform:anycpu "/out:$OutFile" "/win32manifest:$Manifest" "/win32icon:$Icon" `
  /r:System.Windows.Forms.dll /r:System.Drawing.dll /r:System.Web.Extensions.dll /r:System.Core.dll $Source
if ($LASTEXITCODE -ne 0) { throw "LTMeshGui compile failed: $LASTEXITCODE" }
Write-Host "built $OutFile"
