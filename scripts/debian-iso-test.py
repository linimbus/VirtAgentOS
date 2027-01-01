#!/usr/bin/env python3
"""Serial QEMU verification for the Debian 13 (Trixie) VirtAgentOS live ISO.

Checks BIOS and UEFI boot, Linux 6.12 kernel, systemd services, virtagentd API,
libvirt, apt sources and the local VirtAgentOS apt repository.

Usage: python3 scripts/debian-iso-test.py --iso artifacts/debian/virtagentos-debian-0.1.0-amd64.iso
"""
import argparse
import os
import re
import select
import subprocess
import sys
import time

OVMF_CANDIDATES = (
    "/usr/share/ovmf/OVMF.fd",
    "/usr/share/qemu/OVMF.fd",
    "/usr/share/OVMF/OVMF_X64.fd",
)


class QemuSerial:
    def __init__(self, iso, mode):
        args = [
            "qemu-system-x86_64", "-m", "2048", "-smp", "1",
            "-accel", "tcg", "-cpu", "qemu64",
            "-display", "none", "-no-reboot", "-monitor", "none",
            "-netdev", "user,id=n0", "-device", "virtio-net-pci,netdev=n0",
            "-serial", "stdio",
        ]
        if mode == "uefi":
            ovmf = next((p for p in OVMF_CANDIDATES if os.path.isfile(p)), "")
            if not ovmf:
                raise RuntimeError("OVMF firmware not found")
            args += ["-bios", ovmf]
        args += ["-cdrom", iso, "-boot", "d"]
        self.p = subprocess.Popen(args, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, bufsize=0)
        self.buf = b""

    def _pump(self, timeout):
        r, _, _ = select.select([self.p.stdout], [], [], timeout)
        if not r:
            return False
        d = os.read(self.p.stdout.fileno(), 4096)
        if not d:
            return False
        self.buf += d
        return True

    def wait_regex(self, pattern, timeout):
        rx = re.compile(pattern)
        deadline = time.time() + timeout
        while time.time() < deadline:
            if rx.search(self.buf):
                return True
            self._pump(0.5)
        return False

    def wait_count(self, sub, count, timeout):
        deadline = time.time() + timeout
        while time.time() < deadline:
            if self.buf.count(sub) >= count:
                return True
            self._pump(0.5)
        return False

    def send(self, data):
        self.p.stdin.write(data.encode() if isinstance(data, str) else data)
        self.p.stdin.flush()

    def login(self, timeout=300):
        if not self.wait_regex(rb"login:", timeout):
            raise TimeoutError("no login prompt")
        self.send("root\n")
        if not self.wait_regex(rb"Password:", 20):
            raise TimeoutError("no password prompt")
        self.send("virtagent\n")
        if not self.wait_regex(rb"[#\$]\s*$", 30):
            raise TimeoutError("root login failed")
        self.buf = b""
        self.send("stty -echo\n")
        if not self.wait_regex(rb"[#\$]\s*$", 15):
            time.sleep(0.5)
        time.sleep(0.2)
        self.buf = b""

    def run(self, cmd, timeout=90):
        marker = "DMRK%d" % int(time.time() * 1000000 % 1000000)
        self.send("echo %s; %s; echo %s\n" % (marker, cmd, marker))
        self.wait_count(marker.encode(), 2, timeout)
        time.sleep(0.15)
        out = self.buf.decode("utf-8", "replace").replace("\r", "")
        # strip markers and prompt noise
        parts = out.split(marker)
        text = parts[1] if len(parts) >= 3 else out
        self.buf = b""
        return text

    def close(self):
        try:
            self.p.terminate()
            self.p.wait(timeout=5)
        except Exception:
            try:
                self.p.kill()
            except Exception:
                pass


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
        print("DEBIAN-ISO-RESULT pass=%d fail=%d" % (self.p, self.f))
        return 0 if self.f == 0 else 1


def test_mode(iso, mode, ck, expect_version, expect_wifi):
    label = mode
    q = None
    try:
        q = QemuSerial(iso, mode)
        q.login(300)
        ck.check(True, "%s: booted to login prompt" % label)
        efi = q.run("test -d /sys/firmware/efi && echo UEFI_OK || echo BIOS_MODE")
        if mode == "uefi":
            ck.check("UEFI_OK" in efi, "%s: booted via UEFI firmware" % label, efi)
        else:
            ck.check("BIOS_MODE" in efi, "%s: booted via legacy BIOS" % label, efi)
        rel = q.run("cat /etc/os-release")
        ck.check('ID=debian' in rel and 'VERSION_ID="13"' in rel and 'trixie' in rel.lower(),
                 "%s: Debian 13 (Trixie) userspace" % label, rel)
        uname = q.run("uname -r")
        ck.check(re.search(r"6\.12\.\d+.*amd64", uname) is not None,
                 "%s: Linux 6.12 LTS amd64 kernel" % label, uname)
        svc = q.run("systemctl is-active virtagentd libvirtd ssh NetworkManager systemd-resolved")
        lines = [x.strip() for x in svc.strip().splitlines() if x.strip()]
        ck.check(lines == ["active"] * 5, "%s: systemd services active (virtagentd/libvirtd/ssh/NetworkManager/resolved)" % label, svc)
        failed = q.run("systemctl --no-pager --failed --plain", 30)
        ck.check("0 loaded units listed" in failed, "%s: no failed systemd units" % label, failed)
        health = q.run("curl -s http://127.0.0.1:8080/api/v1/health")
        ck.check('"product":"VirtAgentOS"' in health and '"status":"ok"' in health and '"libvirtVersion"' in health,
                 "%s: virtagentd health API reports ok + libvirt" % label, health)
        mon = q.run(
            "curl -s -c /tmp/va-mon.cookie -X POST http://127.0.0.1:8080/api/v1/auth/login -H 'Content-Type: application/json' -d '{\"username\":\"admin\",\"password\":\"virtagent123\"}' >/dev/null; "
            "curl -s -b /tmp/va-mon.cookie http://127.0.0.1:8080/api/v1/monitor/snapshot > /tmp/va-mon.json; "
            "jq -e '.cpu.logicalCores >= 1 and .cpu.frequencyMhz > 0 and .memory.totalBytes > 0 and (.disk.filesystems|length) >= 1 and (.settings.sqliteVersion|startswith(\"3.\")) and (.config.system.monitorIntervalSeconds >= 1)' /tmp/va-mon.json >/dev/null && echo MONITOR_OK; "
            "test -f /var/lib/virtagentos/monitor.db && echo DB_OK; "
            "curl -s -b /tmp/va-mon.cookie -X POST http://127.0.0.1:8080/api/v1/monitor/sample >/dev/null; "
            "curl -s -b /tmp/va-mon.cookie 'http://127.0.0.1:8080/api/v1/monitor/history?window=15m' | jq -e '(.points|length) >= 1' >/dev/null && echo HIST_OK; "
            "rm -f /tmp/va-mon.cookie /tmp/va-mon.json",
            60)
        ck.check("MONITOR_OK" in mon and "DB_OK" in mon and "HIST_OK" in mon,
                 "%s: system monitor API + SQLite history work in live system" % label, mon)
        pkg = q.run("dpkg-query -W -f='${Version}' virtagentos")
        ck.check(pkg.strip() == expect_version, "%s: virtagentos .deb installed (%s)" % (label, expect_version), pkg)
        upd = q.run("apt-get update 2>&1 | tail -4", 120)
        ck.check("Reading package lists" in upd and "Failed to fetch" not in upd,
                 "%s: apt-get update succeeds (Debian mirror + local repo)" % label, upd)
        policy = q.run("apt-cache policy virtagentos")
        ck.check("file:/opt/virtagentos/apt" in policy and ("Installed: %s" % expect_version) in policy
                 and ("Candidate: %s" % expect_version) in policy,
                 "%s: apt sees VirtAgentOS package + local apt repository" % label, policy)
        reinst = q.run("DEBIAN_FRONTEND=noninteractive apt-get install --reinstall -y virtagentos 2>&1 | tail -4", 120)
        ck.check("Setting up virtagentos" in reinst,
                 "%s: apt-get install/reinstall virtagentos succeeds" % label, reinst)
        cli = q.run("virtagent --server http://127.0.0.1:8080 login -u admin -p virtagent123 >/dev/null && virtagent --server http://127.0.0.1:8080 vm list")
        ck.check("暂无虚拟机" in cli or "NAME" in cli or '"vms"' in cli,
                 "%s: CLI login and vm list work" % label, cli)
        tools = q.run("test -d /data && echo DATA_OK; test -x /usr/sbin/virtagent-install && virtagent-install --help | grep -q 'root-fs' && virtagent-install --help | grep -q -- '--ssh-key-source' && echo INSTALLER_OK; for t in sfdisk parted sgdisk gdisk fdisk mkfs.ext4 mkfs.xfs mkfs.btrfs mkfs.vfat lsblk blkid wipefs grub-install nmcli ping curl; do command -v $t >/dev/null 2>&1 || echo MISSING:$t; done; echo TOOLS_DONE", 60)
        ck.check("DATA_OK" in tools and "INSTALLER_OK" in tools and "MISSING:" not in tools and "TOOLS_DONE" in tools,
                 "%s: /data, custom installer, disk/filesystem/network tools and nmcli present" % label, tools)
        tui = q.run("grep -q 'video=1024x768' /proc/cmdline && echo RES_OK; command -v whiptail >/dev/null 2>&1 && echo WHIPTAIL_OK; command -v genisoimage >/dev/null 2>&1 && echo GENISO_OK; test -e /usr/share/OVMF/OVMF_CODE_4M.fd && test -e /usr/share/OVMF/OVMF_VARS_4M.fd && echo OVMF_OK", 20)
        ck.check("RES_OK" in tui and "WHIPTAIL_OK" in tui and "GENISO_OK" in tui and "OVMF_OK" in tui,
                 "%s: 1024x768 resolution, whiptail TUI, OVMF firmware and genisoimage present" % label, tui)
        if expect_wifi:
            wifi = q.run(
                "for p in firmware-iwlwifi firmware-atheros firmware-realtek firmware-brcm80211 firmware-mediatek firmware-misc-nonfree firmware-libertas firmware-ti-connectivity firmware-zd1211 atmel-firmware wireless-regdb wpasupplicant iw rfkill; do "
                "dpkg-query -W -f='${Status}' $p 2>/dev/null | grep -q 'install ok installed' || echo MISSING_PKG:$p; done; "
                "for d in /lib/firmware/iwlwifi-*.ucode /lib/firmware/ath10k /lib/firmware/ath11k /lib/firmware/ath12k /lib/firmware/rtw88 /lib/firmware/rtw89 /lib/firmware/rtlwifi /lib/firmware/mediatek /lib/firmware/brcm /lib/firmware/mrvl /lib/firmware/regulatory.db; do "
                "ls -d $d >/dev/null 2>&1 || echo MISSING_FW:$d; done; "
                "for t in wpa_supplicant wpa_cli iw rfkill; do command -v $t >/dev/null 2>&1 || echo MISSING_TOOL:$t; done; "
                "for m in iwlwifi mt7921e ath11k_pci rtw89_pci brcmfmac; do modinfo $m >/dev/null 2>&1 || echo MISSING_MOD:$m; done; "
                "echo WIFI_DONE", 90)
            ck.check("WIFI_DONE" in wifi and "MISSING_" not in wifi,
                     "%s: WiFi release contains mainstream WiFi firmware, kernel modules and tools" % label, wifi)
        else:
            absent = q.run(
                "for p in firmware-iwlwifi firmware-atheros firmware-realtek firmware-brcm80211 firmware-mediatek firmware-misc-nonfree firmware-libertas firmware-ti-connectivity firmware-zd1211 atmel-firmware wireless-regdb wpasupplicant iw rfkill; do "
                "dpkg-query -W -f='${Status}' $p 2>/dev/null | grep -q 'install ok installed' && echo PRESENT_PKG:$p; done; "
                "ls /lib/firmware/iwlwifi-*.ucode >/dev/null 2>&1 && echo PRESENT_FW:iwlwifi; "
                "for t in wpa_supplicant wpa_cli iw rfkill; do command -v $t >/dev/null 2>&1 && echo PRESENT_TOOL:$t; done; "
                "echo WIFI_STD_DONE", 60)
            ck.check("WIFI_STD_DONE" in absent and "PRESENT_" not in absent,
                     "%s: standard release excludes WiFi firmware and tools" % label, absent)
        liveinst = q.run("systemctl is-active virtagent-install-tty1.service; systemctl show -p ConditionResult getty@tty1.service; systemctl is-active getty@tty1.service || true", 30)
        live_lines = liveinst.strip().splitlines()
        ck.check(len(live_lines) >= 3 and live_lines[0].strip() == "active" and
                 any("ConditionResult=no" in x for x in live_lines) and live_lines[-1].strip() == "inactive",
                 "%s: live ISO auto-starts installer on tty1 and suppresses getty@tty1" % label, liveinst)
        files = q.run(
            "echo filemgr-ok > /tmp/va-f.txt; "
            "curl -s -c /tmp/va.cookie -X POST http://127.0.0.1:8080/api/v1/auth/login -H 'Content-Type: application/json' -d '{\"username\":\"admin\",\"password\":\"virtagent123\"}' >/dev/null; "
            "curl -s -b /tmp/va.cookie -F 'file=@/tmp/va-f.txt;filename=va-file-test.txt' 'http://127.0.0.1:8080/api/v1/files/upload?path=' >/dev/null; "
            "curl -s -b /tmp/va.cookie 'http://127.0.0.1:8080/api/v1/files/download?path=va-file-test.txt' | grep -q 'filemgr-ok' && echo DL_OK; "
            "curl -s -b /tmp/va.cookie 'http://127.0.0.1:8080/api/v1/files?path=..%2Fetc' -o /dev/null -w 'TRAV=%{http_code}\\n'; "
            "curl -s -b /tmp/va.cookie -X DELETE 'http://127.0.0.1:8080/api/v1/files?path=va-file-test.txt' >/dev/null; "
            "curl -s -b /tmp/va.cookie 'http://127.0.0.1:8080/api/v1/files?path=' | grep -q 'va-file-test.txt' || echo CLEAN_OK",
            60)
        ck.check("DL_OK" in files and "TRAV=400" in files and "CLEAN_OK" in files,
                 "%s: Web file manager upload/download/traversal protection works in live system" % label, files)
    except Exception as e:
        ck.check(False, "%s: exception: %s" % (label, str(e).splitlines()[0]))
    finally:
        if q:
            q.close()


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--iso", default=os.path.join(os.path.dirname(__file__), "..", "artifacts", "debian", "virtagentos-debian-0.1.0-amd64.iso"))
    ap.add_argument("--version", default=os.path.join(os.path.dirname(__file__), "..", "VERSION"))
    ap.add_argument("--skip-bios", action="store_true")
    ap.add_argument("--skip-uefi", action="store_true")
    ap.add_argument("--wifi", action="store_true", help="expect the separate WiFi release (WiFi firmware/tools present)")
    args = ap.parse_args()
    iso = os.path.abspath(args.iso)
    if not os.path.isfile(iso):
        print("ISO not found:", iso)
        return 2
    expect_version = open(args.version, encoding="utf-8").read().strip() if os.path.isfile(args.version) else "0.1.0"
    ck = Checker()
    if not args.skip_bios:
        test_mode(iso, "bios", ck, expect_version, args.wifi)
    if not args.skip_uefi:
        test_mode(iso, "uefi", ck, expect_version, args.wifi)
    return ck.finish()


if __name__ == "__main__":
    sys.exit(main())
