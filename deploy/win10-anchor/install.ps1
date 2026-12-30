param(
    [string]$Root = "",
    [string]$Worktree = "",
    [switch]$NoBuild,
    [switch]$SkipTasks
)
$ErrorActionPreference = "Stop"
if ([string]::IsNullOrWhiteSpace($Root)) {
    $Root = (Resolve-Path (Join-Path $PSScriptRoot "..\..")).Path
}
$runtime = Join-Path $Root "var\win10-host"
$binDir = Join-Path $runtime "bin"
$certsDir = Join-Path $runtime "certs"
$logsDir = Join-Path $runtime "logs"
$skillsSrc = Join-Path $runtime "skills-src"
$shotsDir = Join-Path $runtime "screenshots"
New-Item -ItemType Directory -Force -Path $binDir, $certsDir, $logsDir, $skillsSrc, $shotsDir | Out-Null
if (-not $NoBuild) {
    if ([string]::IsNullOrWhiteSpace($Worktree)) {
        $Worktree = $Root
    }
    & go -C $Worktree build -o (Join-Path $binDir "touchpointd.exe") ./cmd/touchpointd
    if ($LASTEXITCODE -ne 0) { throw "build touchpointd failed" }
    & go -C $Worktree build -o (Join-Path $binDir "agentos-mcp-desktop.exe") ./cmd/agentos-mcp-desktop
    if ($LASTEXITCODE -ne 0) { throw "build agentos-mcp-desktop failed" }
}
Copy-Item -Force (Join-Path $PSScriptRoot "touchpoint.json") (Join-Path $runtime "touchpoint.json")
$skillNames = @("desktop_sense", "desktop_input")
foreach ($name in $skillNames) {
    $dst = Join-Path $skillsSrc $name
    New-Item -ItemType Directory -Force -Path $dst | Out-Null
    Copy-Item -Recurse -Force (Join-Path $PSScriptRoot "skills\$name\*") $dst
}
if ($SkipTasks) {
    Write-Output "installed runtime under $runtime"
    exit 0
}
$rootFull = (Resolve-Path $Root).Path
$user = "$env:USERDOMAIN\$env:USERNAME"
$principal = New-ScheduledTaskPrincipal -UserId $user -LogonType Interactive -RunLevel Limited
$trigger = New-ScheduledTaskTrigger -AtLogOn -User $user
$settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -ExecutionTimeLimit ([TimeSpan]::Zero) -RestartCount 3 -RestartInterval (New-TimeSpan -Minutes 1)
$mcpAction = New-ScheduledTaskAction -Execute (Join-Path $binDir "agentos-mcp-desktop.exe") -Argument "-config var/win10-host/touchpoint.json -addr 127.0.0.1:18087" -WorkingDirectory $rootFull
$tpAction = New-ScheduledTaskAction -Execute (Join-Path $binDir "touchpointd.exe") -Argument "-config var/win10-host/touchpoint.json" -WorkingDirectory $rootFull
Register-ScheduledTask -TaskName "AgentOS-Win10DesktopMCP" -Action $mcpAction -Trigger $trigger -Principal $principal -Settings $settings -Force | Out-Null
Register-ScheduledTask -TaskName "AgentOS-Win10Touchpoint" -Action $tpAction -Trigger $trigger -Principal $principal -Settings $settings -Force | Out-Null
Write-Output "registered tasks AgentOS-Win10DesktopMCP and AgentOS-Win10Touchpoint under $user (RunLevel Limited, Interactive)"
