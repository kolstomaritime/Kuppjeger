# Fetches the newest Markedsloggen backup from the home server to this PC,
# over Tailscale. Keeps the 4 newest copies in Documents\Markedsloggen backups.
#
#   First time (once):   powershell -ExecutionPolicy Bypass -File get-backup.ps1 -Setup
#                        (makes an SSH key so it can run without a password,
#                         and adds a weekly task: Sundays 12:00, or at the next start)
#   By hand any time:    powershell -ExecutionPolicy Bypass -File get-backup.ps1
param([switch]$Setup)

$Server = "kristian@192.168.10.12"
$Remote = "/opt/markedsloggen/backups"
$Dest   = Join-Path ([Environment]::GetFolderPath("MyDocuments")) "Markedsloggen backups"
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
    $action  = New-ScheduledTaskAction -Execute "powershell.exe" -Argument "-NoProfile -ExecutionPolicy Bypass -File `"$self`""
    $trigger = New-ScheduledTaskTrigger -Weekly -DaysOfWeek Sunday -At 12:00
    $set     = New-ScheduledTaskSettingsSet -StartWhenAvailable -RunOnlyIfNetworkAvailable
    Register-ScheduledTask -TaskName "Markedsloggen backup copy" -Action $action -Trigger $trigger -Settings $set -Force | Out-Null
    Write-Host "Done: a weekly task 'Markedsloggen backup copy' fetches the newest backup."
}

New-Item -ItemType Directory -Force $Dest | Out-Null
$newest = (ssh -o BatchMode=yes -o ConnectTimeout=15 $Server "ls -1t $Remote/markedsloggen-*.tgz 2>/dev/null | head -n1").Trim()
if (-not $newest) { Write-Host "No backup on the server yet (or the server is not reachable)."; exit 1 }
$name = Split-Path $newest -Leaf
$target = Join-Path $Dest $name
if (Test-Path $target) { Write-Host "Already have $name"; exit 0 }
scp -o BatchMode=yes "${Server}:$newest" "$target.part"
if ($LASTEXITCODE -ne 0) { Remove-Item "$target.part" -ErrorAction SilentlyContinue; Write-Host "Copy failed - try again later."; exit 1 }
Move-Item -Force "$target.part" $target
Write-Host "Fetched $name to $Dest"
Get-ChildItem $Dest -Filter "markedsloggen-*.tgz" | Sort-Object Name -Descending | Select-Object -Skip $Keep | Remove-Item
