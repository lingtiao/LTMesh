[CmdletBinding()]
param(
    [string]$InstallDir = (Join-Path $env:ProgramFiles 'ltmesh'),
    [string]$ConfigDir = (Join-Path $env:ProgramData 'ltmesh'),
    [string]$StateDir = (Join-Path $env:ProgramData 'ltmesh\state'),
    [string]$WintunDll = '',
    [switch]$NoStartupTask,
    [switch]$StartNow
)
$ErrorActionPreference = 'Stop'
$principal = New-Object Security.Principal.WindowsPrincipal([Security.Principal.WindowsIdentity]::GetCurrent())
if (-not $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    throw 'Install ltmesh from an elevated (Administrator) PowerShell. TUN/Wintun and the logon task require administrator rights.'
}
$source = $PSScriptRoot
foreach ($name in @('ltmeshd.exe', 'ltmesh-server.exe', 'ltmesh-relay.exe', 'ltmesh-control.exe')) {
    if (-not (Test-Path (Join-Path $source "bin\$name"))) { throw "release payload is incomplete: missing bin\$name" }
}
New-Item -ItemType Directory -Force -Path $InstallDir, $ConfigDir, $StateDir, (Join-Path $StateDir 'logs'), (Join-Path $InstallDir 'docs') | Out-Null

# The state directory holds identity, management token, logs and settings. It
# is restricted to Administrators and SYSTEM rather than default Users access.
& icacls $StateDir /inheritance:r /grant:r '*S-1-5-32-544:(OI)(CI)F' '*S-1-5-18:(OI)(CI)F' | Out-Null
if ($LASTEXITCODE -ne 0) { throw 'could not restrict management state directory permissions' }

Copy-Item -Force (Join-Path $source 'bin\*.exe') $InstallDir
foreach ($doc in @('README.md', 'LICENSE', 'THIRD_PARTY_NOTICES.md')) {
    if (Test-Path (Join-Path $source $doc)) { Copy-Item -Force (Join-Path $source $doc) (Join-Path $InstallDir $doc) }
}
if (Test-Path (Join-Path $source 'docs')) {
    Copy-Item -Recurse -Force (Join-Path $source 'docs\*') (Join-Path $InstallDir 'docs')
}
if (Test-Path (Join-Path $source 'gui\ltmesh_gui.exe')) {
    if (Test-Path (Join-Path $InstallDir 'gui')) { Remove-Item -Recurse -Force (Join-Path $InstallDir 'gui') }
    Copy-Item -Recurse -Force (Join-Path $source 'gui') (Join-Path $InstallDir 'gui')
}
Copy-Item -Force (Join-Path $source 'uninstall.ps1') (Join-Path $InstallDir 'uninstall.ps1')
if (Test-Path (Join-Path $source 'ltmesh-networks.ps1')) {
    Copy-Item -Force (Join-Path $source 'ltmesh-networks.ps1') (Join-Path $InstallDir 'ltmesh-networks.ps1')
}
if (Test-Path (Join-Path $source 'ltmesh-hidden.vbs')) {
    Copy-Item -Force (Join-Path $source 'ltmesh-hidden.vbs') (Join-Path $InstallDir 'ltmesh-hidden.vbs')
}
if (Test-Path (Join-Path $source 'config.example.json')) {
    Copy-Item -Force (Join-Path $source 'config.example.json') (Join-Path $ConfigDir 'config.example.json') -ErrorAction SilentlyContinue
}

$identity = Join-Path $StateDir 'identity.json'
if (-not (Test-Path $identity)) {
    $publicKey = & (Join-Path $InstallDir 'ltmeshd.exe') --identity $identity --print-key
    if ($LASTEXITCODE -ne 0) { throw 'could not create the initial identity' }
    Write-Host "Created identity public key: $publicKey"
}
if ($WintunDll -ne '') {
    $settings = @{ wintun_dll = $WintunDll } | ConvertTo-Json
    Set-Content -Path (Join-Path $StateDir 'settings.json') -Value $settings -Encoding ascii
}

$taskName = 'ltmesh Management'
$arguments = '--manage --manage-api-only --manage-auto-restart --config "' + (Join-Path $ConfigDir 'config.json') + '" --identity "' + $identity + '" --manage-state-dir "' + $StateDir + '" --manage-addr 127.0.0.1:7781 --manage-log-file "' + (Join-Path $StateDir 'logs\ltmeshd.log') + '"'
if (-not $NoStartupTask) {
    $action = New-ScheduledTaskAction -Execute (Join-Path $env:SystemRoot 'System32\wscript.exe') -Argument ('"' + (Join-Path $InstallDir 'ltmesh-hidden.vbs') + '" ' + $arguments) -WorkingDirectory $InstallDir
    $trigger = New-ScheduledTaskTrigger -AtLogOn
    $taskPrincipal = New-ScheduledTaskPrincipal -UserId "$env:USERDOMAIN\$env:USERNAME" -LogonType Interactive -RunLevel Highest
    $taskSettings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -StartWhenAvailable -ExecutionTimeLimit ([TimeSpan]::Zero)
    Register-ScheduledTask -TaskName $taskName -Action $action -Trigger $trigger -Principal $taskPrincipal -Settings $taskSettings -Force | Out-Null
    Write-Host "Registered elevated logon task: $taskName"
}
try {
    $programs = [Environment]::GetFolderPath('Programs')
    if ($programs) {
        $oldUrl = Join-Path $programs 'ltmesh Management.url'
        Remove-Item -Force -ErrorAction SilentlyContinue $oldUrl
        # Prefer the Flutter desktop GUI when installed; fall back to the legacy C# GUI.
        $flutterGui = Join-Path $InstallDir 'gui\ltmesh_gui.exe'
        $legacyGui = Join-Path $InstallDir 'LTMeshGui.exe'
        $gui = $null
        $guiDir = $null
        if (Test-Path $flutterGui) {
            $gui = $flutterGui
            $guiDir = Join-Path $InstallDir 'gui'
        } elseif (Test-Path $legacyGui) {
            $gui = $legacyGui
            $guiDir = $InstallDir
        }
        if ($gui) {
            $shell = New-Object -ComObject WScript.Shell
            $shortcut = $shell.CreateShortcut((Join-Path $programs 'LTMesh.lnk'))
            $shortcut.TargetPath = $gui
            $shortcut.WorkingDirectory = $guiDir
            $shortcut.IconLocation = $gui + ',0'
            $shortcut.Description = 'LTMesh P2P overlay client'
            $shortcut.Save()
        }
    }
} catch { Write-Host "could not create Start Menu shortcut: $($_.Exception.Message)" }

if ($StartNow) {
    if ($NoStartupTask) {
        Start-Process -FilePath (Join-Path $InstallDir 'ltmeshd.exe') -ArgumentList $arguments -WorkingDirectory $InstallDir -WindowStyle Hidden
    } else {
        Start-ScheduledTask -TaskName $taskName
    }
}

Write-Host "ltmesh installed to $InstallDir"
Write-Host "Config directory: $ConfigDir (config.json is created/saved by the management UI; example: config.example.json)"
Write-Host "State/identity/token/log directory: $StateDir (restricted to Administrators/SYSTEM)"
Write-Host "Management UI: http://127.0.0.1:7781/  Token: $(Join-Path $StateDir 'management.token')"
Write-Host 'Wintun DLL is NOT bundled. Supply your own wintun.dll and set its path in the UI settings, or pass -WintunDll <path>.'
Write-Host 'No native Windows service/tray is implemented; the elevated logon task runs the management server/core.'
