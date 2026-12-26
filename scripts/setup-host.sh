#!/bin/bash
# Install host-side Debian build + runtime dependencies on Ubuntu/WSL2.
# Usage: sudo bash scripts/setup-host.sh
set -euo pipefail

if [ "$(id -u)" -ne 0 ]; then
  echo "请以 root 运行 (sudo $0)"
  exit 1
fi

export DEBIAN_FRONTEND=noninteractive
echo "== apt-get update =="
apt-get update -qq

echo "== apt-get install =="
apt-get install -y -qq \
  python3 python3-venv python-is-python3 \
  file rsync cpio unzip zip tar gzip bzip2 xz-utils wget curl git ca-certificates pkg-config \
  libvirt-daemon-system libvirt-clients qemu-system-x86 qemu-utils ovmf \
  iproute2 bridge-utils dnsmasq-base xorriso isolinux syslinux-common \
  mmdebstrap squashfs-tools dosfstools mtools grub-efi-amd64-bin grub-pc-bin \
  dpkg-dev apt-utils parted e2fsprogs util-linux procps psmisc jq socat netcat-openbsd

echo "== enable libvirtd =="
systemctl enable --now libvirtd || true
systemctl is-active libvirtd || true

echo "== versions =="
virsh --version || true
qemu-system-x86_64 --version | head -1 || true
qemu-img --version | head -1 || true
mmdebstrap --version || true
ip -V || true
python3 --version || true
