[CmdletBinding()]
param(
    [Parameter(Position = 0)][string]$Command = 'help',
    [Parameter(Position = 1)][string]$Net,
    [Parameter(Position = 2)][string]$ConfigPath,
    [string]$InstallDir = (Join-Path $env:ProgramFiles 'ltmesh'),
    [string]$ConfigRoot = (Join-Path $env:ProgramData 'ltmesh\networks'),
    [string]$StateRoot = (Join-Path $env:ProgramData 'ltmesh\networks-state'),
    [int]$ManagePortBase = 7790,
    [string]$WintunDll = '',
    [switch]$NoStartupTask,
    [switch]$StartNow
)

# Manage multiple LTMesh network instances on one Windows host.
#
# Each network instance is an independent ltmeshd.exe process with its own:
#   - config      <ConfigRoot>\<net>.json
#   - identity    <StateRoot>\<net>\identity.json
#   - state/token <StateRoot>\<net>\ (management token, logs, settings)
#   - TUN adapter (the "tun" field inside the config, e.g. ltmesh0/ltmesh1)
#   - management UI/API 127.0.0.1:<port>
#   - elevated logon task "ltmesh Management (<net>)"
#
# This script never edits the single-instance config.json managed by the
# installer. Requires an elevated (Administrator) PowerShell for TUN/Wintun.

$ErrorActionPreference = 'Stop'

function Assert-Admin {
    $principal = New-Object Security.Principal.WindowsPrincipal([Security.Principal.WindowsIdentity]::GetCurrent())
    if (-not $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
        throw 'Run from an elevated (Administrator) PowerShell: TUN/Wintun and logon tasks require administrator rights.'
    }
}

function Assert-NetName([string]$name) {
    if ($name -notmatch '^[A-Za-z0-9_-]+$') {
        throw "invalid network name: $name (allowed: letters, digits, _ -)"
    }
}

function Get-TaskName([string]$name) { "ltmesh Management ($name)" }
function Stop-ProcessForState([string]$stateDir) {
    Get-CimInstance Win32_Process -Filter "Name='ltmeshd.exe'" -ErrorAction SilentlyContinue |
        Where-Object { $_.CommandLine -and $_.CommandLine.Contains($stateDir) } |
        ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }
}
function Get-NetDir([string]$name) { Join-Path $ConfigRoot $name }
function Get-StateDir([string]$name) { Join-Path $StateRoot $name }

function Get-LtmeshExe {
    $exe = Join-Path $InstallDir 'ltmeshd.exe'
    if (-not (Test-Path $exe)) { throw "ltmeshd.exe not found: $exe (run the ltmesh installer first)" }
    return $exe
}

function NextManagePort {
    $port = $ManagePortBase
    while ($true) {
        $used = $false
        foreach ($f in Get-ChildItem -Path $ConfigRoot -Directory -ErrorAction SilentlyContinue) {
            $portFile = Join-Path $f.FullName "$($f.Name).port"
            if (Test-Path $portFile) {
                if ((Get-Content $portFile -Raw).Trim() -eq "$port") { $used = $true; break }
            }
        }
        if (-not $used) { return $port }
        $port++
    }
}

function Show-Help {
    @'
usage: ltmesh-networks.ps1 <command> [args]

  add <net> <config.json>   create and start a network instance
  remove <net>              stop and delete a network instance
  remove-primary            stop and delete the primary network instance
  list                      list networks, state and management address
  start|stop|restart <net>  control one network instance
  startall|stopall          control all network instances
  status <net>              show task state and management address

Options: -InstallDir, -ConfigRoot, -StateRoot, -ManagePortBase, -WintunDll,
-NoStartupTask, -StartNow.

Examples:
  ltmesh-networks.ps1 add net2 C:\work\net2-config.json
  ltmesh-networks.ps1 list
  ltmesh-networks.ps1 stop net2
'@
}

function Cmd-Add {
    if (-not $Net -or -not $ConfigPath) { throw 'usage: ltmesh-networks.ps1 add <net> <config.json>' }
    Assert-Admin; Assert-NetName $Net
    $exe = Get-LtmeshExe
    if (-not (Test-Path $ConfigPath)) { throw "config not found: $ConfigPath" }
    $netDir = Get-NetDir $Net
    if (Test-Path (Join-Path $netDir "$Net.json")) { throw "network already exists: $Net" }
    New-Item -ItemType Directory -Force -Path $netDir, (Get-StateDir $Net), (Join-Path (Get-StateDir $Net) 'logs') | Out-Null
    $stateDir = Get-StateDir $Net
    & icacls $stateDir /inheritance:r /grant:r '*S-1-5-32-544:(OI)(CI)F' '*S-1-5-18:(OI)(CI)F' | Out-Null
    if ($LASTEXITCODE -ne 0) { throw 'could not restrict network state directory permissions' }

    $identity = Join-Path $stateDir 'identity.json'
    if (-not (Test-Path $identity)) {
        $publicKey = & $exe --identity $identity --print-key
        if ($LASTEXITCODE -ne 0) { throw 'could not create the network identity' }
        Write-Host "Created identity public key: $publicKey"
    }
    Copy-Item -Force $ConfigPath (Join-Path $netDir "$Net.json")
    $port = NextManagePort
    Set-Content -Path (Join-Path $netDir "$Net.port") -Value "$port" -Encoding ascii
    if ($WintunDll -ne '') {
        $settings = @{ wintun_dll = $WintunDll } | ConvertTo-Json
        Set-Content -Path (Join-Path $stateDir 'settings.json') -Value $settings -Encoding ascii
    }

    $arguments = '--manage --manage-api-only --manage-auto-restart --config "' + (Join-Path $netDir "$Net.json") + '" --identity "' + $identity + '" --manage-state-dir "' + $stateDir + '" --manage-addr 127.0.0.1:' + $port + ' --manage-log-file "' + (Join-Path $stateDir 'logs\ltmeshd.log') + '"'
    if (-not $NoStartupTask) {
        $action = New-ScheduledTaskAction -Execute (Join-Path $env:SystemRoot 'System32\wscript.exe') -Argument ('"' + (Join-Path $InstallDir 'ltmesh-hidden.vbs') + '" ' + $arguments) -WorkingDirectory $InstallDir
        $trigger = New-ScheduledTaskTrigger -AtLogOn
        $taskPrincipal = New-ScheduledTaskPrincipal -UserId "$env:USERDOMAIN\$env:USERNAME" -LogonType Interactive -RunLevel Highest
        $taskSettings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -StartWhenAvailable -ExecutionTimeLimit ([TimeSpan]::Zero)
        Register-ScheduledTask -TaskName (Get-TaskName $Net) -Action $action -Trigger $trigger -Principal $taskPrincipal -Settings $taskSettings -Force | Out-Null
        Write-Host "Registered elevated logon task: $(Get-TaskName $Net)"
    }
    if ($StartNow) {
        if ($NoStartupTask) { Start-Process -FilePath $exe -ArgumentList $arguments -WorkingDirectory $InstallDir -WindowStyle Hidden }
        else { Start-ScheduledTask -TaskName (Get-TaskName $Net) }
    }
    Write-Host "Added network $Net (management: http://127.0.0.1:$port/)"
    Write-Host "  config:   $(Join-Path $netDir "$Net.json")"
    Write-Host "  identity: $identity"
    Write-Host "  token:    $(Join-Path $stateDir 'management.token')"
}

function Cmd-RemovePrimary {
    Assert-Admin
    $primaryRoot = Split-Path -Parent $ConfigRoot
    $primaryConfig = Join-Path $primaryRoot 'config.json'
    $primaryState = Join-Path $primaryRoot 'state'
    $taskName = 'ltmesh Management'
    if (Get-ScheduledTask -TaskName $taskName -ErrorAction SilentlyContinue) {
        Stop-ScheduledTask -TaskName $taskName -ErrorAction SilentlyContinue
        Unregister-ScheduledTask -TaskName $taskName -Confirm:$false -ErrorAction SilentlyContinue
    }
    Get-CimInstance Win32_Process -Filter "Name='ltmeshd.exe'" -ErrorAction SilentlyContinue |
        Where-Object { $_.CommandLine -and $_.CommandLine.Contains($primaryState) } |
        ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }
    Start-Sleep -Milliseconds 500
    Remove-Item -Force $primaryConfig -ErrorAction SilentlyContinue
    Remove-Item -Recurse -Force $primaryState -ErrorAction SilentlyContinue
    Write-Host 'Removed primary network instance (config/state/identity/task deleted).'
}

function Cmd-Remove {
    if (-not $Net) { throw 'usage: ltmesh-networks.ps1 remove <net>' }
    Assert-Admin; Assert-NetName $Net
    $taskName = Get-TaskName $Net
    if (Get-ScheduledTask -TaskName $taskName -ErrorAction SilentlyContinue) {
        Stop-ScheduledTask -TaskName $taskName -ErrorAction SilentlyContinue
        Unregister-ScheduledTask -TaskName $taskName -Confirm:$false -ErrorAction SilentlyContinue
    }
    Stop-ProcessForState (Get-StateDir $Net)
    Remove-Item -Recurse -Force (Get-NetDir $Net) -ErrorAction SilentlyContinue
    Remove-Item -Recurse -Force (Get-StateDir $Net) -ErrorAction SilentlyContinue
    Write-Host "Removed network $Net (config/state/identity deleted; logon task unregistered)"
}

function Cmd-List {
    if (-not (Test-Path $ConfigRoot)) { Write-Host 'no networks configured'; return }
    '{0,-20} {1,-10} {2}' -f 'NETWORK', 'STATE', 'MANAGE' | Write-Host
    foreach ($f in Get-ChildItem -Path $ConfigRoot -Directory -ErrorAction SilentlyContinue) {
        $name = $f.Name
        $portFile = Join-Path (Get-NetDir $name) "$name.port"
        $addr = if (Test-Path $portFile) { "127.0.0.1:$((Get-Content $portFile -Raw).Trim())" } else { 'unknown' }
        $state = 'stopped'
        $task = Get-ScheduledTask -TaskName (Get-TaskName $name) -ErrorAction SilentlyContinue
        if ($task -and $task.State -eq 'Running') { $state = 'running' }
        '{0,-20} {1,-10} {2}' -f $name, $state, $addr | Write-Host
    }
}

function Cmd-Single([string]$action) {
    if (-not $Net) { throw "usage: ltmesh-networks.ps1 $action <net>" }
    Assert-Admin; Assert-NetName $Net
    $taskName = Get-TaskName $Net
    if (-not (Get-ScheduledTask -TaskName $taskName -ErrorAction SilentlyContinue)) { throw "no logon task for network: $Net" }
    switch ($action) {
        'start' { Start-ScheduledTask -TaskName $taskName }
        'stop' { Stop-ScheduledTask -TaskName $taskName; Stop-ProcessForState (Get-StateDir $Net) }
        'restart' { Stop-ScheduledTask -TaskName $taskName -ErrorAction SilentlyContinue; Stop-ProcessForState (Get-StateDir $Net); Start-ScheduledTask -TaskName $taskName }
    }
    Write-Host "${action} ${Net}: $(Get-TaskName $Net)"
}

function Cmd-All([string]$action) {
    Assert-Admin
    foreach ($f in Get-ChildItem -Path $ConfigRoot -Directory -ErrorAction SilentlyContinue) {
        $Net = $f.Name
        $taskName = Get-TaskName $Net
        if (-not (Get-ScheduledTask -TaskName $taskName -ErrorAction SilentlyContinue)) { continue }
        switch ($action) {
            'startall' { Start-ScheduledTask -TaskName $taskName }
            'stopall' { Stop-ScheduledTask -TaskName $taskName; Stop-ProcessForState (Get-StateDir $Net) }
        }
        Write-Host "$action $Net"
    }
}

function Cmd-Status {
    if (-not $Net) { throw 'usage: ltmesh-networks.ps1 status <net>' }
    $portFile = Join-Path (Get-NetDir $Net) "$Net.port"
    $addr = if (Test-Path $portFile) { "127.0.0.1:$((Get-Content $portFile -Raw).Trim())" } else { 'unknown' }
    $task = Get-ScheduledTask -TaskName (Get-TaskName $Net) -ErrorAction SilentlyContinue
    Write-Host "network: $Net"
    Write-Host "task:    $(if ($task) { $task.State } else { 'not registered' })"
    Write-Host "manage:  http://${addr}/"
}

switch ($Command.ToLower()) {
    'add' { Cmd-Add }
    'remove' { Cmd-Remove }
    'remove-primary' { Cmd-RemovePrimary }
    'list' { Cmd-List }
    'start' { Cmd-Single 'start' }
    'stop' { Cmd-Single 'stop' }
    'restart' { Cmd-Single 'restart' }
    'startall' { Cmd-All 'startall' }
    'stopall' { Cmd-All 'stopall' }
    'status' { Cmd-Status }
    default { Show-Help }
}
