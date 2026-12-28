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
# NetworkManager manages wired/wireless NICs (nmcli/nmtui available); systemd-resolved provides DNS.
mkdir -p /etc/NetworkManager/conf.d /etc/NetworkManager/system-connections
cat > /etc/NetworkManager/conf.d/10-virtagentos.conf <<'EOF'
[main]
dns=systemd-resolved
EOF
chmod 0700 /etc/NetworkManager/system-connections
systemctl disable systemd-networkd.service systemd-networkd.socket systemd-networkd-wait-online.service >/dev/null 2>&1 || true
rm -f /etc/systemd/system/multi-user.target.wants/systemd-networkd.service \
  /etc/systemd/system/sockets.target.wants/systemd-networkd.socket \
  /etc/systemd/system/network-online.target.wants/systemd-networkd-wait-online.service \
  /etc/systemd/network/20-wired.network
# NetworkManager owns networking; mask systemd-networkd units so they cannot be enabled at runtime.
ln -sf /dev/null /etc/systemd/system/systemd-networkd.service
ln -sf /dev/null /etc/systemd/system/systemd-networkd.socket
ln -sf /dev/null /etc/systemd/system/systemd-networkd-wait-online.service
ln -sf /run/systemd/resolve/stub-resolv.conf /etc/resolv.conf
# Serial console login (ttyS0) and tty1 getty.
mkdir -p /etc/systemd/system/getty.target.wants /etc/systemd/system/multi-user.target.wants /etc/systemd/system/sockets.target.wants
ln -sf /usr/lib/systemd/system/serial-getty@.service /etc/systemd/system/getty.target.wants/serial-getty@ttyS0.service
ln -sf /usr/lib/systemd/system/getty@.service /etc/systemd/system/getty.target.wants/getty@tty1.service
# Live ISO: auto-start the guided installer on tty1 instead of getty@tty1.
# Both units are gated on boot=live so the installed system keeps normal tty1 login.
mkdir -p /etc/systemd/system/getty@tty1.service.d
cat > /etc/systemd/system/getty@tty1.service.d/live-installer.conf <<'EOF'
[Unit]
ConditionKernelCommandLine=!boot=live
EOF
cat > /etc/systemd/system/virtagent-install-tty1.service <<'EOF'
[Unit]
Description=VirtAgentOS Live Installer (tty1)
ConditionKernelCommandLine=boot=live
After=systemd-user-sessions.service systemd-udev-trigger.service

[Service]
Type=idle
ExecStart=/bin/sh -c '/usr/sbin/virtagent-install; _rc=$?; echo; echo "Installer exited (status $_rc). Press Enter to open a Live shell..."; read _x || true; exec /bin/sh'
StandardInput=tty
StandardOutput=tty
StandardError=tty
TTYPath=/dev/tty1
TTYReset=yes
TTYVHangup=yes
TTYVTDisallocate=yes
Restart=no

[Install]
WantedBy=multi-user.target
EOF
ln -sf /etc/systemd/system/virtagent-install-tty1.service /etc/systemd/system/multi-user.target.wants/virtagent-install-tty1.service
systemctl set-default multi-user.target >/dev/null 2>&1 || true
systemctl enable ssh.service libvirtd.service virtagentd.service NetworkManager.service systemd-resolved.service >/dev/null 2>&1 || true
# Minimal image: keep only unix-socket libvirt, disable TLS/TCP listeners (no CA certs).
systemctl disable libvirtd-tls.socket libvirtd-tcp.socket >/dev/null 2>&1 || true
rm -f /etc/systemd/system/sockets.target.wants/libvirtd-tls.socket /etc/systemd/system/sockets.target.wants/libvirtd-tcp.socket
ln -sf /dev/null /etc/systemd/system/libvirtd-tls.socket
ln -sf /dev/null /etc/systemd/system/libvirtd-tcp.socket
ln -sf /usr/lib/systemd/system/virtagentd.service /etc/systemd/system/multi-user.target.wants/virtagentd.service
ln -sf /usr/lib/systemd/system/NetworkManager.service /etc/systemd/system/multi-user.target.wants/NetworkManager.service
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

echo "[debian-rootfs] applying safe rootfs trim (persisted in dpkg path-exclude)"
# Keep future apt/dpkg upgrades from restoring trimmed non-runtime files.
mkdir -p /etc/dpkg/dpkg.cfg.d
cat > /etc/dpkg/dpkg.cfg.d/99-virtagentos-trim <<'EOF'
# VirtAgentOS safe trim: excludes docs/man/locales and unused non-x86 QEMU/GRUB files
# persistently across future apt/dpkg installs and upgrades.
path-exclude=/usr/share/doc/*
path-exclude=/usr/share/man/*
path-exclude=/usr/share/info/*
path-exclude=/usr/share/lintian/*
path-exclude=/usr/share/bash-completion/*
path-exclude=/usr/share/locale/*
path-exclude=/usr/bin/qemu-system-i386
path-exclude=/usr/bin/qemu-system-x86_64-microvm
path-exclude=/usr/share/qemu/skiboot.lid
path-exclude=/usr/share/qemu/openbios-sparc64
path-exclude=/usr/share/qemu/openbios-ppc
path-exclude=/usr/share/qemu/openbios-sparc32
path-exclude=/usr/share/qemu/slof.bin
path-exclude=/usr/share/qemu/u-boot-sam460-20100605.bin
path-exclude=/usr/share/qemu/u-boot.e500
path-exclude=/usr/share/qemu/hppa-firmware64.img
path-exclude=/usr/share/qemu/hppa-firmware.img
path-exclude=/usr/share/qemu/palcode-clipper
path-exclude=/usr/share/qemu/trace-events-all
path-exclude=/usr/share/qemu/s390-ccw.img
path-exclude=/usr/share/qemu/canyonlands.dtb
path-exclude=/usr/share/qemu/bamboo.dtb
path-exclude=/usr/lib/udev/hwdb.d/*
path-exclude=/usr/lib/grub/x86_64-efi/monolithic/*
EOF
rm -rf /usr/share/doc/* /usr/share/man/* /usr/share/info/* /usr/share/lintian/* \
  /usr/share/bash-completion/* /usr/share/locale/* \
  /usr/lib/udev/hwdb.d /usr/lib/grub/x86_64-efi/monolithic
rm -f /usr/bin/qemu-system-i386 /usr/bin/qemu-system-x86_64-microvm \
  /usr/share/qemu/skiboot.lid /usr/share/qemu/openbios-sparc64 \
  /usr/share/qemu/openbios-ppc /usr/share/qemu/openbios-sparc32 \
  /usr/share/qemu/slof.bin /usr/share/qemu/u-boot-sam460-20100605.bin \
  /usr/share/qemu/u-boot.e500 /usr/share/qemu/hppa-firmware64.img \
  /usr/share/qemu/hppa-firmware.img /usr/share/qemu/palcode-clipper \
  /usr/share/qemu/trace-events-all /usr/share/qemu/s390-ccw.img \
  /usr/share/qemu/canyonlands.dtb /usr/share/qemu/bamboo.dtb

# Clean payload and apt caches from the rootfs image.
rm -rf "$PAYLOAD" /tmp/update-initramfs.log
rm -rf /var/cache/apt/archives/*.deb /var/lib/apt/lists/*
echo "[debian-rootfs] done"
