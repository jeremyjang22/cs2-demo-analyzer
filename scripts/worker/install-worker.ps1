<#
.SYNOPSIS
Installs demo-worker on this PC, started at every login, or removes it - for
production, or with -Environment staging for staging alongside it.

.DESCRIPTION
Builds demo-worker from this checkout into %LOCALAPPDATA%\cs2-demo-worker and
registers a scheduled task that starts it when you log in. Run it again after
pulling to install the new version: it stops the running worker first (a job
in progress goes back to the queue and is picked up again within two
minutes).

The worker reads DATABASE_URL and R2_* from packages\api\.env, the pro
catalogue from packages\web\src\pros.json and the radar files from
assets\radar - all in this checkout, read where they are, so a pull is
picked up without reinstalling for everything but the code.

It has no window. Its log is a file a day in
%LOCALAPPDATA%\cs2-demo-worker\logs. See docs/demo-worker.md.

-Environment staging installs a second, separate worker for the staging
site: its own task (cs2-demo-worker-staging), folder, logs and scratch, with
settings from packages\api\.env.staging. Each one installs, updates and
uninstalls without touching the other. It refuses settings that point at the
other environment's database or bucket, and database or R2 variables set in
the Windows environment, which would override the file for both workers.

.EXAMPLE
.\scripts\worker\install-worker.ps1

.EXAMPLE
.\scripts\worker\install-worker.ps1 -Uninstall

.EXAMPLE
.\scripts\worker\install-worker.ps1 -Environment staging -EnvFile C:\path\to\packages\api\.env.staging
#>
param(
    # Remove the task and the installed binary. The logs are left.
    [switch]$Uninstall,
    # The settings file, when it is not this checkout's packages\api\.env
    # (or .env.staging, for staging).
    [string]$EnvFile = "",
    # Which site's uploads this worker processes. Each has its own task.
    [ValidateSet("production", "staging")]
    [string]$Environment = "production"
)

$ErrorActionPreference = "Stop"
# Production keeps the names it always had, so an existing install is
# updated in place rather than joined by a second production worker.
$Suffix = if ($Environment -eq "staging") { "-staging" } else { "" }
$Other = if ($Environment -eq "staging") { "production" } else { "staging" }
$OtherSuffix = if ($Other -eq "staging") { "-staging" } else { "" }
$TaskName = "cs2-demo-worker$Suffix"
$Home_ = Join-Path $env:LOCALAPPDATA "cs2-demo-worker$Suffix"
$Exe = Join-Path $Home_ "demo-worker.exe"
$Logs = Join-Path $Home_ "logs"
# Its own scratch too. The worker no longer shares job folders across
# databases, but a folder each makes a crashed run's leftovers easy to place.
$Scratch = Join-Path ([IO.Path]::GetTempPath()) "cs2-demo-worker$Suffix"
$Repo = (Resolve-Path (Join-Path $PSScriptRoot "..\..")).Path
$Packages = Join-Path $Repo "packages"
$DefaultEnv = @{
    production = Join-Path $Packages "api\.env"
    staging    = Join-Path $Packages "api\.env.staging"
}
$Watched = @("DATABASE_URL", "R2_ACCOUNT_ID", "R2_ACCESS_KEY_ID", "R2_SECRET_ACCESS_KEY", "R2_BUCKET")

# KEY=value lines, as the worker's own envfile package reads them: comments
# and blanks skipped, one layer of quotes taken off the value.
function Read-Settings([string]$Path) {
    $settings = @{}
    foreach ($line in Get-Content -LiteralPath $Path) {
        $line = $line.Trim()
        if ($line -eq "" -or $line.StartsWith("#")) { continue }
        $eq = $line.IndexOf("=")
        if ($eq -lt 1) { continue }
        $key = $line.Substring(0, $eq).Trim()
        if ($key.StartsWith("export ")) { $key = $key.Substring(7).Trim() }
        $value = $line.Substring($eq + 1).Trim()
        if ($value.Length -ge 2 -and ($value[0] -eq '"' -or $value[0] -eq "'") -and $value[-1] -eq $value[0]) {
            $value = $value.Substring(1, $value.Length - 2)
        }
        $settings[$key] = $value
    }
    $settings
}

# The settings file a task was installed with, from its -env argument.
function Get-TaskEnvFile([string]$Name) {
    $task = Get-ScheduledTask -TaskName $Name -ErrorAction SilentlyContinue
    if (-not $task) { return $null }
    if ($task.Actions[0].Arguments -match '-env "([^"]+)"') { return $Matches[1] }
    $null
}

function Stop-Worker {
    $task = Get-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue
    if ($task -and $task.State -eq "Running") {
        Stop-ScheduledTask -TaskName $TaskName
    }
    # Stop-ScheduledTask ends the process it started; wait for the exe to be
    # free, since a running one cannot be overwritten on Windows.
    for ($i = 0; $i -lt 20; $i++) {
        $running = Get-Process -Name "demo-worker" -ErrorAction SilentlyContinue |
            Where-Object { $_.Path -eq $Exe }
        if (-not $running) { return }
        Start-Sleep -Milliseconds 500
    }
    throw "demo-worker is still running from $Exe; stop it in Task Manager and try again"
}

if ($Uninstall) {
    Stop-Worker
    Unregister-ScheduledTask -TaskName $TaskName -Confirm:$false -ErrorAction SilentlyContinue
    Remove-Item -Force $Exe -ErrorAction SilentlyContinue
    Write-Host "Removed the $TaskName task and $Exe. Logs are still in $Logs."
    return
}

if ($EnvFile -eq "") { $EnvFile = $DefaultEnv[$Environment] }
if (-not (Test-Path $EnvFile)) {
    throw "No settings file at $EnvFile. Copy packages\api\.env.example and fill in DATABASE_URL and R2_* (docs/uploads.md, docs/staging.md)."
}
$EnvFile = (Resolve-Path $EnvFile).Path

# A worker reads the environment before its file. Set in Windows, any of
# these would quietly point both workers at the same database.
foreach ($key in $Watched) {
    foreach ($scope in "User", "Machine") {
        if ([Environment]::GetEnvironmentVariable($key, $scope)) {
            throw "$key is set in your $scope environment variables, which would override $EnvFile for every worker. Remove it there (System Properties > Environment Variables) and run this again."
        }
    }
}

$mine = Read-Settings $EnvFile
foreach ($key in $Watched) {
    if (-not $mine[$key]) { throw "$EnvFile has no $key (docs/uploads.md)." }
}
# The other environment's settings: what its installed task reads, and this
# checkout's file for it. Sharing a database or a bucket with it would let
# this worker process - and publish - the other site's uploads.
$otherFiles = @(Get-TaskEnvFile "cs2-demo-worker$OtherSuffix"; $DefaultEnv[$Other]) |
    Where-Object { $_ -and (Test-Path $_) } |
    ForEach-Object { (Resolve-Path $_).Path } | Select-Object -Unique
foreach ($file in $otherFiles) {
    if ($file -eq $EnvFile) { throw "$EnvFile is the $Other worker's settings file; the $Environment worker needs its own." }
    $theirs = Read-Settings $file
    foreach ($key in "DATABASE_URL", "R2_BUCKET") {
        if ($theirs[$key] -and $theirs[$key] -eq $mine[$key]) {
            throw "$EnvFile has the same $key as $file, the $Other settings. The $Environment worker must not touch $Other's data."
        }
    }
}
foreach ($need in @("web\src\pros.json", "..\assets\radar")) {
    if (-not (Test-Path (Join-Path $Packages $need))) { throw "Missing $need under $Packages" }
}
if (-not (Get-Command go -ErrorAction SilentlyContinue)) { throw "Go is not on PATH" }

Stop-Worker
New-Item -ItemType Directory -Force $Home_, $Logs | Out-Null

# The commit, so every job's log and the workers table say which code ran.
# Stamped explicitly: Go's own VCS stamping does not reach this module, which
# sits in packages/ below the repository root.
$version = (git -C $Repo rev-parse --short=12 HEAD 2>$null)
if (-not $version) { $version = "unknown" }
elseif (git -C $Repo status --porcelain --untracked-files=no -- packages 2>$null) { $version += "-dirty" }

# -H=windowsgui: a GUI-subsystem binary, so starting it at login opens no
# console window. Its output goes to the log file instead.
Write-Host "Building demo-worker $version from $Repo"
Push-Location $Packages
try {
    go build -ldflags "-H=windowsgui -X main.version=$version" -o $Exe ./demo-worker
    if ($LASTEXITCODE -ne 0) { throw "go build failed" }
} finally {
    Pop-Location
}

$arguments = @(
    "-env", "`"$EnvFile`"",
    "-pros", "`"$(Join-Path $Packages 'web\src\pros.json')`"",
    "-radar", "`"$(Join-Path $Repo 'assets\radar')`"",
    "-scratch", "`"$Scratch`"",
    "-log-dir", "`"$Logs`""
) -join " "
$action = New-ScheduledTaskAction -Execute $Exe -Argument $arguments -WorkingDirectory $Packages
$trigger = New-ScheduledTaskTrigger -AtLogOn -User "$env:USERDOMAIN\$env:USERNAME"
# No time limit, keep going on battery, and come back after a crash: the
# worker is meant to be there whenever the PC is.
$settings = New-ScheduledTaskSettingsSet `
    -ExecutionTimeLimit ([TimeSpan]::Zero) `
    -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries `
    -RestartCount 999 -RestartInterval (New-TimeSpan -Minutes 1) `
    -MultipleInstances IgnoreNew -StartWhenAvailable
# Runs as you, only while you are logged in, without storing a password.
$principal = New-ScheduledTaskPrincipal -UserId "$env:USERDOMAIN\$env:USERNAME" -LogonType Interactive -RunLevel Limited

Register-ScheduledTask -TaskName $TaskName -Action $action -Trigger $trigger -Settings $settings `
    -Principal $principal -Description "Processes demos uploaded to the $Environment site (cs2-demo-analyzer, docs/demo-worker.md)" -Force | Out-Null
Start-ScheduledTask -TaskName $TaskName

Start-Sleep -Seconds 3
$state = (Get-ScheduledTask -TaskName $TaskName).State
$flag = if ($Environment -eq "staging") { " -Environment staging" } else { "" }
Write-Host "Installed the $Environment worker, $Exe, and started it ($state); it starts again at every login."
Write-Host "Settings: $EnvFile"
Write-Host "Logs: $Logs"
Write-Host "Stop:  Stop-ScheduledTask $TaskName    Remove: .\scripts\worker\install-worker.ps1$flag -Uninstall"
