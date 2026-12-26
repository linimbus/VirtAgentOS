#!/bin/bash
# Build a persistent Debian 13 (Trixie) amd64 disk image (qcow2) from the
# rootfs produced by scripts/debian-build.sh, with BIOS GRUB + UEFI ESP boot.
# Apt updates persist across reboots.
#
# Usage: bash scripts/debian-build-disk.sh [--size-mb 3072] [--run-build]
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
VERSION="$(cat "$ROOT/VERSION" 2>/dev/null || echo 0.1.0)"
BUILD_DIR="$ROOT/build/debian"
ROOTFS="$BUILD_DIR/rootfs"
OUT_DIR="$ROOT/artifacts/debian"
SIZE_MB="${DEBIAN_DISK_SIZE_MB:-3072}"
RUN_BUILD=0

while [ $# -gt 0 ]; do
  case "$1" in
    --size-mb) SIZE_MB="$2"; shift 2 ;;
    --run-build) RUN_BUILD=1; shift ;;
    -h|--help) sed -n '2,8p' "$0"; exit 0 ;;
    *) echo "未知参数: $1" >&2; exit 2 ;;
  esac
done

for t in sgdisk losetup mkfs.vfat mkfs.ext4 blkid mount chroot qemu-img sha256sum; do
  command -v "$t" >/dev/null 2>&1 || { echo "缺少工具: $t" >&2; exit 1; }
done

if [ ! -d "$ROOTFS" ] || [ ! -f "$ROOTFS/.virtagentos-debian-rootfs" ]; then
  if [ "$RUN_BUILD" = "1" ]; then
    bash "$ROOT/scripts/debian-build.sh" --clean
  else
    echo "未找到 Debian rootfs: $ROOTFS（请先运行 bash scripts/debian-build.sh --clean，或加 --run-build）" >&2
    exit 1
  fi
fi
[ -x "$ROOTFS/usr/sbin/grub-install" ] || { echo "rootfs 缺少 grub-install（请更新 debian/packages.txt 后重建 rootfs）" >&2; exit 1; }
KERNEL_IMG="$(ls "$ROOTFS"/boot/vmlinuz-* 2>/dev/null | head -1 || true)"
INITRD_IMG="$(ls "$ROOTFS"/boot/initrd.img-* 2>/dev/null | head -1 || true)"
[ -n "$KERNEL_IMG" ] && [ -n "$INITRD_IMG" ] || { echo "rootfs 缺少内核或 initrd" >&2; exit 1; }
KVER="$(basename "$KERNEL_IMG" | sed 's/^vmlinuz-//')"

RAW="$BUILD_DIR/disk.raw"
MNT="$BUILD_DIR/mnt-root"
mkdir -p "$OUT_DIR" "$ROOT/logs"
rm -rf "$MNT"
mkdir -p "$MNT"
rm -f "$RAW"
truncate -s "${SIZE_MB}M" "$RAW"
echo "== creating GPT disk (${SIZE_MB} MiB): BIOS boot + ESP + root ext4 =="
sgdisk -Z --clear \
  -n 1:2048:+1M -t 1:ef02 \
  -n 2:0:+64M -t 2:ef00 \
  -n 3:0:0 -t 3:8300 \
  -p "$RAW" >/dev/null

LOOP="$(losetup -f --show -P "$RAW")"
cleanup() {
  set +e
  umount "$MNT/boot/efi" 2>/dev/null
  umount "$MNT/dev" 2>/dev/null
  umount "$MNT/proc" 2>/dev/null
  umount "$MNT/sys" 2>/dev/null
  umount "$MNT" 2>/dev/null
  [ -n "${LOOP:-}" ] && losetup -d "$LOOP" 2>/dev/null
  rm -rf "$MNT"
}
trap cleanup EXIT

P1="${LOOP}p1"; P2="${LOOP}p2"; P3="${LOOP}p3"
for p in "$P1" "$P2" "$P3"; do [ -b "$p" ] || { echo "分区设备不存在: $p" >&2; exit 1; }; done
mkfs.vfat -F 32 -n VIRTAGTOS "$P2" >/dev/null
mkfs.ext4 -F -q -L virtagentos-root "$P3"
ROOT_UUID="$(blkid -s UUID -o value "$P3")"
ESP_UUID="$(blkid -s UUID -o value "$P2")"
echo "root UUID=$ROOT_UUID  ESP UUID=$ESP_UUID  loop=$LOOP"

mount "$P3" "$MNT"
echo "== copying Debian rootfs to persistent disk =="
cp -a "$ROOTFS/." "$MNT/"
rm -f "$MNT/.virtagentos-debian-rootfs"
install -d -m 0755 "$MNT/boot/efi" "$MNT/data"
mount "$P2" "$MNT/boot/efi"
cat > "$MNT/etc/fstab" <<EOF
UUID=$ROOT_UUID / ext4 errors=remount-ro 0 1
UUID=$ESP_UUID /boot/efi vfat umask=0077 0 1
EOF
cat > "$MNT/etc/default/grub" <<'EOF'
GRUB_DEFAULT=0
GRUB_TIMEOUT=3
GRUB_DISTRIBUTOR="VirtAgentOS"
GRUB_CMDLINE_LINUX_DEFAULT="quiet console=tty0 console=ttyS0,115200"
GRUB_CMDLINE_LINUX=""
GRUB_DISABLE_OS_PROBER=true
GRUB_TERMINAL="console"
EOF

mount --bind /dev "$MNT/dev"
mount --bind /proc "$MNT/proc"
mount --bind /sys "$MNT/sys"

echo "== installing GRUB (BIOS i386-pc + UEFI x86_64-efi) and grub.cfg =="
chroot "$MNT" /bin/bash -c '
  set -e
  export PATH=/usr/sbin:/usr/bin:/sbin:/bin
  grub-install --target=i386-pc --boot-directory=/boot \
    --modules="part_msdos part_gpt ext2 search search_fs_file search_label" '"$LOOP"'
  grub-install --target=x86_64-efi --efi-directory=/boot/efi \
    --bootloader-id=virtagentos --removable --no-nvram
  update-grub
' > "$ROOT/logs/debian-disk-grub.log" 2>&1 || { tail -40 "$ROOT/logs/debian-disk-grub.log" >&2; exit 1; }
grep -q "root=UUID=$ROOT_UUID" "$MNT/boot/grub/grub.cfg" || {
  echo "grub.cfg 未包含预期的 root UUID ($ROOT_UUID)" >&2; tail -20 "$MNT/boot/grub/grub.cfg" >&2; exit 1; }
ls -l "$MNT/boot/efi/EFI/BOOT/BOOTX64.EFI" >/dev/null 2>&1 || {
  echo "ESP 中缺少 BOOTX64.EFI" >&2; find "$MNT/boot/efi" -maxdepth 4 -type f >&2; exit 1; }

# sync and unmount cleanly (trap will also attempt unmounts).
sync
umount "$MNT/boot/efi"
umount "$MNT/dev"
umount "$MNT/proc"
umount "$MNT/sys"
umount "$MNT"
losetup -d "$LOOP"
LOOP=""

echo "== converting raw disk to compressed qcow2 =="
QCOW="$OUT_DIR/virtagentos-debian-${VERSION}-amd64.qcow2"
rm -f "$QCOW"
qemu-img convert -f raw -O qcow2 -c "$RAW" "$QCOW"
rm -f "$RAW"
sha256sum "$QCOW" > "$QCOW.sha256"
QCOW_SHA="$(sha256sum "$QCOW" | awk '{print $1}')"
QCOW_SIZE="$(stat -c %s "$QCOW")"
cat > "$OUT_DIR/disk-manifest.txt" <<EOF
VirtAgentOS Debian 13.8 (Trixie) amd64 persistent disk image
Built: $(date -u +%Y-%m-%dT%H:%M:%SZ)
Version: ${VERSION}
Base: Debian 13 Trixie minimal + Linux ${KVER}
Disk: GPT (1 MiB BIOS boot + 64 MiB EFI System Partition + ext4 root label virtagentos-root)
Boot: BIOS GRUB i386-pc + UEFI GRUB x86_64-efi (grub.cfg root=UUID=${ROOT_UUID})
Rootfs: ${ROOTFS}
Disk image: ${QCOW}  size=${QCOW_SIZE} bytes  sha256=${QCOW_SHA}
EOF
{
  grep -v '^Disk image:' "$OUT_DIR/release-manifest.txt" 2>/dev/null || true
  echo "Disk image: ${QCOW}  size=${QCOW_SIZE} bytes  sha256=${QCOW_SHA}"
} > "$OUT_DIR/release-manifest.tmp" && mv -f "$OUT_DIR/release-manifest.tmp" "$OUT_DIR/release-manifest.txt"
echo "== Debian persistent disk build complete =="
cat "$OUT_DIR/disk-manifest.txt"
