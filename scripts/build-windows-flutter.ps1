[CmdletBinding()]
param([string]$Flutter = 'D:\software\flutter\bin\flutter.bat')
$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
$project = Join-Path $root 'windows-gui-flutter'
& $Flutter build windows --release --project-dir $project
if ($LASTEXITCODE -ne 0) { throw "Flutter Windows build failed: $LASTEXITCODE" }
Write-Host "built $project\build\windows\x64\runner\Release\ltmesh_gui.exe"
