#!/bin/bash
# Deploy VirtAgentOS on the WSL/Ubuntu development host for verification.
# Usage: sudo scripts/dev-deploy.sh
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
BIN_DIR="${BIN_DIR:-/usr/local/bin}"
DATA_DIR="${VIRTAGENT_DATA_DIR:-/var/lib/virtagentos}"
SERVICE_USER_PASSWORD="${VIRTAGENT_ADMIN_PASSWORD:-virtagent123}"

if [ "$(id -u)" -ne 0 ]; then
  echo "请以 root 运行 (sudo $0)"
  exit 1
fi

echo "== [dev] check dependencies =="
missing=""
for cmd in virsh qemu-system-x86_64 qemu-img ip; do
  command -v "$cmd" >/dev/null 2>&1 || missing="$missing $cmd"
done
if [ -n "$missing" ]; then
  echo "缺少命令:$missing"
  echo "请先安装: apt-get install -y libvirt-daemon-system libvirt-clients qemu-system-x86 qemu-utils iproute2"
  exit 1
fi

if [ ! -x "$ROOT/artifacts/bin/virtagentd" ] || [ ! -x "$ROOT/artifacts/bin/virtagent" ]; then
  echo "未找到编译产物，请先运行 make build-go（或 bash scripts/debian-build.sh）"
  exit 1
fi

echo "== [dev] configure libvirtd to run QEMU guests as root (P0 tap helper requirement) =="
QEMU_CONF=/etc/libvirt/qemu.conf
if [ -f "$QEMU_CONF" ]; then
  cp -n "$QEMU_CONF" "$QEMU_CONF.bak-virtagentos" 2>/dev/null || true
  sed -i -E \
    -e 's|^[[:space:]#]*user[[:space:]]*=.*|user = "root"|' \
    -e 's|^[[:space:]#]*group[[:space:]]*=.*|group = "root"|' \
    -e 's|^[[:space:]#]*dynamic_ownership[[:space:]]*=.*|dynamic_ownership = 1|' \
    "$QEMU_CONF"
  grep -q '^user = "root"' "$QEMU_CONF" || echo 'user = "root"' >> "$QEMU_CONF"
  grep -q '^group = "root"' "$QEMU_CONF" || echo 'group = "root"' >> "$QEMU_CONF"
fi
systemctl enable --now libvirtd >/dev/null 2>&1 || true
systemctl restart libvirtd
sleep 1
for i in $(seq 1 20); do
  [ -S /var/run/libvirt/libvirt-sock ] && break
  sleep 0.5
done

echo "== [dev] install qemu tap helpers =="
install -d -m 0755 /usr/libexec/virtagentos
install -m 0755 "$ROOT/scripts/qemu-ifup" /usr/libexec/virtagentos/qemu-ifup
install -m 0755 "$ROOT/scripts/qemu-ifdown" /usr/libexec/virtagentos/qemu-ifdown
install -m 0755 "$ROOT/scripts/virtagent-update" /usr/libexec/virtagentos/virtagent-update

echo "== [dev] install binaries =="
install -d -m 0755 "$BIN_DIR"
install -m 0755 "$ROOT/artifacts/bin/virtagentd" "$BIN_DIR/virtagentd"
install -m 0755 "$ROOT/artifacts/bin/virtagent" "$BIN_DIR/virtagent"
install -m 0755 "$ROOT/artifacts/bin/virtagent-fetch" "$BIN_DIR/virtagent-fetch"

echo "== [dev] install config and systemd unit =="
install -d -m 0755 /etc/virtagentos
if [ ! -f /etc/virtagentos/virtagentos.conf ]; then
  install -m 0644 "$ROOT/debian/virtagentos.conf" /etc/virtagentos/virtagentos.conf
else
  # Refresh defaults but preserve existing admin password if it was changed
  old_pw="$(grep '^VIRTAGENT_ADMIN_PASSWORD=' /etc/virtagentos/virtagentos.conf | head -1 || true)"
  install -m 0644 "$ROOT/debian/virtagentos.conf" /etc/virtagentos/virtagentos.conf
  if [ -n "$old_pw" ]; then
    sed -i "s|^VIRTAGENT_ADMIN_PASSWORD=.*|$old_pw|" /etc/virtagentos/virtagentos.conf
  fi
fi
install -d -m 0755 "$DATA_DIR" "$DATA_DIR"/{vms,disks,images,tasks,tmp,tap-bridge,serial,updates,updates/backups}
install -d -m 0700 "$DATA_DIR/secrets" "$DATA_DIR/vnc-tls"

# Dev-only safety: online updates operate on a sandbox root tree so that update
# verification cannot overwrite the WSL development host itself. On the target
# system (Debian package) VIRTAGENT_UPDATE_ROOT defaults to "/".
if grep -q '^VIRTAGENT_UPDATE_ROOT=' /etc/virtagentos/virtagentos.conf; then
  sed -i 's|^VIRTAGENT_UPDATE_ROOT=.*|VIRTAGENT_UPDATE_ROOT=/var/lib/virtagentos/update-root|' /etc/virtagentos/virtagentos.conf
else
  echo 'VIRTAGENT_UPDATE_ROOT=/var/lib/virtagentos/update-root' >> /etc/virtagentos/virtagentos.conf
fi
UPDATE_ROOT_DEV=/var/lib/virtagentos/update-root
install -d -m 0755 "$UPDATE_ROOT_DEV/etc/virtagentos" "$UPDATE_ROOT_DEV/boot"
if [ ! -f "$UPDATE_ROOT_DEV/etc/virtagentos/version" ]; then
  install -m 0644 "$ROOT/VERSION" "$UPDATE_ROOT_DEV/etc/virtagentos/version"
fi

cat > /etc/systemd/system/virtagentd.service <<EOF
[Unit]
Description=VirtAgentOS management daemon (P0)
After=network-online.target libvirtd.service
Wants=network-online.target libvirtd.service

[Service]
Type=simple
EnvironmentFile=/etc/virtagentos/virtagentos.conf
ExecStart=$BIN_DIR/virtagentd
Restart=on-failure
RestartSec=2

[Install]
WantedBy=multi-user.target
EOF
systemctl daemon-reload
systemctl enable virtagentd.service >/dev/null 2>&1 || true
systemctl restart virtagentd.service
sleep 1
systemctl --no-pager --lines=5 status virtagentd.service || true

echo "== [dev] wait for API =="
for i in $(seq 1 20); do
  if curl -fsS http://127.0.0.1:8080/api/v1/health >/dev/null 2>&1; then
    echo "virtagentd API is up: http://127.0.0.1:8080"
    exit 0
  fi
  sleep 0.5
done
echo "virtagentd 未在预期时间内就绪"
journalctl -u virtagentd.service --no-pager -n 30 || true
exit 1
