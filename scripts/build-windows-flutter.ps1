[CmdletBinding()]
param(
    [string]$Flutter = 'D:\software\flutter\bin\flutter.bat',
    [switch]$Install,
    [string]$InstallDir = (Join-Path $env:ProgramFiles 'ltmesh\gui'),
    [switch]$NoShortcut,
    [switch]$InstallOnly
)
$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
$project = Join-Path $root 'windows-gui-flutter'
$release = Join-Path $project 'build\windows\x64\runner\Release'

function Test-Admin {
    $principal = New-Object Security.Principal.WindowsPrincipal([Security.Principal.WindowsIdentity]::GetCurrent())
    return $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
}

if (-not $InstallOnly) {
    # Build as the current (normally non-elevated) user. Do not run Flutter
    # elevated: it writes cache files under the SDK that a normal user may
    # then be unable to update.
    # flutter build does not accept --project-dir; run with the project as cwd.
    Push-Location $project
    try {
        & $Flutter build windows --release
        if ($LASTEXITCODE -ne 0) { throw "Flutter Windows build failed: $LASTEXITCODE" }
    } finally {
        Pop-Location
    }
    Write-Host "built $release\ltmesh_gui.exe"
}

if ($Install -and -not $InstallOnly) {
    if (-not (Test-Admin)) {
        # Install needs administrator rights (Program Files, Start Menu). Run the
        # install-only step elevated; the build above already ran unprivileged.
        $args = @('-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', $PSCommandPath, '-InstallOnly', '-InstallDir', $InstallDir)
        if ($NoShortcut) { $args += '-NoShortcut' }
        $proc = Start-Process -FilePath 'powershell.exe' -Verb RunAs -ArgumentList $args -Wait -PassThru
        if ($proc.ExitCode -ne 0) { throw "elevated install failed: $($proc.ExitCode)" }
    } else {
        $InstallOnly = $true
    }
}

if ($InstallOnly) {
    if (-not (Test-Admin)) { throw 'install requires administrator rights' }
    if (-not (Test-Path (Join-Path $release 'ltmesh_gui.exe'))) { throw "build output not found: $release (run without -InstallOnly first)" }
    # Copy the full release folder: exe, flutter_windows.dll and data\ (app.so,
    # icudtl.dat, flutter_assets). The old app.so must be replaced, so stop a
    # running ltmesh_gui.exe first.
    $running = Get-Process ltmesh_gui -ErrorAction SilentlyContinue
    if ($running) {
        Write-Host 'stopping running ltmesh_gui.exe before install'
        $running | Stop-Process -Force -ErrorAction SilentlyContinue
        Start-Sleep -Milliseconds 800
    }
    New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null
    $target = Join-Path $InstallDir 'ltmesh_gui.exe'
    if (Test-Path $target) { Remove-Item -Force $target }
    Copy-Item -Force (Join-Path $release 'ltmesh_gui.exe') $target
    Copy-Item -Force (Join-Path $release 'flutter_windows.dll') $InstallDir
    $data = Join-Path $InstallDir 'data'
    if (Test-Path $data) { Remove-Item -Recurse -Force $data }
    Copy-Item -Recurse -Force (Join-Path $release 'data') $data
    Write-Host "installed to $InstallDir"

    if (-not $NoShortcut) {
        try {
            $programs = [Environment]::GetFolderPath('Programs')
            if ($programs) {
                $shell = New-Object -ComObject WScript.Shell
                $shortcut = $shell.CreateShortcut((Join-Path $programs 'LTMesh.lnk'))
                $shortcut.TargetPath = $target
                $shortcut.WorkingDirectory = $InstallDir
                $shortcut.IconLocation = $target + ',0'
                $shortcut.Description = 'LTMesh P2P overlay client'
                $shortcut.Save()
                Write-Host "updated Start Menu shortcut: LTMesh.lnk -> $target"
            }
        } catch { Write-Host "could not create Start Menu shortcut: $($_.Exception.Message)" }
    }
}
