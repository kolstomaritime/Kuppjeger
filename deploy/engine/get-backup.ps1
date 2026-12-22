# Fetches the newest backup from the home server to this PC, over Tailscale.
# Keeps the 4 newest copies in Documents\<Name> backups.
#
#   Markedsloggen (default):
#     First time:  powershell -ExecutionPolicy Bypass -File get-backup.ps1 -Setup
#     By hand:     powershell -ExecutionPolicy Bypass -File get-backup.ps1
#   Password vault:
#     powershell -ExecutionPolicy Bypass -File get-backup.ps1 -Setup -Vault
#   Weather database:
#     powershell -ExecutionPolicy Bypass -File get-backup.ps1 -Setup -Weather
#
# -Setup makes an SSH key (so it runs without a password), puts it on the
# server, and adds a weekly task (Sundays 12:00, or at the next start).
param([switch]$Setup, [switch]$Vault, [switch]$Weather)

if ($Vault) {
    $Name    = "Password vault"
    $Server  = "kristian@192.168.10.13"
    $Remote  = "~/vault-backups"
    $Pattern = "vault-*.tgz"
} elseif ($Weather) {
    $Name    = "Weather database"
    $Server  = "kristian@192.168.10.12"
    $Remote  = "/var/backups/house-weather"
    $Pattern = "weather-*.db.gz"
} else {
    $Name    = "Markedsloggen"
    $Server  = "kristian@192.168.10.12"
    $Remote  = "/opt/markedsloggen/backups"
    $Pattern = "markedsloggen-*.tgz"
}
$Dest   = Join-Path ([Environment]::GetFolderPath("MyDocuments")) "$Name backups"
$Keep   = 4
$Key    = Join-Path $env:USERPROFILE ".ssh\id_ed25519"

if ($Setup) {
    if (-not (Test-Path $Key)) {
        New-Item -ItemType Directory -Force (Split-Path $Key) | Out-Null
        ssh-keygen -t ed25519 -N '""' -f $Key -q
    }
    Write-Host "Copying the key to the server (asks for your Debian password once)..."
    Get-Content "$Key.pub" | ssh $Server "mkdir -p ~/.ssh && chmod 700 ~/.ssh && cat >> ~/.ssh/authorized_keys && chmod 600 ~/.ssh/authorized_keys"
    $self = $MyInvocation.MyCommand.Path
    $extra   = if ($Vault) { " -Vault" } elseif ($Weather) { " -Weather" } else { "" }
    $action  = New-ScheduledTaskAction -Execute "powershell.exe" -Argument "-NoProfile -ExecutionPolicy Bypass -File `"$self`"$extra"
    $trigger = New-ScheduledTaskTrigger -Weekly -DaysOfWeek Sunday -At 12:00
    $set     = New-ScheduledTaskSettingsSet -StartWhenAvailable -RunOnlyIfNetworkAvailable
    Register-ScheduledTask -TaskName "$Name backup copy" -Action $action -Trigger $trigger -Settings $set -Force | Out-Null
    Write-Host "Done: a weekly task '$Name backup copy' fetches the newest backup."
}

New-Item -ItemType Directory -Force $Dest | Out-Null
$newest = (ssh -o BatchMode=yes -o ConnectTimeout=15 $Server "ls -1t $Remote/$Pattern 2>/dev/null | head -n1").Trim()
if (-not $newest) { Write-Host "No backup on the server yet (or the server is not reachable)."; exit 1 }
$name = Split-Path $newest -Leaf
$target = Join-Path $Dest $name
if (Test-Path $target) { Write-Host "Already have $name"; exit 0 }
scp -o BatchMode=yes "${Server}:$newest" "$target.part"
if ($LASTEXITCODE -ne 0) { Remove-Item "$target.part" -ErrorAction SilentlyContinue; Write-Host "Copy failed - try again later."; exit 1 }
Move-Item -Force "$target.part" $target
Write-Host "Fetched $name to $Dest"
Get-ChildItem $Dest -Filter $Pattern | Sort-Object Name -Descending | Select-Object -Skip $Keep | Remove-Item
