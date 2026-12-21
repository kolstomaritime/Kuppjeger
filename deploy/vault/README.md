# Password vault (Vaultwarden) – for Kristian and Miss B

Vaultwarden is a small server that the official **Bitwarden** apps talk to
(phone, browser extension, Windows). It runs in its own VM on the home server.

| | |
|---|---|
| VM | 102 `vault`, Debian 13, 1 core, 1 GB, 16 GB disk, 192.168.10.13 |
| Address | `https://vault.<your-tailnet>.ts.net` – **only through Tailscale** |
| Data | `/opt/vault/data` (SQLite database, server keys, attachments) |
| Updates | every 6 h: backup first → new version → must answer in 2 min, otherwise the old version **and the backup from just before** are put back |
| Backups | every night 03:15, 14 kept + 3 from before updates, in `/opt/vault/backups`; the newest 3 are also copied to `~/vault-backups` for the laptop |
| Alerts | to the phone through Home Assistant (same webhook as the engine) |

Nothing is open to the internet: the vault only listens on the VM itself,
and Tailscale gives it HTTPS. Every phone/PC that uses it needs Tailscale on.
The apps keep an encrypted copy of the vault, so passwords still work when
the server or Tailscale is down – you just can't save new ones until it's back.

## Install

1. **Proxmox shell** (web UI → `server` → Shell):
   ```
   curl -fsSL https://raw.githubusercontent.com/kolstomaritime/Kuppjeger/main/deploy/vault/create-vm.sh -o create-vm.sh
   bash create-vm.sh
   ```
2. **Laptop:** `ssh kristian@192.168.10.13`, then
   ```
   curl -fsSL https://raw.githubusercontent.com/kolstomaritime/Kuppjeger/main/deploy/vault/install.sh -o install.sh
   sudo bash install.sh
   ```
   It shows a Tailscale link (approve the machine) and the **admin password once**.
3. Tailscale admin console → DNS → enable **HTTPS Certificates** (if not already).
4. Create the two accounts at the vault address, then `sudo vault-signups off`.

## Every day commands (on the vault VM)

| What | Command |
|---|---|
| Status | `cd /opt/vault && docker compose ps` |
| Update log | `cat /opt/vault/state/update.log` |
| Backup log | `cat /opt/vault/state/backup.log` |
| Backup now | `sudo /opt/vault/bin/backup.sh` |
| Look for an update now | `sudo /opt/vault/bin/update.sh` |
| Open/close new accounts | `sudo vault-signups on` / `off` |
| Admin page | `https://vault.<tailnet>.ts.net/admin` |

## Restore from a backup

```
cd /opt/vault
sudo docker compose down
sudo mv data data.old-$(date +%F)
sudo mkdir data && sudo tar -xzf backups/vault-YYYY-MM-DD-HHMM.tgz -C /tmp
sudo cp -a /tmp/vault/. data/ && sudo rm -rf /tmp/vault
sudo docker compose up -d
```
A backup from a newer Vaultwarden version needs that version (or newer): if
`update.log` shows the backup was taken before an update, set `VW_VERSION` in
`/opt/vault/.env` to the version that made it.

Restore on a **new** machine: run `create-vm.sh` + `install.sh` first, then the
steps above. The backup holds the server's keys too (`rsa_key.pem`), so
everyone stays logged in.

## Files

`create-vm.sh` (Proxmox) · `install.sh` · `update.sh` · `backup.sh` ·
`watch.sh` · `vault-signups` · `vault-*.service/.timer` · `compose.yaml` ·
`test-vault.sh` (CI: real images, update, refused release, rollback with
restore, backups, alerts). The laptop copy: `deploy/engine/get-backup.ps1 -Setup -Vault`.
