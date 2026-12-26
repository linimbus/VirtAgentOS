#!/bin/bash
# Runs inside the Debian 13 rootfs (chroot) during debian-build.sh.
set -euo pipefail
PAYLOAD="${VIRTAGENTOS_PAYLOAD:-/tmp/virtagentos-payload}"
export DEBIAN_FRONTEND=noninteractive

echo "[debian-rootfs] installing VirtAgentOS .deb"
dpkg -i "$PAYLOAD"/virtagentos_*_amd64.deb

echo "[debian-rootfs] configuring root password, hostname, network, serial console and services"
echo 'root:virtagent' | chpasswd
install -d -m 0755 /data
printf 'virtagentos\n' > /etc/hostname
cat > /etc/hosts <<'EOF'
127.0.0.1 localhost
127.0.1.1 virtagentos
::1 localhost ip6-localhost ip6-loopback
EOF
# networkd DHCP on any wired NIC + resolved DNS
mkdir -p /etc/systemd/network
cat > /etc/systemd/network/20-wired.network <<'EOF'
[Match]
Name=en* eth*
[Network]
DHCP=yes
EOF
ln -sf /run/systemd/resolve/stub-resolv.conf /etc/resolv.conf
# Serial console login (ttyS0) and tty1 getty.
mkdir -p /etc/systemd/system/getty.target.wants /etc/systemd/system/multi-user.target.wants /etc/systemd/system/sockets.target.wants
ln -sf /usr/lib/systemd/system/serial-getty@.service /etc/systemd/system/getty.target.wants/serial-getty@ttyS0.service
ln -sf /usr/lib/systemd/system/getty@.service /etc/systemd/system/getty.target.wants/getty@tty1.service
systemctl set-default multi-user.target >/dev/null 2>&1 || true
systemctl enable ssh.service libvirtd.service virtagentd.service systemd-networkd.service systemd-resolved.service >/dev/null 2>&1 || true
# Minimal image: keep only unix-socket libvirt, disable TLS/TCP listeners (no CA certs).
systemctl disable libvirtd-tls.socket libvirtd-tcp.socket >/dev/null 2>&1 || true
rm -f /etc/systemd/system/sockets.target.wants/libvirtd-tls.socket /etc/systemd/system/sockets.target.wants/libvirtd-tcp.socket
ln -sf /dev/null /etc/systemd/system/libvirtd-tls.socket
ln -sf /dev/null /etc/systemd/system/libvirtd-tcp.socket
ln -sf /usr/lib/systemd/system/virtagentd.service /etc/systemd/system/multi-user.target.wants/virtagentd.service
ln -sf /usr/lib/systemd/system/systemd-networkd.service /etc/systemd/system/multi-user.target.wants/systemd-networkd.service
ln -sf /usr/lib/systemd/system/systemd-networkd.socket /etc/systemd/system/sockets.target.wants/systemd-networkd.socket
ln -sf /usr/lib/systemd/system/systemd-resolved.service /etc/systemd/system/multi-user.target.wants/systemd-resolved.service

echo "[debian-rootfs] configuring apt sources and local VirtAgentOS apt repository"
MIRROR="$(cat "$PAYLOAD/debian-mirror" 2>/dev/null || echo 'http://mirrors.aliyun.com/debian')"
SECURITY_MIRROR="$(cat "$PAYLOAD/debian-security-mirror" 2>/dev/null || echo 'http://mirrors.aliyun.com/debian-security')"
MIRROR="${MIRROR%/}"
SECURITY_MIRROR="${SECURITY_MIRROR%/}"
cat > /etc/apt/sources.list <<EOF
deb $MIRROR trixie main contrib non-free-firmware
deb $MIRROR trixie-updates main contrib non-free-firmware
deb $SECURITY_MIRROR trixie-security main contrib non-free-firmware
EOF
if [ -d "$PAYLOAD/apt-repo" ]; then
  mkdir -p /opt/virtagentos/apt
  cp -a "$PAYLOAD/apt-repo/." /opt/virtagentos/apt/
fi
APT_REPO_URL="${VIRTAGENT_APT_REPO_URL:-}"
if [ -z "$APT_REPO_URL" ] && [ -f "$PAYLOAD/apt-repo-url" ]; then
  APT_REPO_URL="$(cat "$PAYLOAD/apt-repo-url")"
fi
APT_REPO_URL="${APT_REPO_URL:-file:/opt/virtagentos/apt}"
cat > /etc/apt/sources.list.d/virtagentos.list <<EOF
deb [trusted=yes] $APT_REPO_URL ./
EOF

# Enable periodic apt updates (Debian security updates via unattended-upgrades).
cat > /etc/apt/apt.conf.d/20auto-upgrades <<'EOF'
APT::Periodic::Update-Package-Lists "1";
APT::Periodic::Unattended-Upgrade "1";
EOF
mkdir -p /etc/systemd/system/timers.target.wants
ln -sf /usr/lib/systemd/system/apt-daily.timer /etc/systemd/system/timers.target.wants/apt-daily.timer
ln -sf /usr/lib/systemd/system/apt-daily-upgrade.timer /etc/systemd/system/timers.target.wants/apt-daily-upgrade.timer

echo "[debian-rootfs] updating initramfs (live-boot hooks)"
KVER="$(ls /boot/vmlinuz-* 2>/dev/null | head -1 | sed 's#.*/vmlinuz-##' || true)"
if [ -n "$KVER" ] && command -v update-initramfs >/dev/null 2>&1; then
  update-initramfs -u -k "$KVER" >/tmp/update-initramfs.log 2>&1 || {
    echo "WARN update-initramfs failed:"; cat /tmp/update-initramfs.log; exit 1; }
fi

# Clean payload and apt caches from the rootfs image.
rm -rf "$PAYLOAD" /tmp/update-initramfs.log
rm -rf /var/cache/apt/archives/*.deb /var/lib/apt/lists/*
echo "[debian-rootfs] done"
