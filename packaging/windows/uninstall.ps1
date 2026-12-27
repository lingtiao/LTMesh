[CmdletBinding()]
param(
    [string]$InstallDir = (Join-Path $env:ProgramFiles 'ltmesh'),
    [string]$ConfigDir = (Join-Path $env:ProgramData 'ltmesh'),
    [string]$StateDir = (Join-Path $env:ProgramData 'ltmesh\state'),
    [switch]$Purge
)
$ErrorActionPreference = 'Stop'
$principal = New-Object Security.Principal.WindowsPrincipal([Security.Principal.WindowsIdentity]::GetCurrent())
if (-not $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    throw 'Uninstall ltmesh from an elevated (Administrator) PowerShell.'
}
$taskName = 'ltmesh Management'
# Try graceful core stop first so TUN/routes/adapter cleanup runs before the
# manager process is stopped.
$tokenFile = Join-Path $StateDir 'management.token'
if (Test-Path $tokenFile) {
    try {
        $token = (Get-Content -Raw $tokenFile).Trim()
        $headers = @{ Authorization = "Bearer $token"; 'X-LTmesh-CSRF' = '1'; 'X-LTmesh-Confirm' = 'true' }
        Invoke-RestMethod -Method Post -Uri 'http://127.0.0.1:7781/api/core/stop' -Headers $headers -TimeoutSec 10 | Out-Null
        Start-Sleep -Milliseconds 500
    } catch {
        Write-Host "Could not stop the core through the local API: $($_.Exception.Message)"
    }
}
if (Get-ScheduledTask -TaskName $taskName -ErrorAction SilentlyContinue) {
    Stop-ScheduledTask -TaskName $taskName -ErrorAction SilentlyContinue
    Unregister-ScheduledTask -TaskName $taskName -Confirm:$false
}
# Stop and unregister every multi-network instance task ("ltmesh Management (<net>)").
Get-ScheduledTask -TaskName 'ltmesh Management (*)' -ErrorAction SilentlyContinue | ForEach-Object {
    Stop-ScheduledTask -TaskName $_.TaskName -ErrorAction SilentlyContinue
    Unregister-ScheduledTask -TaskName $_.TaskName -Confirm:$false -ErrorAction SilentlyContinue
}
Get-CimInstance Win32_Process -Filter "Name='ltmeshd.exe'" -ErrorAction SilentlyContinue |
    Where-Object { $_.CommandLine -and $_.CommandLine.Contains($StateDir) } |
    ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }
foreach ($name in @('ltmeshd.exe', 'ltmesh-server.exe', 'ltmesh-relay.exe', 'ltmesh-control.exe', 'README.md', 'LICENSE', 'THIRD_PARTY_NOTICES.md', 'uninstall.ps1', 'ltmesh-networks.ps1', 'LTMeshGui.exe')) {
    Remove-Item -Force -ErrorAction SilentlyContinue (Join-Path $InstallDir $name)
}
Remove-Item -Recurse -Force -ErrorAction SilentlyContinue (Join-Path $InstallDir 'docs')
Remove-Item -Recurse -Force -ErrorAction SilentlyContinue (Join-Path $InstallDir 'gui')
try {
    $programs = [Environment]::GetFolderPath('Programs')
    if ($programs) { Remove-Item -Force -ErrorAction SilentlyContinue (Join-Path $programs 'ltmesh Management.url') }
} catch { }
if ($Purge) {
    Remove-Item -Recurse -Force -ErrorAction SilentlyContinue $ConfigDir, $StateDir, (Join-Path $ConfigDir 'networks'), (Join-Path $ConfigDir 'networks-state')
    Write-Host 'Removed ltmesh binaries, logon tasks, and configuration/state (purge).'
} else {
    Write-Host "Removed ltmesh binaries and logon task. Preserved configuration/state: $ConfigDir, $StateDir"
    Write-Host 'Use -Purge to remove those directories as well. The supplied wintun.dll was never installed by this package and was not touched.'
}
