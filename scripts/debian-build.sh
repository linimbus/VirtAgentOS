#!/bin/bash
# Build a Debian 13 (Trixie) amd64 minimal live system for VirtAgentOS.
# Standard outputs go to artifacts/debian/ (no WiFi firmware/tools).
# WiFi variant outputs go to artifacts/debian-wifi/ using debian/packages-wifi.txt.
#
# Requirements on the build host (Ubuntu/WSL or Debian):
#   mmdebstrap squashfs-tools xorriso isolinux syslinux-common dosfstools mtools
#   grub-efi-amd64-bin grub-pc-bin dpkg-dev apt-utils gzip
# Usage:
#   bash scripts/debian-build.sh [--clean] [--wifi|--variant standard|wifi]
#                                 [--mirror URL] [--security-mirror URL]
#                                 [--apt-repo-url URL] [--skip-rootfs-rebuild]
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
VERSION="$(cat "$ROOT/VERSION" 2>/dev/null || echo 0.1.0)"
LOG_DIR="$ROOT/logs"
MIRROR="${VIRTAGENT_DEBIAN_MIRROR:-http://mirrors.aliyun.com/debian}"
SECURITY_MIRROR="${VIRTAGENT_DEBIAN_SECURITY_MIRROR:-http://mirrors.aliyun.com/debian-security}"
APT_REPO_URL="${VIRTAGENT_APT_REPO_URL:-}"
VARIANT="${VIRTAGENT_DEBIAN_VARIANT:-standard}"
CLEAN=0
SKIP_ROOTFS=0

while [ $# -gt 0 ]; do
  case "$1" in
    --clean) CLEAN=1; shift ;;
    --skip-rootfs-rebuild) SKIP_ROOTFS=1; shift ;;
    --wifi) VARIANT=wifi; shift ;;
    --variant) [ $# -ge 2 ] || { echo "--variant requires standard or wifi" >&2; exit 2; }; VARIANT="$2"; shift 2 ;;
    --variant=*) VARIANT="${1#*=}"; shift ;;
    --mirror) MIRROR="$2"; shift 2 ;;
    --security-mirror) SECURITY_MIRROR="$2"; shift 2 ;;
    --apt-repo-url) APT_REPO_URL="$2"; shift 2 ;;
    -h|--help) sed -n '2,13p' "$0"; exit 0 ;;
    *) echo "未知参数: $1" >&2; exit 2 ;;
  esac
done

case "$VARIANT" in
  wifi)
    BUILD_DIR="$ROOT/build/debian-wifi"
    OUT_DIR="$ROOT/artifacts/debian-wifi"
    VARIANT_SUFFIX="-wifi"
    PACKAGES_EXTRA="$ROOT/debian/packages-wifi.txt"
    ;;
  standard)
    BUILD_DIR="$ROOT/build/debian"
    OUT_DIR="$ROOT/artifacts/debian"
    VARIANT_SUFFIX=""
    PACKAGES_EXTRA=""
    ;;
  *)
    echo "未知变体: $VARIANT（可选 standard 或 wifi）" >&2
    exit 2
    ;;
esac
ROOTFS="$BUILD_DIR/rootfs"

mkdir -p "$BUILD_DIR" "$OUT_DIR" "$LOG_DIR"

require_cmd() {
  command -v "$1" >/dev/null 2>&1 || {
    echo "缺少构建工具: $1" >&2
    echo "请安装: apt-get install -y mmdebstrap squashfs-tools xorriso isolinux syslinux-common dosfstools mtools grub-efi-amd64-bin grub-pc-bin dpkg-dev apt-utils gzip" >&2
    exit 1
  }
}
for t in mmdebstrap mksquashfs xorriso mcopy mkfs.vfat grub-mkimage dpkg-deb dpkg-scanpackages apt-ftparchive gzip; do require_cmd "$t"; done

echo "== [1/5] build Go binaries =="
make -C "$ROOT" build-go >"$LOG_DIR/debian-build-go.log" 2>&1
for b in virtagentd virtagent virtagent-fetch; do
  [ -x "$ROOT/artifacts/bin/$b" ] || { echo "缺少 $ROOT/artifacts/bin/$b"; exit 1; }
done

echo "== [2/5] build virtagentos Debian package (.deb) =="
PKG_ROOT="$BUILD_DIR/pkg-root"
rm -rf "$PKG_ROOT"
install -d -m 0755 "$PKG_ROOT/DEBIAN" \
  "$PKG_ROOT/usr/bin" "$PKG_ROOT/usr/sbin" "$PKG_ROOT/usr/libexec/virtagentos" \
  "$PKG_ROOT/etc/virtagentos" "$PKG_ROOT/usr/lib/systemd/system" \
  "$PKG_ROOT/usr/share/doc/virtagentos"
install -m 0755 "$ROOT/artifacts/bin/virtagentd" "$PKG_ROOT/usr/bin/virtagentd"
install -m 0755 "$ROOT/artifacts/bin/virtagent" "$PKG_ROOT/usr/bin/virtagent"
install -m 0755 "$ROOT/artifacts/bin/virtagent-fetch" "$PKG_ROOT/usr/bin/virtagent-fetch"
install -m 0755 "$ROOT/scripts/virtagent-update" "$PKG_ROOT/usr/libexec/virtagentos/virtagent-update"
install -m 0755 "$ROOT/scripts/virtagent-install" "$PKG_ROOT/usr/sbin/virtagent-install"
install -m 0755 "$ROOT/scripts/qemu-ifup" "$PKG_ROOT/usr/libexec/virtagentos/qemu-ifup"
install -m 0755 "$ROOT/scripts/qemu-ifdown" "$PKG_ROOT/usr/libexec/virtagentos/qemu-ifdown"
install -m 0644 "$ROOT/debian/virtagentd.service" "$PKG_ROOT/usr/lib/systemd/system/virtagentd.service"
install -m 0644 "$ROOT/debian/virtagentos.conf" "$PKG_ROOT/etc/virtagentos/virtagentos.conf"
printf '%s\n' "$VERSION" > "$PKG_ROOT/etc/virtagentos/version"
chmod 0644 "$PKG_ROOT/etc/virtagentos/version"
install -m 0644 "$ROOT/debian/pkg/postinst" "$PKG_ROOT/DEBIAN/postinst"
install -m 0644 "$ROOT/debian/pkg/prerm" "$PKG_ROOT/DEBIAN/prerm"
install -m 0644 "$ROOT/debian/pkg/postrm" "$PKG_ROOT/DEBIAN/postrm"
chmod 0755 "$PKG_ROOT/DEBIAN/postinst" "$PKG_ROOT/DEBIAN/prerm" "$PKG_ROOT/DEBIAN/postrm"
printf '%s\n' "/etc/virtagentos/virtagentos.conf" > "$PKG_ROOT/DEBIAN/conffiles"
cat > "$PKG_ROOT/DEBIAN/control" <<EOF
Package: virtagentos
Version: ${VERSION}
Section: admin
Priority: optional
Architecture: amd64
Maintainer: VirtAgentOS <virtagentos@local>
Depends: libvirt-daemon-system, libvirt-clients, qemu-system-x86, qemu-utils, ovmf, genisoimage, iproute2, iputils-ping, bridge-utils, jq, unzip, curl, ca-certificates, systemd, parted, gdisk, xfsprogs, btrfs-progs, dosfstools, e2fsprogs, util-linux, whiptail, fdisk, grub-efi-amd64-bin, grub-pc-bin, grub2-common
Description: VirtAgentOS management daemon, CLI and Web console
 VirtAgentOS virtualization management platform (virtagentd, virtagent CLI,
 Web console, VNC proxy and update helpers) packaged for Debian 13.
EOF
cat > "$PKG_ROOT/usr/share/doc/virtagentos/copyright" <<'EOF'
VirtAgentOS - internal distribution package
EOF
DEB="$OUT_DIR/virtagentos_${VERSION}_amd64.deb"
dpkg-deb --root-owner-group -b "$PKG_ROOT" "$DEB" >/dev/null
echo "package: $DEB"

echo "== [3/5] build APT repository metadata (apt update/upgrade source) =="
APT_REPO="$BUILD_DIR/apt-repo"
rm -rf "$APT_REPO"
mkdir -p "$APT_REPO"
cp -f "$DEB" "$APT_REPO/"
(
  cd "$APT_REPO"
  dpkg-scanpackages -m . > Packages
  gzip -9c Packages > Packages.gz
  apt-ftparchive \
    -o APT::FTPArchive::Release::Origin=VirtAgentOS \
    -o APT::FTPArchive::Release::Label=VirtAgentOS \
    -o APT::FTPArchive::Release::Suite=stable \
    -o APT::FTPArchive::Release::Codename=virtagentos \
    -o APT::FTPArchive::Release::Architectures=amd64 \
    -o APT::FTPArchive::Release::Components=main \
    release . > Release
)
rm -rf "$OUT_DIR/apt-repo"
cp -a "$APT_REPO" "$OUT_DIR/apt-repo"
echo "apt repo: $OUT_DIR/apt-repo"

echo "== [4/5] build Debian 13 (Trixie) rootfs =="
if [ "$CLEAN" = "1" ]; then
  rm -rf "$ROOTFS" "$BUILD_DIR/iso-tree" "$BUILD_DIR/fat.efi" "$BUILD_DIR/bootx64.efi"
fi
# Ensure the host Debian archive keyring understands Trixie (13.x) subkeys.
KEYRING="/usr/share/keyrings/debian-archive-keyring.gpg"
if [ ! -f "$KEYRING" ] || ! gpg --no-default-keyring --keyring "$KEYRING" --list-keys 2>/dev/null | grep -q '762F67A0B2C39DE4'; then
  if [ -f "$ROOT/debian/debian-archive-keyring.gpg" ]; then
    cp -n "$KEYRING" "$KEYRING.bak-virtagentos" 2>/dev/null || true
    cp -f "$ROOT/debian/debian-archive-keyring.gpg" "$KEYRING"
  fi
fi
if [ ! -f "$ROOTFS/.virtagentos-debian-rootfs" ]; then
  if [ "$SKIP_ROOTFS" = "1" ] && [ -d "$ROOTFS" ]; then
    echo "reusing existing rootfs $ROOTFS"
  else
    rm -rf "$ROOTFS"
    PKG_LINES="$(grep -vE '^\s*(#|$)' "$ROOT/debian/packages.txt")"
    if [ -n "$PACKAGES_EXTRA" ] && [ -f "$PACKAGES_EXTRA" ]; then
      PKG_LINES="${PKG_LINES}"$'\n'"$(grep -vE '^\s*(#|$)' "$PACKAGES_EXTRA")"
    fi
    PKGS="$(printf '%s\n' "$PKG_LINES" | tr '\n' ',' | sed 's/,$//')"
    echo "mmdebstrap trixie amd64 -> $ROOTFS (mirror=$MIRROR, variant=$VARIANT)"
    if ! mmdebstrap \
      --variant=minbase \
      --architectures=amd64 \
      --components="main,contrib,non-free-firmware" \
      --aptopt='Apt::Install-Recommends "false"' \
      --include="$PKGS" \
      trixie "$ROOTFS" "$MIRROR" >"$LOG_DIR/debian-mmdebstrap.log" 2>&1; then
      tail -40 "$LOG_DIR/debian-mmdebstrap.log" >&2
      exit 1
    fi
  fi
fi

echo "== [5/5] customize rootfs + build live hybrid ISO =="
PAYLOAD="$ROOTFS/tmp/virtagentos-payload"
rm -rf "$PAYLOAD"
mkdir -p "$PAYLOAD"
cp -f "$DEB" "$PAYLOAD/"
cp -a "$APT_REPO" "$PAYLOAD/apt-repo"
cp -f "$ROOT/debian/install-in-rootfs.sh" "$PAYLOAD/install-in-rootfs.sh"
printf '%s\n' "$MIRROR" > "$PAYLOAD/debian-mirror"
printf '%s\n' "$SECURITY_MIRROR" > "$PAYLOAD/debian-security-mirror"
[ -n "$APT_REPO_URL" ] && printf '%s\n' "$APT_REPO_URL" > "$PAYLOAD/apt-repo-url"
# update-initramfs inside chroot works without /proc mounted; keep host resolv.conf for apt.
if [ -f /etc/resolv.conf ]; then cp -f /etc/resolv.conf "$ROOTFS/etc/resolv.conf" 2>/dev/null || true; fi
chroot "$ROOTFS" /bin/bash /tmp/virtagentos-payload/install-in-rootfs.sh >"$LOG_DIR/debian-customize.log" 2>&1 || {
  tail -50 "$LOG_DIR/debian-customize.log" >&2; exit 1; }
touch "$ROOTFS/.virtagentos-debian-rootfs"

KERNEL_IMG="$(ls "$ROOTFS"/boot/vmlinuz-* 2>/dev/null | head -1 || true)"
INITRD_IMG="$(ls "$ROOTFS"/boot/initrd.img-* 2>/dev/null | head -1 || true)"
[ -n "$KERNEL_IMG" ] && [ -n "$INITRD_IMG" ] || { echo "rootfs 缺少内核/initrd"; ls -l "$ROOTFS/boot"; exit 1; }
KVER="$(basename "$KERNEL_IMG" | sed 's/^vmlinuz-//')"
echo "kernel: $(basename "$KERNEL_IMG")  initrd: $(basename "$INITRD_IMG")"

ISO_TREE="$BUILD_DIR/iso-tree"
rm -rf "$ISO_TREE"
mkdir -p "$ISO_TREE/live" "$ISO_TREE/isolinux" "$ISO_TREE/boot/grub"
cp -f "$KERNEL_IMG" "$ISO_TREE/live/vmlinuz"
cp -f "$INITRD_IMG" "$ISO_TREE/live/initrd.img"
cp -f /usr/lib/ISOLINUX/isolinux.bin "$ISO_TREE/isolinux/isolinux.bin"
cp -f /usr/lib/syslinux/modules/bios/ldlinux.c32 "$ISO_TREE/isolinux/ldlinux.c32"
cp -f "$ROOT/debian/isolinux.cfg" "$ISO_TREE/isolinux/isolinux.cfg"
cp -f "$ROOT/debian/grub-efi.cfg" "$ISO_TREE/boot/grub/grub.cfg"
echo "building live/filesystem.squashfs ..."
mksquashfs "$ROOTFS" "$ISO_TREE/live/filesystem.squashfs" -noappend -comp gzip -quiet >/dev/null

# EFI FAT image with GRUB2 x86_64-efi
EFI_IMG="$BUILD_DIR/fat.efi"
BOOTX64="$BUILD_DIR/bootx64.efi"
rm -f "$EFI_IMG" "$BOOTX64"
dd if=/dev/zero of="$EFI_IMG" bs=1M count=4 status=none
mkfs.vfat -n VIRTAGENTOS "$EFI_IMG" >/dev/null
mmd -i "$EFI_IMG" ::/EFI
mmd -i "$EFI_IMG" ::/EFI/BOOT
cp -f "$ROOT/debian/grub-efi-builtin.cfg" "$ROOTFS/tmp/grub-efi-builtin.cfg"
chroot "$ROOTFS" /usr/bin/grub-mkimage -d /usr/lib/grub/x86_64-efi -O x86_64-efi \
  -o /tmp/bootx64.efi -p /EFI/BOOT -c /tmp/grub-efi-builtin.cfg \
  boot linux fat part_msdos part_gpt normal efi_gop iso9660 search search_fs_file gzio zstd >/dev/null
cp -f "$ROOTFS/tmp/bootx64.efi" "$BOOTX64"
rm -f "$ROOTFS/tmp/grub-efi-builtin.cfg" "$ROOTFS/tmp/bootx64.efi"
mcopy -i "$EFI_IMG" "$BOOTX64" ::/EFI/BOOT/BOOTX64.EFI
mcopy -i "$EFI_IMG" "$ROOT/debian/grub-efi.cfg" ::/EFI/BOOT/grub.cfg
cp -f "$EFI_IMG" "$ISO_TREE/boot/fat.efi"

ISO="$OUT_DIR/virtagentos-debian-${VERSION}-amd64${VARIANT_SUFFIX}.iso"
ISO_TMP="$ISO.tmp"
rm -f "$ISO_TMP"
xorriso -as mkisofs -J -R -V VIRTAGENTOS \
  -isohybrid-mbr /usr/lib/ISOLINUX/isohdpfx.bin \
  -c isolinux/boot.cat \
  -b isolinux/isolinux.bin -no-emul-boot -boot-load-size 4 -boot-info-table \
  -eltorito-alt-boot -e boot/fat.efi -no-emul-boot \
  -isohybrid-gpt-basdat \
  -o "$ISO_TMP" "$ISO_TREE" >"$LOG_DIR/debian-xorriso.log" 2>&1
python3 "$ROOT/debian/patch-gpt-esp.py" "$ISO_TMP" $((4 * 1024 * 1024)) >>"$LOG_DIR/debian-xorriso.log" 2>&1
mv -f "$ISO_TMP" "$ISO"
sha256sum "$ISO" > "$ISO.sha256"
ISO_SHA="$(sha256sum "$ISO" | awk '{print $1}')"
ISO_SIZE="$(stat -c %s "$ISO")"
{
  echo "VirtAgentOS Debian 13.8 (Trixie) amd64 build"
  echo "Built: $(date -u +%Y-%m-%dT%H:%M:%SZ)"
  echo "Version: ${VERSION}"
  if [ "$VARIANT" = "wifi" ]; then
    echo "Variant: wifi (mainstream WiFi firmware and userspace tools)"
  else
    echo "Variant: standard (no WiFi firmware/tools; see the separate WiFi release)"
  fi
  echo "Base: Debian 13 Trixie minimal (debootstrap/mmdebstrap) + Linux ${KVER}"
  echo "Boot: BIOS/isolinux + UEFI/GRUB2 (El Torito + isohybrid GPT/MBR EFI System Partition)"
  echo "Installer: /usr/sbin/virtagent-install (guided tty1 wizard, custom partitions/manual disk tools/existing partitions, root password, NetworkManager per-NIC DHCP/static IP + primary NIC route metric, ping github.com connectivity check, root SSH public key lookup from GitHub/GitLab/Gitee/Codeberg/custom URL, automatic reboot, separate /data, root ext4/xfs/btrfs, data ext4/xfs/btrfs/vfat)"
  if [ "$VARIANT" = "wifi" ]; then
    echo "WiFi: mainstream firmware (Intel/Qualcomm Atheros/Realtek/Broadcom/MediaTek/Marvell/TI/ZD1211/Atmel) + kernel wireless modules + wpa_supplicant/iw/rfkill/wireless-regdb"
  fi
  echo "File manager root: /data (Web /api/v1/files*; only /data accessible)"
  echo "Updates: apt (Debian trixie/trixie-updates/trixie-security + local VirtAgentOS apt repo)"
  echo "Rootfs: ${ROOTFS}"
  echo "ISO:  ${ISO}  size=${ISO_SIZE} bytes  sha256=${ISO_SHA}"
  echo "DEB:  ${DEB}  sha256=$(sha256sum "$DEB" | awk '{print $1}')"
  echo "APT repo: ${OUT_DIR}/apt-repo"
} > "$OUT_DIR/release-manifest.txt"
echo "== Debian ISO build complete (${VARIANT}) =="
cat "$OUT_DIR/release-manifest.txt"
