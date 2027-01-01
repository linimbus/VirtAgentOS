#!/usr/bin/env python3
"""Verify the persistent Debian 13 disk image (BIOS + UEFI boot, services, apt, persistence)."""
import argparse
import os
import re
import select
import shutil
import subprocess
import sys
import tempfile
import time

OVMF_CANDIDATES = ("/usr/share/ovmf/OVMF.fd", "/usr/share/qemu/OVMF.fd", "/usr/share/OVMF/OVMF_X64.fd")


class DiskVM:
    def __init__(self, image, mode):
        args = [
            "qemu-system-x86_64", "-m", "2048", "-smp", "1",
            "-accel", "tcg", "-cpu", "qemu64",
            "-display", "none", "-no-reboot", "-monitor", "none",
            "-netdev", "user,id=n0", "-device", "virtio-net-pci,netdev=n0",
            "-drive", "file=%s,format=qcow2,if=virtio" % image,
            "-serial", "stdio",
        ]
        if mode == "uefi":
            ovmf = next((p for p in OVMF_CANDIDATES if os.path.isfile(p)), "")
            if not ovmf:
                raise RuntimeError("OVMF firmware not found")
            args += ["-bios", ovmf]
        else:
            args += ["-boot", "c"]
        if mode == "uefi":
            args += ["-boot", "c"]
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

    def wait_re(self, pattern, timeout):
        rx = re.compile(pattern)
        end = time.time() + timeout
        while time.time() < end:
            if rx.search(self.buf):
                return True
            self._pump(0.5)
        return False

    def wait_count(self, sub, n, timeout):
        end = time.time() + timeout
        while time.time() < end:
            if self.buf.count(sub) >= n:
                return True
            self._pump(0.5)
        return False

    def send(self, s):
        self.p.stdin.write(s.encode() if isinstance(s, str) else s)
        self.p.stdin.flush()

    def login(self, timeout=300):
        if not self.wait_re(rb"login:", timeout):
            raise TimeoutError("no login prompt")
        self.send("root\n")
        if not self.wait_re(rb"Password:", 20):
            raise TimeoutError("no password prompt")
        self.send("virtagent\n")
        if not self.wait_re(rb"[#\$]\s*$", 30):
            raise TimeoutError("login failed")
        self.buf = b""
        self.send("stty -echo\n")
        if not self.wait_re(rb"[#\$]\s*$", 15):
            time.sleep(0.5)
        time.sleep(0.2)
        self.buf = b""

    def run(self, cmd, timeout=120):
        marker = "DM%d" % int(time.time() * 1000000 % 1000000)
        self.send("echo %s; %s; echo %s\n" % (marker, cmd, marker))
        self.wait_count(marker.encode(), 2, timeout)
        time.sleep(0.15)
        data = self.buf.decode("utf-8", "replace").replace("\r", "")
        parts = data.split(marker)
        out = parts[1] if len(parts) >= 3 else data
        self.buf = b""
        return out

    def close(self, graceful=False):
        try:
            if graceful:
                try:
                    self.send("sync; poweroff -f\n")
                except Exception:
                    pass
                try:
                    self.p.wait(timeout=20)
                    return
                except Exception:
                    pass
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
            print("FAIL:", name, ("- " + str(detail).strip()[:400]) if detail else "")
        return bool(cond)

    def finish(self):
        print("DEBIAN-DISK-RESULT pass=%d fail=%d" % (self.p, self.f))
        return 0 if self.f == 0 else 1


def verify_mode(image, mode, ck, version, persistence=False, expect_wifi=False):
    vm = None
    try:
        vm = DiskVM(image, mode)
        vm.login(300)
        ck.check(True, "%s: persistent disk boots to login prompt" % mode)
        efi = vm.run("test -d /sys/firmware/efi && echo UEFI_OK || echo BIOS_MODE")
        if mode == "uefi":
            ck.check("UEFI_OK" in efi, "%s: booted via UEFI firmware" % mode, efi)
        else:
            ck.check("BIOS_MODE" in efi, "%s: booted via BIOS/GRUB" % mode, efi)
        rel = vm.run("cat /etc/os-release")
        ck.check('ID=debian' in rel and 'VERSION_ID="13"' in rel, "%s: Debian 13 (Trixie)" % mode, rel)
        un = vm.run("uname -r")
        ck.check(re.search(r"6\.12\.\d+.*amd64", un) is not None, "%s: Linux 6.12 LTS kernel" % mode, un)
        svc = vm.run("systemctl is-active virtagentd libvirtd ssh NetworkManager systemd-resolved")
        ck.check([x.strip() for x in svc.splitlines() if x.strip()] == ["active"] * 5,
                 "%s: systemd services active (virtagentd/libvirtd/ssh/NetworkManager/resolved)" % mode, svc)
        failed = vm.run("systemctl --no-pager --failed --plain", 30)
        ck.check("0 loaded units listed" in failed, "%s: no failed systemd units" % mode, failed)
        health = vm.run("curl -s http://127.0.0.1:8080/api/v1/health")
        ck.check('"product":"VirtAgentOS"' in health and '"status":"ok"' in health,
                 "%s: virtagentd health API ok" % mode, health)
        mon = vm.run(
            "curl -s -c /tmp/va-mon.cookie -X POST http://127.0.0.1:8080/api/v1/auth/login -H 'Content-Type: application/json' -d '{\"username\":\"admin\",\"password\":\"virtagent123\"}' >/dev/null; "
            "curl -s -b /tmp/va-mon.cookie http://127.0.0.1:8080/api/v1/monitor/snapshot > /tmp/va-mon.json; "
            "jq -e '.cpu.logicalCores >= 1 and .cpu.frequencyMhz > 0 and .memory.totalBytes > 0 and (.disk.filesystems|length) >= 1 and (.settings.sqliteVersion|startswith(\"3.\")) and (.config.system.monitorIntervalSeconds >= 1)' /tmp/va-mon.json >/dev/null && echo MONITOR_OK; "
            "test -f /var/lib/virtagentos/monitor.db && echo DB_OK; "
            "curl -s -b /tmp/va-mon.cookie -X POST http://127.0.0.1:8080/api/v1/monitor/sample >/dev/null; "
            "curl -s -b /tmp/va-mon.cookie 'http://127.0.0.1:8080/api/v1/monitor/history?window=15m' | jq -e '(.points|length) >= 1' >/dev/null && echo HIST_OK; "
            "rm -f /tmp/va-mon.cookie /tmp/va-mon.json",
            60)
        ck.check("MONITOR_OK" in mon and "DB_OK" in mon and "HIST_OK" in mon,
                 "%s: system monitor API + SQLite history work on persistent disk" % mode, mon)
        upd = vm.run("apt-get update 2>&1 | tail -3", 150)
        ck.check("Reading package lists" in upd and "Failed to fetch" not in upd,
                 "%s: apt-get update succeeds" % mode, upd)
        policy = vm.run("apt-cache policy virtagentos")
        ck.check("file:/opt/virtagentos/apt" in policy and ("Installed: %s" % version) in policy,
                 "%s: apt sees VirtAgentOS local repository" % mode, policy)
        inst = vm.run("DEBIAN_FRONTEND=noninteractive apt-get install --reinstall -y virtagentos 2>&1 | tail -3", 150)
        ck.check("Setting up virtagentos" in inst, "%s: apt reinstall/upgrade works" % mode, inst)
        cli = vm.run("virtagent --server http://127.0.0.1:8080 login -u admin -p virtagent123 >/dev/null && virtagent --server http://127.0.0.1:8080 vm list")
        ck.check("暂无虚拟机" in cli or "NAME" in cli or '"vms"' in cli, "%s: CLI login + vm list works" % mode, cli)
        if expect_wifi:
            wifi = vm.run(
                "for p in firmware-iwlwifi firmware-atheros firmware-realtek firmware-brcm80211 firmware-mediatek firmware-misc-nonfree firmware-libertas firmware-ti-connectivity firmware-zd1211 atmel-firmware wireless-regdb wpasupplicant iw rfkill; do "
                "dpkg-query -W -f='${Status}' $p 2>/dev/null | grep -q 'install ok installed' || echo MISSING_PKG:$p; done; "
                "for d in /lib/firmware/iwlwifi-*.ucode /lib/firmware/ath10k /lib/firmware/ath11k /lib/firmware/ath12k /lib/firmware/rtw88 /lib/firmware/rtw89 /lib/firmware/rtlwifi /lib/firmware/mediatek /lib/firmware/brcm /lib/firmware/mrvl /lib/firmware/regulatory.db; do "
                "ls -d $d >/dev/null 2>&1 || echo MISSING_FW:$d; done; "
                "for t in wpa_supplicant wpa_cli iw rfkill nmcli; do command -v $t >/dev/null 2>&1 || echo MISSING_TOOL:$t; done; "
                "for m in iwlwifi mt7921e ath11k_pci rtw89_pci brcmfmac; do modinfo $m >/dev/null 2>&1 || echo MISSING_MOD:$m; done; "
                "echo WIFI_DONE", 90)
            ck.check("WIFI_DONE" in wifi and "MISSING_" not in wifi,
                     "%s: WiFi disk release has NetworkManager/nmcli + mainstream WiFi firmware/modules/tools" % mode, wifi)
        else:
            absent = vm.run(
                "for p in firmware-iwlwifi firmware-atheros firmware-realtek firmware-brcm80211 firmware-mediatek firmware-misc-nonfree firmware-libertas firmware-ti-connectivity firmware-zd1211 atmel-firmware wireless-regdb wpasupplicant iw rfkill; do "
                "dpkg-query -W -f='${Status}' $p 2>/dev/null | grep -q 'install ok installed' && echo PRESENT_PKG:$p; done; "
                "ls /lib/firmware/iwlwifi-*.ucode >/dev/null 2>&1 && echo PRESENT_FW:iwlwifi; "
                "for t in wpa_supplicant wpa_cli iw rfkill; do command -v $t >/dev/null 2>&1 && echo PRESENT_TOOL:$t; done; "
                "command -v nmcli >/dev/null 2>&1 || echo MISSING_NMCLI; "
                "echo WIFI_STD_DONE", 60)
            ck.check("WIFI_STD_DONE" in absent and "PRESENT_" not in absent and "MISSING_NMCLI" not in absent,
                     "%s: standard disk release has NetworkManager/nmcli and excludes WiFi firmware/tools" % mode, absent)
        if persistence:
            vm.run("echo persisted-$(date +%s) > /root/virtagentos-persist-marker; sync", 30)
            marker = vm.run("cat /root/virtagentos-persist-marker").strip()
            ck.check(marker.startswith("persisted-"), "%s: wrote persistence marker" % mode, marker)
            vm.close(graceful=True)
            vm = None
            vm2 = DiskVM(image, mode)
            try:
                vm2.login(300)
                marker2 = vm2.run("cat /root/virtagentos-persist-marker 2>/dev/null").strip()
                ck.check(marker2 == marker and marker2.startswith("persisted-"),
                         "%s: marker persists across reboot of disk image" % mode, marker2)
                lists = vm2.run("ls /var/lib/apt/lists | head -3")
                ck.check("debian" in lists or "mirrors" in lists or len(lists.strip()) > 0,
                         "%s: apt lists persist across reboot" % mode, lists)
                dp = vm2.run("dpkg-query -W -f='${Status}' virtagentos")
                ck.check("install ok installed" in dp, "%s: virtagentos package persists across reboot" % mode, dp)
            finally:
                vm2.close()
            return
    except Exception as e:
        ck.check(False, "%s: exception %s" % (mode, str(e).splitlines()[0]))
    finally:
        if vm:
            vm.close(graceful=True)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--image", default=os.path.join(os.path.dirname(__file__), "..", "artifacts", "debian", "virtagentos-debian-0.1.0-amd64.qcow2"))
    ap.add_argument("--version", default=os.path.join(os.path.dirname(__file__), "..", "VERSION"))
    ap.add_argument("--skip-bios", action="store_true")
    ap.add_argument("--skip-uefi", action="store_true")
    ap.add_argument("--skip-persistence", action="store_true")
    ap.add_argument("--wifi", action="store_true", help="expect the separate WiFi release (WiFi firmware/tools present)")
    args = ap.parse_args()
    img = os.path.abspath(args.image)
    if not os.path.isfile(img):
        print("disk image not found:", img)
        return 2
    version = open(args.version, encoding="utf-8").read().strip() if os.path.isfile(args.version) else "0.1.0"
    workdir = tempfile.mkdtemp(prefix="virtagent-debian-disk-test-")
    work_img = os.path.join(workdir, "disk.qcow2")
    shutil.copyfile(img, work_img)
    try:
        ck = Checker()
        # Persistence test runs on UEFI; BIOS tested for boot/services/apt without extra reboot.
        if not args.skip_bios:
            verify_mode(work_img, "bios", ck, version, persistence=False, expect_wifi=args.wifi)
        if not args.skip_uefi:
            verify_mode(work_img, "uefi", ck, version, persistence=not args.skip_persistence, expect_wifi=args.wifi)
        return ck.finish()
    finally:
        shutil.rmtree(workdir, ignore_errors=True)


if __name__ == "__main__":
    sys.exit(main())
