#!/usr/bin/env bash
# Creates the Vaultwarden VM on Proxmox (run on the Proxmox host as root):
#
#   bash create-vm.sh
#
# A small Debian 13 VM from Debian's official cloud image: VM 102 "vault",
# 1 core, 1 GB RAM, 16 GB disk, fixed address 192.168.10.13, starts with the
# server. Logging in needs your laptop's SSH key (asked for below).
set -euo pipefail

VMID="${VMID:-102}"
NAME="${NAME:-vault}"
IP="${IP:-192.168.10.13}"
GW="${GW:-192.168.10.1}"
USER_NAME="${USER_NAME:-kristian}"
STORAGE="${STORAGE:-local-lvm}"
IMG_URL="https://cloud.debian.org/images/cloud/trixie/latest/debian-13-genericcloud-amd64.qcow2"
SUMS_URL="https://cloud.debian.org/images/cloud/trixie/latest/SHA512SUMS"
IMG="/root/debian-13-genericcloud-amd64.qcow2"

[ "$(id -u)" -eq 0 ] || { echo "Run as root on the Proxmox host."; exit 1; }
command -v qm >/dev/null || { echo "This is not a Proxmox host (no qm)."; exit 1; }
if qm status "$VMID" >/dev/null 2>&1; then
  echo "VM $VMID already exists – nothing done. (Another number: VMID=103 bash create-vm.sh)"; exit 1
fi
if ping -c1 -W1 "$IP" >/dev/null 2>&1; then
  echo "$IP already answers on the network – pick another (IP=192.168.10.14 bash create-vm.sh)."; exit 1
fi

echo "Paste the public SSH key of your laptop (one line starting with ssh-ed25519 or ssh-rsa) and press Enter:"
read -r KEY </dev/tty
case "$KEY" in ssh-ed25519\ *|ssh-rsa\ *|ecdsa-sha2-*) ;; *) echo "That does not look like a public SSH key."; exit 1 ;; esac
KEYFILE=$(mktemp); echo "$KEY" > "$KEYFILE"
echo "Choose a password for $USER_NAME on the vault VM (for the Proxmox console only; nothing shows):"
read -rs PW </dev/tty; echo
[ ${#PW} -ge 8 ] || { echo "At least 8 characters."; exit 1; }

echo "-- downloading Debian 13 cloud image"
wget -q --show-progress -O "$IMG.part" "$IMG_URL"
wget -q -O /root/debian-13-SHA512SUMS "$SUMS_URL"
want=$(grep ' debian-13-genericcloud-amd64.qcow2$' /root/debian-13-SHA512SUMS | cut -d' ' -f1)
got=$(sha512sum "$IMG.part" | cut -d' ' -f1)
[ -n "$want" ] && [ "$want" = "$got" ] || { echo "Checksum does not match – not used."; rm -f "$IMG.part"; exit 1; }
mv "$IMG.part" "$IMG"
echo "-- checksum OK"

qm create "$VMID" --name "$NAME" --ostype l26 --machine q35 --cpu host --cores 1 \
  --memory 1024 --balloon 1024 --net0 virtio,bridge=vmbr0 --scsihw virtio-scsi-single \
  --agent enabled=1 --onboot 1 --serial0 socket --vga serial0
qm set "$VMID" --scsi0 "$STORAGE:0,import-from=$IMG,discard=on,ssd=1" --boot order=scsi0 >/dev/null
qm resize "$VMID" scsi0 16G >/dev/null
qm set "$VMID" --ide2 "$STORAGE:cloudinit" >/dev/null
qm set "$VMID" --ciuser "$USER_NAME" --cipassword "$PW" --sshkeys "$KEYFILE" \
  --ipconfig0 "ip=$IP/24,gw=$GW" --nameserver "$GW" --searchdomain home.arpa --ciupgrade 1 >/dev/null
rm -f "$KEYFILE" "$IMG"
qm start "$VMID"
echo
echo "== VM $VMID ($NAME) is starting at $IP. In about a minute, from the laptop:"
echo "   ssh $USER_NAME@$IP"
echo "   then run the vault installer (see deploy/vault/README.md)."
