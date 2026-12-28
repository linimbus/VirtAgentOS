#!/usr/bin/env python3
"""Boot a VirtAgentOS live ISO, install to a blank disk with custom partitions
and filesystems, then boot the installed disk and verify persistence.

Usage:
  python3 scripts/install-test.py --iso artifacts/...iso \
    --mode bios --root-fs ext4 --data-fs xfs --disk-size 6G --root-size 3G
  python3 scripts/install-test.py --iso artifacts/...iso \
    --mode uefi --boot uefi --layout gpt --root-fs btrfs --data-fs vfat
"""
import argparse
import http.server
import os
import re
import select
import shlex
import subprocess
import sys
import threading
import time

ANSI_RE = re.compile(rb"\x1b\[[0-9;?]*[ -/]*[@-~]")
FIXTURE_SSH_KEY = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIJLz9CYpI5MiRmlkh9pExaksiDBaLV7XV9+jBIWj5wsL virtagent-install-test@example"


class PubkeyFixtureHandler(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path == "/install-test.keys":
            body = (FIXTURE_SSH_KEY + "\n").encode()
            self.send_response(200)
            self.send_header("Content-Type", "text/plain; charset=utf-8")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)
        else:
            self.send_response(404)
            self.end_headers()

    def log_message(self, fmt, *args):
        pass
OVMF_CANDIDATES = (
    "/usr/share/ovmf/OVMF.fd",
    "/usr/share/qemu/OVMF.fd",
    "/usr/share/OVMF/OVMF_X64.fd",
    "/usr/share/OVMF/OVMF_CODE.fd",
)


class Serial:
    def __init__(self, iso, disk, mode, log_path, multi_nic=False):
        args = [
            "qemu-system-x86_64", "-m", "2048", "-smp", "1",
            "-accel", "tcg", "-cpu", "qemu64",
            "-display", "none", "-no-reboot", "-monitor", "none",
            "-serial", "stdio",
            "-netdev", "user,id=n0", "-device", "virtio-net-pci,netdev=n0",
        ]
        if multi_nic:
            args += ["-netdev", "user,id=n1", "-device", "virtio-net-pci,netdev=n1"]
        if mode == "uefi":
            ovmf = next((p for p in OVMF_CANDIDATES if os.path.isfile(p)), "")
            if not ovmf:
                raise RuntimeError("OVMF firmware not found")
            args += ["-bios", ovmf]
        if iso:
            args += ["-cdrom", iso, "-boot", "d"]
        args += ["-drive", f"file={disk},format=raw,if=virtio"]
        if not iso:
            args += ["-boot", "c"]
        self.log_path = log_path
        self.log = open(log_path, "wb")
        self.p = subprocess.Popen(args, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, bufsize=0)
        self.buf = b""

    def _pump(self, timeout):
        r, _, _ = select.select([self.p.stdout], [], [], timeout)
        if not r:
            return False
        d = os.read(self.p.stdout.fileno(), 4096)
        if not d:
            return False
        self.log.write(d)
        self.log.flush()
        self.buf += ANSI_RE.sub(b"", d)
        if len(self.buf) > 1_500_000:
            self.buf = self.buf[-800_000:]
        return True

    def wait(self, pattern, timeout, label=""):
        rx = re.compile(pattern.encode() if isinstance(pattern, str) else pattern)
        deadline = time.time() + timeout
        while time.time() < deadline:
            m = rx.search(self.buf)
            if m:
                return m
            if self.p.poll() is not None:
                break
            self._pump(0.5)
        tail = self.buf[-1800:].decode("utf-8", "replace")
        raise TimeoutError(f"timeout waiting for {label or pattern!r}; tail:\n{tail}")

    def send(self, data):
        if isinstance(data, str):
            data = data.encode()
        self.p.stdin.write(data)
        self.p.stdin.flush()

    def login(self, timeout=360, password="virtagent"):
        self.wait(r"login:", timeout, "login prompt")
        self.send("root\n")
        self.wait(r"Password:", 20, "password prompt")
        self.send(password + "\n")
        self.wait(r"root@[^\r\n]*[#\$]\s*$", 40, "shell prompt")
        self.buf = b""
        self.send("stty -echo\n")
        self.wait(r"root@[^\r\n]*[#\$]\s*$", 15, "shell prompt after stty")
        self.buf = b""

    def run(self, cmd, timeout=120):
        marker = "VAIT%08x" % (int(time.time() * 1000) & 0xFFFFFFFF)
        self.buf = b""
        self.send(f"echo {marker}; {cmd}; echo {marker}\n")
        ms = self.wait(f"{marker}\r?\n", 10, "start marker")
        # Keep only bytes after the start marker (the buffer may already contain
        # the end marker for very fast commands, so never use rfind here).
        self.buf = self.buf[ms.end():]
        m = self.wait(marker, timeout, "end marker")
        out = self.buf[:m.start()].decode("utf-8", "replace")
        self.buf = self.buf[m.end():]
        return out.replace("\r", "")

    def close(self):
        try:
            if self.p.poll() is None:
                self.p.terminate()
                try:
                    self.p.wait(timeout=5)
                except subprocess.TimeoutExpired:
                    self.p.kill()
        finally:
            self.log.close()


class Checker:
    def __init__(self):
        self.p = 0
        self.f = 0

    def check(self, cond, name, detail=""):
        if cond:
            self.p += 1
            print("PASS:", name)
        else:
            self.f += 1
            print("FAIL:", name, ("- " + str(detail).strip()[:500]) if detail else "")
        return bool(cond)

    def finish(self):
        print("INSTALL-TEST-RESULT pass=%d fail=%d" % (self.p, self.f))
        return 0 if self.f == 0 else 1


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--iso", required=True)
    ap.add_argument("--boot", default="bios", choices=["bios", "uefi"], help="installer/QEMU boot mode")
    ap.add_argument("--layout", default="", help="partition table (default mbr for bios, gpt for uefi)")
    ap.add_argument("--root-fs", default="ext4", choices=["ext4", "xfs", "btrfs"])
    ap.add_argument("--data-fs", default="xfs", choices=["ext4", "xfs", "btrfs", "vfat"])
    ap.add_argument("--disk-size", default="6G")
    ap.add_argument("--root-size", default="3G")
    ap.add_argument("--disk", default="")
    ap.add_argument("--root-password", default="VirtAgentRoot#2026", help="root password set during install and used for installed-system login")
    ap.add_argument("--multi-nic", action="store_true", help="attach two virtio NICs; second NIC configured static + first DHCP")
    ap.add_argument("--wifi", action="store_true", help="expect the separate WiFi release (WiFi firmware/tools present)")
    ap.add_argument("--log-dir", default=os.path.join(os.path.dirname(__file__), "..", "logs"))
    args = ap.parse_args()

    iso = os.path.abspath(args.iso)
    if not os.path.isfile(iso):
        print("ISO not found:", iso)
        return 2
    os.makedirs(args.log_dir, exist_ok=True)
    disk = os.path.abspath(args.disk) if args.disk else os.path.join(args.log_dir, "install-test-custom.img")
    if os.path.exists(disk):
        os.remove(disk)
    subprocess.check_call(["truncate", "-s", args.disk_size, disk])
    layout = args.layout or ("gpt" if args.boot == "uefi" else "mbr")
    tag = f"{args.boot}-{args.root_fs}-{args.data_fs}"
    ck = Checker()
    q = None
    fixture_server = http.server.ThreadingHTTPServer(("0.0.0.0", 0), PubkeyFixtureHandler)
    fixture_port = fixture_server.server_address[1]
    fixture_source = f"url:http://10.0.2.2:{fixture_port}/install-test.keys"
    threading.Thread(target=fixture_server.serve_forever, daemon=True).start()
    try:
        q = Serial(iso, disk, args.boot, os.path.join(args.log_dir, f"install-{tag}-live.log"), multi_nic=args.multi_nic)
        q.login()
        ck.check(True, f"{tag}: live ISO booted")
        tools = q.run("for t in sfdisk parted sgdisk gdisk fdisk mkfs.ext4 mkfs.xfs mkfs.btrfs mkfs.vfat lsblk blkid wipefs grub-install virtagent-install nmcli ping curl; do command -v $t >/dev/null 2>&1 || echo MISSING:$t; done; echo DONE", 60)
        ck.check("MISSING:" not in tools and "DONE" in tools, f"{tag}: disk management tools + installer + nmcli present", tools)
        data_dir = q.run("test -d /data && echo DATA_DIR_OK; virtagent-install --help | grep -q 'root-fs' && virtagent-install --help | grep -q -- '--ssh-key-source' && echo HELP_OK", 30)
        ck.check("DATA_DIR_OK" in data_dir and "HELP_OK" in data_dir, f"{tag}: /data directory and custom installer help", data_dir)
        nic_dhcp, nic_static, primary_nic = "", "", ""
        net_args = ""
        nics_out = q.run("for n in /sys/class/net/*; do t=$(cat $n/type 2>/dev/null); [ \"$t\" = 1 ] && basename $n; done | grep -Ev '^(lo|va-|virbr|tap|veth|docker)' | sort", 30)
        nics = [x.strip() for x in nics_out.splitlines() if x.strip() and ":" not in x]
        print("Detected guest NICs:", nics)
        if args.multi_nic:
            ck.check(len(nics) >= 2, f"{tag}: multi-NIC detected in live system", nics_out)
            if len(nics) >= 2:
                nic_dhcp, nic_static = nics[0], nics[1]
                # Pick the second NIC (static) as primary to prove explicit selection.
                primary_nic = nic_static
                net_args = f" --net {nic_dhcp}:dhcp --net '{nic_static}:static,10.20.30.40/24,10.20.30.1,223.5.5.5;1.1.1.1'"
        elif nics:
            ck.check(True, f"{tag}: NIC detected in live system", nics_out)
            primary_nic = nics[0]
        if primary_nic:
            net_args += f" --primary-nic {primary_nic}"
        install_cmd = (
            f"virtagent-install --yes --no-reboot --disk /dev/vda --boot {args.boot} --layout {layout} "
            f"--root-size {args.root_size} --root-fs {args.root_fs} --data-size rest --data-fs {args.data_fs} "
            f"--ssh-key-source {shlex.quote(fixture_source)} "
            f"--hostname virtagent-installed{net_args} --root-password {shlex.quote(args.root_password)}"
        )
        out = q.run(install_cmd, 900)
        if "Installation complete." not in out:
            ck.check(False, f"{tag}: installer completed", out)
        else:
            ck.check(True, f"{tag}: installer completed (custom partitions)")

        print("--- installer output tail ---")
        print("\n".join(out.splitlines()[-18:]))

        # Boot the installed disk (fresh QEMU, no ISO attached).
        q.close()
        q = Serial(None, disk, args.boot, os.path.join(args.log_dir, f"install-{tag}-installed.log"), multi_nic=args.multi_nic)
        q.login(420, password=args.root_password)
        ck.check(True, f"{tag}: installed system booted and logged in with configured root password")
        efi = q.run("test -d /sys/firmware/efi && echo UEFI_OK || echo BIOS_MODE", 30)
        if args.boot == "uefi":
            ck.check("UEFI_OK" in efi, f"{tag}: installed disk boots via UEFI", efi)
        else:
            ck.check("BIOS_MODE" in efi, f"{tag}: installed disk boots via BIOS", efi)
        rootfs = q.run("findmnt -no FSTYPE /", 30).strip()
        datafs = q.run("findmnt -no FSTYPE /data", 30).strip()
        src_root = q.run("findmnt -no SOURCE /", 30).strip()
        src_data = q.run("findmnt -no SOURCE /data", 30).strip()
        ck.check(rootfs == args.root_fs, f"{tag}: root filesystem is {args.root_fs}", rootfs)
        ck.check(datafs == args.data_fs, f"{tag}: /data filesystem is {args.data_fs}", datafs)
        ck.check(bool(src_root) and bool(src_data) and src_root != src_data, f"{tag}: / and /data are separate partitions", f"{src_root} vs {src_data}")
        fstab = q.run("cat /etc/fstab", 30)
        root_uuid = q.run("blkid -s UUID -o value $(findmnt -no SOURCE /)", 30).strip()
        data_uuid = q.run("blkid -s UUID -o value $(findmnt -no SOURCE /data)", 30).strip()
        ck.check(("UUID=%s / " % root_uuid) in fstab and ("UUID=%s /data " % data_uuid) in fstab,
                 f"{tag}: fstab uses root/data UUIDs", fstab)
        host = q.run("cat /etc/hostname", 30).strip()
        ck.check(host == "virtagent-installed", f"{tag}: hostname persisted", host)
        write = q.run("echo persisted > /data/install-test.txt && sync && cat /data/install-test.txt", 30)
        ck.check("persisted" in write, f"{tag}: /data is writable", write)
        cmdline = q.run("cat /proc/cmdline", 30)
        # Debian boots through initramfs with root=UUID; rootfstype is optional
        # when generated by update-grub, but must match when present.
        cmdline_ok = f"root=UUID={root_uuid}" in cmdline and (("rootfstype=" not in cmdline) or (f"rootfstype={args.root_fs}" in cmdline))
        ck.check(cmdline_ok, f"{tag}: kernel cmdline uses root UUID (and matching rootfstype when set)", cmdline)
        health = q.run("(curl -s http://127.0.0.1:8080/api/v1/health || wget -qO- http://127.0.0.1:8080/api/v1/health) 2>&1", 60)
        ck.check('"product":"VirtAgentOS"' in health or '"product": "VirtAgentOS"' in health,
                 f"{tag}: installed virtagentd API reachable", health)
        ak = q.run(
            "stat -c '%a' /root/.ssh /root/.ssh/authorized_keys 2>/dev/null | tr '\\n' ' '; echo; "
            "printf 'lines=%s\\n' $(wc -l < /root/.ssh/authorized_keys 2>/dev/null || echo 0); "
            "grep -Fq 'virtagent-install-test@example' /root/.ssh/authorized_keys && echo KEY_OK", 30)
        ck.check("700 600" in ak and "lines=1" in ak and "KEY_OK" in ak,
                 f"{tag}: non-interactive --ssh-key-source persisted to root authorized_keys (0700/0600)", ak)
        fsweb = q.run("ls -ld /data; cat /etc/virtagentos/virtagentos.conf | grep VIRTAGENT_FILE_ROOT", 30)
        ck.check("/data" in fsweb and "VIRTAGENT_FILE_ROOT=/data" in fsweb, f"{tag}: installed /data + file manager config", fsweb)
        if args.wifi:
            wifi = q.run(
                "for p in firmware-iwlwifi firmware-atheros firmware-realtek firmware-brcm80211 firmware-mediatek firmware-misc-nonfree firmware-libertas firmware-ti-connectivity firmware-zd1211 atmel-firmware wireless-regdb wpasupplicant iw rfkill; do "
                "dpkg-query -W -f='${Status}' $p 2>/dev/null | grep -q 'install ok installed' || echo MISSING_PKG:$p; done; "
                "for d in /lib/firmware/iwlwifi-*.ucode /lib/firmware/ath11k /lib/firmware/rtw89 /lib/firmware/mediatek /lib/firmware/brcm /lib/firmware/mrvl /lib/firmware/regulatory.db; do "
                "ls -d $d >/dev/null 2>&1 || echo MISSING_FW:$d; done; "
                "for t in wpa_supplicant wpa_cli iw rfkill nmcli; do command -v $t >/dev/null 2>&1 || echo MISSING_TOOL:$t; done; "
                "for m in iwlwifi mt7921e ath11k_pci rtw89_pci brcmfmac; do modinfo $m >/dev/null 2>&1 || echo MISSING_MOD:$m; done; "
                "echo WIFI_DONE", 90)
            ck.check("WIFI_DONE" in wifi and "MISSING_" not in wifi, f"{tag}: WiFi release installed system has NetworkManager/nmcli + mainstream WiFi firmware/modules/tools", wifi)
        else:
            absent = q.run(
                "for p in firmware-iwlwifi firmware-atheros firmware-realtek firmware-brcm80211 firmware-mediatek firmware-misc-nonfree firmware-libertas firmware-ti-connectivity firmware-zd1211 atmel-firmware wireless-regdb wpasupplicant iw rfkill; do "
                "dpkg-query -W -f='${Status}' $p 2>/dev/null | grep -q 'install ok installed' && echo PRESENT_PKG:$p; done; "
                "ls /lib/firmware/iwlwifi-*.ucode >/dev/null 2>&1 && echo PRESENT_FW:iwlwifi; "
                "for t in wpa_supplicant wpa_cli iw rfkill; do command -v $t >/dev/null 2>&1 && echo PRESENT_TOOL:$t; done; "
                "command -v nmcli >/dev/null 2>&1 || echo MISSING_NMCLI; "
                "echo WIFI_STD_DONE", 60)
            ck.check("WIFI_STD_DONE" in absent and "PRESENT_" not in absent and "MISSING_NMCLI" not in absent, f"{tag}: standard release installed system has NetworkManager/nmcli and excludes WiFi firmware/tools", absent)
        if primary_nic:
            pnic = q.run("cat /etc/virtagentos/primary-nic", 30).strip()
            ck.check(pnic == primary_nic, f"{tag}: primary NIC persisted ({primary_nic})", pnic)
            nm_ok = q.run("command -v nmcli >/dev/null 2>&1 && echo NMCLI_OK; systemctl is-active NetworkManager.service | grep -q active && echo NM_ACTIVE; test ! -e /etc/systemd/network/20-wired.network && echo LEGACY_REMOVED", 30)
            ck.check("NMCLI_OK" in nm_ok and "NM_ACTIVE" in nm_ok and "LEGACY_REMOVED" in nm_ok,
                     f"{tag}: NetworkManager active + nmcli available, no legacy networkd wildcard", nm_ok)
        if args.multi_nic and nic_dhcp and nic_static:
            # Verify per-NIC NetworkManager profiles and runtime addresses (DHCP + static).
            ifacecfg = q.run("for f in /etc/NetworkManager/system-connections/10-*.nmconnection; do [ -f \"$f\" ] && { echo \"== $f\"; cat \"$f\"; }; done; true", 30)
            static_cfg_ok = (
                f"interface-name={nic_static}" in ifacecfg and "address1=10.20.30.40/24,10.20.30.1" in ifacecfg
            )
            ck.check(static_cfg_ok,
                     f"{tag}: multi-NIC NetworkManager persists static IP/gateway for {nic_static}", ifacecfg)
            ck.check((f"interface-name={nic_dhcp}" in ifacecfg and "method=auto" in ifacecfg),
                     f"{tag}: multi-NIC NetworkManager persists DHCP for {nic_dhcp}", ifacecfg)
            # Primary NIC (static on nics[1]) gets metric 100; secondary DHCP gets metric 200.
            static_file = q.run(f"cat /etc/NetworkManager/system-connections/10-{nic_static}.nmconnection", 30)
            dhcp_file = q.run(f"cat /etc/NetworkManager/system-connections/10-{nic_dhcp}.nmconnection", 30)
            ck.check("route-metric=100" in static_file,
                     f"{tag}: primary NIC {nic_static} gets preferred route metric 100", static_file)
            ck.check("route-metric=200" in dhcp_file,
                     f"{tag}: secondary NIC {nic_dhcp} gets fallback DHCP route metric 200", dhcp_file)
            addr_static = q.run(f"i=0; while [ $i -lt 30 ]; do ip -color=never -4 addr show dev {nic_static} | grep -q '10.20.30.40' && break; i=$((i+1)); sleep 1; done; ip -color=never -4 addr show dev {nic_static}", 50)
            ck.check("10.20.30.40/24" in addr_static, f"{tag}: multi-NIC static IP active on {nic_static}", addr_static)
            addr_dhcp = q.run(f"i=0; while [ $i -lt 30 ]; do ip -color=never -4 addr show dev {nic_dhcp} | grep -q '10.0.2.' && break; i=$((i+1)); sleep 1; done; ip -color=never -4 addr show dev {nic_dhcp}", 50)
            ck.check("10.0.2." in addr_dhcp, f"{tag}: multi-NIC DHCP address active on {nic_dhcp}", addr_dhcp)
            dnscheck = q.run("cat /etc/NetworkManager/system-connections/10-*.nmconnection 2>/dev/null | grep '^dns=' || true", 30)
            ck.check(("223.5.5.5" in dnscheck) or ("1.1.1.1" in dnscheck), f"{tag}: multi-NIC static DNS configured", dnscheck)
            routes = q.run("i=0; while [ $i -lt 30 ]; do ip -color=never route show default | grep -q '10.20.30.1' && break; i=$((i+1)); sleep 1; done; ip -color=never route show default", 50)
            ck.check("via 10.20.30.1" in routes and "metric 100" in routes,
                     f"{tag}: default route prefers primary NIC {nic_static} (metric 100)", routes)
        try:
            q.run("sync; poweroff -f", 15)
        except Exception:
            pass
    except Exception as e:
        ck.check(False, f"{tag}: exception {str(e).splitlines()[0]}")
    finally:
        if q:
            q.close()
        fixture_server.shutdown()
        fixture_server.server_close()
    return ck.finish()


if __name__ == "__main__":
    sys.exit(main())
