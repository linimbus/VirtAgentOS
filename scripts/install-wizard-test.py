#!/usr/bin/env python3
"""End-to-end test of the interactive VirtAgentOS installer wizard.

Boots the live ISO BIOS with two virtio NICs + a blank disk, logs in on the
serial console, runs `virtagent-install` without arguments, answers every
wizard prompt (custom root/data sizes+filesystems, primary NIC + static/DHCP
network, hidden root password + confirmation, confirmation yes, skip reboot),
then boots the installed disk and verifies all settings persisted.

Usage:
  python3 scripts/install-wizard-test.py --iso artifacts/debian/virtagentos-debian-0.1.0-amd64.iso
"""
import argparse
import http.server
import os
import re
import select
import subprocess
import sys
import threading
import time

ANSI_RE = re.compile(
    rb"\x1b\[[0-9;?]*[ -/]*[@-~]"
    rb"|\x1b\][^\x07]*(?:\x07|\x1b\\)"
    rb"|\x1b[()][0-9A-Za-z]"
    rb"|\x1b[@-Z\\-_]"
    rb"|[\x0e\x0f]"
)
FIXTURE_SSH_KEY = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIJLz9CYpI5MiRmlkh9pExaksiDBaLV7XV9+jBIWj5wsL virtagent-wizard-test@example"


class PubkeyFixtureHandler(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path == "/wizard-test.keys":
            body = ("# synthetic public key fixture\n" + FIXTURE_SSH_KEY + "\ninvalid-key-line\n").encode()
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


class Serial:
    def __init__(self, iso, disk, log_path):
        args = [
            "qemu-system-x86_64", "-m", "2048", "-smp", "1",
            "-accel", "tcg", "-cpu", "qemu64",
            "-display", "none", "-no-reboot", "-monitor", "none",
            "-serial", "stdio",
            "-netdev", "user,id=n0", "-device", "virtio-net-pci,netdev=n0",
            "-netdev", "user,id=n1", "-device", "virtio-net-pci,netdev=n1",
        ]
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

    def expect(self, pattern, timeout, label=""):
        rx = re.compile(pattern.encode() if isinstance(pattern, str) else pattern)
        deadline = time.time() + timeout
        while time.time() < deadline:
            m = rx.search(self.buf)
            if m:
                out = self.buf[:m.end()].decode("utf-8", "replace").replace("\r", "")
                self.buf = self.buf[m.end():]
                return out
            if self.p.poll() is not None:
                break
            self._pump(0.5)
        tail = self.buf[-2500:].decode("utf-8", "replace")
        raise TimeoutError(f"timeout waiting for {label or pattern!r}; tail:\n{tail}")

    def drain(self, quiet=0.3, max_time=2.5, keep=False):
        """Drain pending output until the stream is quiet; return ANSI-stripped text."""
        end = time.time() + max_time
        last = time.time()
        while time.time() < end:
            if self._pump(0.05):
                last = time.time()
            elif time.time() - last >= quiet:
                break
            if self.p.poll() is not None:
                while self._pump(0.02):
                    pass
                break
        out = self.buf.decode("utf-8", "replace").replace("\r", "")
        if not keep:
            self.buf = b""
        return out

    def send(self, data):
        if isinstance(data, str):
            data = data.encode()
        self.p.stdin.write(data)
        self.p.stdin.flush()

    def tap(self, data):
        """Discard stale screen output, send keys, and wait briefly."""
        self.drain(quiet=0.25, max_time=2.5)
        self.buf = b""
        self.send(data)
        self._pump(0.08)

    def expect_screen(self, pattern, timeout=20, label="", settle=0.5):
        """Wait for pattern then capture the remainder of the freshly drawn TUI screen."""
        head = self.expect(pattern, timeout, label)
        rest = self.drain(quiet=settle, max_time=2.5)
        return head + rest

    def raw_has(self, needle):
        try:
            self.log.flush()
        except Exception:
            pass
        try:
            with open(self.log_path, "rb") as f:
                return needle in f.read()
        except OSError:
            return False

    def login(self, timeout=360, password="virtagent"):
        self.expect(r"login:", timeout, "login prompt")
        self.send("root\n")
        self.expect(r"Password:", 20, "password prompt")
        self.send(password + "\n")
        self.expect(r"root@[^\r\n]*[#\$]\s*$", 40, "shell prompt")
        self.send("stty -echo\n")
        self.expect(r"root@[^\r\n]*[#\$]\s*$", 10, "shell prompt after stty")
        self.buf = b""

    def run_collect(self, cmd, timeout=120):
        marker = "VAWZ%08x" % (int(time.time() * 1000) & 0xFFFFFFFF)
        self.buf = b""
        self.send(f"echo {marker}; {cmd}; echo {marker}\n")
        self.expect(f"{marker}\r?\n", 10, "start marker")
        out = self.expect(marker, timeout, "end marker")
        return out.split(marker)[0].replace("\r", "")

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
        print("INSTALL-WIZARD-RESULT pass=%d fail=%d" % (self.p, self.f))
        return 0 if self.f == 0 else 1


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--iso", required=True)
    ap.add_argument("--disk-size", default="6G")
    ap.add_argument("--root-password", default="WizardRoot2026")
    ap.add_argument("--manual", action="store_true", help="pre-partition disk and exercise manual partition reuse in the wizard")
    ap.add_argument("--log-dir", default=os.path.join(os.path.dirname(__file__), "..", "logs"))
    args = ap.parse_args()

    iso = os.path.abspath(args.iso)
    if not os.path.isfile(iso):
        print("ISO not found:", iso)
        return 2
    os.makedirs(args.log_dir, exist_ok=True)
    disk = os.path.join(args.log_dir, "install-wizard-manual-test.img" if args.manual else "install-wizard-test.img")
    if os.path.exists(disk):
        os.remove(disk)
    subprocess.check_call(["truncate", "-s", args.disk_size, disk])
    ck = Checker()
    q = None
    nics = []
    fixture_server = http.server.ThreadingHTTPServer(("0.0.0.0", 0), PubkeyFixtureHandler)
    fixture_port = fixture_server.server_address[1]
    fixture_url = f"http://10.0.2.2:{fixture_port}/wizard-test.keys"
    threading.Thread(target=fixture_server.serve_forever, daemon=True).start()
    tag = "wizard-manual" if args.manual else "wizard"
    live_log = "install-wizard-manual-live.log" if args.manual else "install-wizard-live.log"
    installed_log = "install-wizard-manual-installed.log" if args.manual else "install-wizard-installed.log"
    try:
        # ---- live ISO: drive the interactive wizard ----
        q = Serial(iso, disk, os.path.join(args.log_dir, live_log))
        q.login(360)
        ck.check(True, "wizard: live ISO booted and logged in with live default root password")
        live_svc = q.run_collect("systemctl is-active virtagent-install-tty1.service", 30)
        ck.check(live_svc.strip() == "active", "wizard: live ISO auto-starts installer service on tty1", live_svc)
        help_out = q.run_collect("virtagent-install --help | grep -q -- '--ssh-key-source' && echo SSH_KEY_HELP_OK", 20)
        ck.check("SSH_KEY_HELP_OK" in help_out, "wizard: installer --help documents --ssh-key-source", help_out)
        nics_out = q.run_collect("for n in /sys/class/net/*; do t=$(cat $n/type 2>/dev/null); [ \"$t\" = 1 ] && basename $n; done | grep -Ev '^(lo|va-|virbr|tap|veth|docker)' | sort", 30)
        nics = [x.strip() for x in nics_out.splitlines() if x.strip() and ":" not in x]
        print("Detected guest NICs:", nics)
        if not ck.check(len(nics) >= 2, "wizard: two guest NICs detected", nics_out):
            return ck.finish()
        nic_dhcp, nic_static = nics[0], nics[1]
        if args.manual:
            pre = q.run_collect(
                "printf 'label: dos\\nunit: sectors\\nstart=2048, size=6144000, type=83, bootable\\nstart=6293504, size=6287360, type=83\\n' | sfdisk --force /dev/vda >/dev/null && partprobe /dev/vda && udevadm settle && sleep 1 && lsblk -no NAME,SIZE /dev/vda",
                60)
            ck.check("vda1" in pre and "vda2" in pre,
                     "wizard: pre-created partitions for manual disk reuse", pre)

        cmdline = q.run_collect("cat /proc/cmdline", 20)
        ck.check("video=1024x768" in cmdline, "wizard: live ISO boots with 1024x768 console resolution", cmdline)
        fb_size = q.run_collect("cat /sys/class/graphics/fb0/virtual_size 2>/dev/null || true", 20).strip()
        ck.check(fb_size == "1024,768", "wizard: live ISO framebuffer resolution is 1024x768", fb_size)

        ENTER = "\r"
        DOWN = "\x1b[B"
        UP = "\x1b[A"
        q.send("virtagent-install\n")
        disk_list = q.expect_screen(r"Select target disk", 60, "disk selection menu")
        ck.check("/dev/vda" in disk_list, "wizard: TUI disk menu shows target disk /dev/vda", disk_list[-800:])
        ck.check("VirtAgentOS Installer - Debian 13 (Trixie)" in disk_list,
                 "wizard: Debian-installer style TUI backtitle rendered", disk_list[-800:])
        ck.check(q.raw_has(b"\x1b[44m"),
                 "wizard: Debian-installer style blue TUI colors rendered")
        q.tap(ENTER)  # select /dev/vda
        boot_menu = q.expect_screen(r"Boot mode", 20, "boot mode menu")
        ck.check("BIOS" in boot_menu and "UEFI" in boot_menu,
                 "wizard: TUI boot mode menu lists BIOS and UEFI", boot_menu[-800:])
        q.tap(ENTER)  # bios
        q.expect_screen(r"Partition table", 20, "layout menu")
        q.tap(ENTER)  # mbr
        q.expect_screen(r"Partitioning method", 20, "partition mode menu")
        if args.manual:
            q.tap(DOWN)
            q.tap(ENTER)  # manual
            manual_menu = q.expect_screen(r"Manual partitioning", 20, "manual disk tool menu")
            ck.check(all(x in manual_menu for x in ["parted", "fdisk", "gdisk", "sfdisk", "lsblk"]),
                     "wizard: TUI manual partitioning menu lists disk tools", manual_menu[-800:])
            q.tap(UP)  # default continue -> lsblk
            q.tap(ENTER)
            blk = q.expect_screen(r"Block devices", 20, "block device list")
            ck.check("vda1" in blk and "vda2" in blk,
                     "wizard: TUI lsblk dialog lists existing partitions", blk[-800:])
            q.tap(ENTER)
            q.expect_screen(r"Manual partitioning", 20, "manual disk tool menu after list")
            q.tap(ENTER)  # continue (default)
            root_menu = q.expect_screen(r"Select the root", 20, "existing root partition menu")
            ck.check("/dev/vda1" in root_menu, "wizard: TUI root partition menu lists /dev/vda1", root_menu[-800:])
            q.tap(ENTER)  # default first partition vda1
            data_menu = q.expect_screen(r"Select the /data", 20, "existing data partition menu")
            ck.check("/dev/vda2" in data_menu, "wizard: TUI data partition menu lists /dev/vda2", data_menu[-800:])
            q.tap(UP)  # default none -> first partition vda2
            q.tap(ENTER)
            q.expect_screen(r"Select an optional swap", 20, "existing swap partition menu")
            q.tap(ENTER)  # none (default)
            q.expect_screen(r"Root partition filesystem", 20, "root fs menu")
            q.tap(ENTER)  # ext4 (default)
            data_fs_menu = q.expect_screen(r"Data partition filesystem", 20, "data fs menu")
            ck.check("xfs" in data_fs_menu and "vfat" in data_fs_menu,
                     "wizard: TUI data filesystem menu lists xfs/vfat", data_fs_menu[-800:])
            q.tap(DOWN)
            q.tap(ENTER)  # xfs
        else:
            q.tap(ENTER)  # auto (default)
            q.expect_screen(r"Create a separate /data", 20, "data partition yes/no")
            q.tap(ENTER)  # yes (default)
            q.expect_screen(r"Data partition size", 20, "data size prompt")
            q.tap(ENTER)  # rest (default)
            data_fs_menu = q.expect_screen(r"Data partition filesystem", 20, "data fs menu")
            ck.check(all(x in data_fs_menu for x in ["ext4", "xfs", "btrfs", "vfat"]),
                     "wizard: TUI data filesystem menu lists ext4/xfs/btrfs/vfat", data_fs_menu[-800:])
            q.tap(DOWN)
            q.tap(ENTER)  # xfs
            q.expect_screen(r"Root partition size", 20, "root size prompt")
            q.tap("4\r")
            bad = q.expect_screen(r"Please include a unit", 20, "size unit validation")
            ck.check("Invalid partition size" in bad, "wizard: TUI validates partition size unit", bad)
            q.tap(ENTER)  # dismiss validation message
            q.expect_screen(r"Root partition size", 20, "root size prompt after validation")
            q.tap("3G\r")
            q.expect_screen(r"SWAP partition size", 20, "swap prompt")
            q.tap(ENTER)  # empty (none)
            root_fs_menu = q.expect_screen(r"Root partition filesystem", 20, "root fs menu")
            ck.check(all(x in root_fs_menu for x in ["ext4", "xfs", "btrfs"]),
                     "wizard: TUI root filesystem menu lists ext4/xfs/btrfs", root_fs_menu[-800:])
            q.tap(ENTER)  # ext4 (default)
        primary_prompt = q.expect_screen(r"Select the primary NIC", 30, "primary NIC menu")
        ck.check(nic_static in primary_prompt, "wizard: TUI NIC menu lists interfaces", primary_prompt[-800:])
        q.tap(DOWN)  # choose the second NIC as primary
        q.tap(ENTER)
        primary_cfg = q.expect_screen(r"Configuring primary NIC", 20, "primary NIC config menu")
        ck.check("Static IP" in primary_cfg, "wizard: TUI network menu offers static IP", primary_cfg[-800:])
        q.tap(DOWN)
        q.tap(ENTER)  # static
        q.expect_screen(r"Static IP/CIDR", 20, "static IP prompt")
        q.tap("10.20.30.40/24\r")
        q.expect_screen(r"Gateway for", 20, "gateway prompt")
        q.tap("10.20.30.1\r")
        q.expect_screen(r"DNS for", 20, "dns prompt")
        q.tap("223.5.5.5;1.1.1.1\r")
        q.expect_screen(r"Configuring NIC", 20, "secondary NIC config menu")
        q.tap(ENTER)  # DHCP (default)
        conn_out = q.expect_screen(r"Network connectivity check: ping github.com (?:succeeded|failed)",
                                   60, "github connectivity check")
        ck.check("succeeded" in conn_out, "wizard: network connectivity check pings github.com successfully", conn_out)
        if "succeeded" not in conn_out:
            return ck.finish()
        q.tap(ENTER)  # dismiss connectivity result
        pubkey_menu = q.expect_screen(r"Select public key source", 20, "public key source menu")
        ck.check(all(x in pubkey_menu for x in ["GitHub", "GitLab", "Gitee", "Codeberg", "Custom public key URL"]),
                 "wizard: TUI public key menu lists GitHub/GitLab/Gitee/Codeberg/custom URL", pubkey_menu[-1000:])
        q.tap(UP)  # default done -> custom URL
        q.tap(ENTER)
        q.expect_screen(r"Public key URL", 20, "custom public key URL prompt")
        q.tap(fixture_url + "\r")
        fetch_out = q.expect_screen(r"Added 1 SSH public key", 45, "public key fetch result")
        ck.check("Added 1 SSH public key(s)" in fetch_out and "ignored 1 invalid line(s)" in fetch_out,
                 "wizard: TUI fetched public key URL and ignored invalid key line", fetch_out)
        q.tap(ENTER)  # dismiss fetch result
        q.expect_screen(r"Select public key source", 20, "public key source menu after fetch")
        q.tap(ENTER)  # done (default)
        q.expect_screen(r"Enter root user password", 20, "root password prompt")
        q.tap(args.root_password + "\r")
        q.expect_screen(r"Confirm root user password", 20, "root password confirm prompt")
        q.tap(args.root_password + "\r")
        summary = q.expect_screen(r"Installation summary", 60, "confirmation summary", settle=0.5)
        if args.manual:
            ck.check("existing partitions" in summary and "/dev/vda1 (ext4)" in summary,
                     "wizard: TUI summary shows reused root partition/filesystem", summary)
            ck.check("/dev/vda2 (xfs)" in summary and "Data partition" in summary,
                     "wizard: TUI summary shows reused /data xfs partition", summary)
        else:
            ck.check("3072 MiB, ext4" in summary, "wizard: TUI summary shows custom root size/filesystem", summary)
            ck.check("xfs" in summary and "/data" in summary,
                     "wizard: TUI summary shows separate /data xfs partition", summary)
        ck.check(f"Primary NIC: {nic_static}" in summary, "wizard: TUI summary shows chosen primary NIC", summary)
        ck.check("root password: set" in summary, "wizard: TUI summary confirms root password", summary)
        ck.check("1 key(s)" in summary and "wizard-test.keys" in summary,
                 "wizard: TUI summary shows fetched root SSH public key source/count", summary)
        q.tap(ENTER)  # Install (default)
        install_out = q.expect_screen(r"Installation complete\.", 900, "install completion", settle=0.5)
        ck.check("Installation complete." in install_out, "wizard: interactive TUI installation completed")
        ck.check("Installing VirtAgentOS" in install_out,
                 "wizard: TUI installation progress gauge rendered", install_out[:1200])
        q.tap(ENTER)  # dismiss completion message
        auto_out = q.expect_screen(r"Rebooting into the installed system", 30, "auto reboot message")
        deadline = time.time() + 30
        while time.time() < deadline and q.p.poll() is None:
            q._pump(0.5)
        rebooted = q.p.poll() is not None
        ck.check("Rebooting into the installed system" in auto_out and rebooted,
                 "wizard: automatic reboot triggered after installation", auto_out + f" (qemu_exited={rebooted})")

        # ---- boot installed disk and verify persisted settings ----
        q.close()
        q = Serial(None, disk, os.path.join(args.log_dir, installed_log))
        q.login(420, password=args.root_password)
        ck.check(True, "wizard: installed disk booted and logged in with configured root password")
        rootfs = q.run_collect("findmnt -no FSTYPE /", 30).strip()
        datafs = q.run_collect("findmnt -no FSTYPE /data", 30).strip()
        src_root = q.run_collect("findmnt -no SOURCE /", 30).strip()
        src_data = q.run_collect("findmnt -no SOURCE /data", 30).strip()
        ck.check(rootfs == "ext4", "wizard: installed root filesystem is ext4", rootfs)
        ck.check(datafs == "xfs", "wizard: installed /data filesystem is xfs", datafs)
        ck.check(bool(src_root) and bool(src_data) and src_root != src_data,
                 "wizard: / and /data are separate partitions", f"{src_root} vs {src_data}")
        pnic = q.run_collect("cat /etc/virtagentos/primary-nic", 30).strip()
        ck.check(pnic == nic_static, f"wizard: primary NIC persisted ({nic_static})", pnic)
        static_file = q.run_collect(f"cat /etc/NetworkManager/system-connections/10-{nic_static}.nmconnection", 30)
        dhcp_file = q.run_collect(f"cat /etc/NetworkManager/system-connections/10-{nic_dhcp}.nmconnection", 30)
        ck.check("address1=10.20.30.40/24,10.20.30.1" in static_file and "dns=223.5.5.5;1.1.1.1;" in static_file,
                 "wizard: static IP/gateway/DNS persisted for primary NIC (NetworkManager)", static_file)
        ck.check("route-metric=100" in static_file, "wizard: primary NIC route metric 100 persisted", static_file)
        ck.check("method=auto" in dhcp_file and "route-metric=200" in dhcp_file,
                 "wizard: secondary NIC DHCP route metric 200 persisted", dhcp_file)
        addr_static = q.run_collect(f"i=0; while [ $i -lt 20 ]; do ip -color=never -4 addr show dev {nic_static} | grep -q '10.20.30.40' && break; i=$((i+1)); sleep 1; done; ip -color=never -4 addr show dev {nic_static}", 50)
        ck.check("10.20.30.40/24" in addr_static, "wizard: static IP active on primary NIC", addr_static)
        addr_dhcp = q.run_collect(f"i=0; while [ $i -lt 20 ]; do ip -color=never -4 addr show dev {nic_dhcp} | grep -q '10.0.2.' && break; i=$((i+1)); sleep 1; done; ip -color=never -4 addr show dev {nic_dhcp}", 50)
        ck.check("10.0.2." in addr_dhcp, "wizard: DHCP address active on secondary NIC", addr_dhcp)
        routes = q.run_collect("i=0; while [ $i -lt 20 ]; do ip -color=never route show default | grep -q '10.20.30.1' && break; i=$((i+1)); sleep 1; done; ip -color=never route show default", 50)
        ck.check("via 10.20.30.1" in routes and "metric 100" in routes,
                 "wizard: default route prefers primary NIC", routes)
        units = q.run_collect("echo getty=$(systemctl is-active getty@tty1.service); echo liveinst=$(systemctl is-active virtagent-install-tty1.service || true); echo nm=$(systemctl is-active NetworkManager.service); systemctl show -p ConditionResult virtagent-install-tty1.service", 30)
        ck.check("getty=active" in units and "liveinst=inactive" in units and "nm=active" in units and "ConditionResult=no" in units,
                 "wizard: installed system keeps NetworkManager + tty1 getty and disables live installer", units)
        write = q.run_collect("echo wizard-persisted > /data/wizard-test.txt && sync && cat /data/wizard-test.txt", 30)
        ck.check("wizard-persisted" in write, "wizard: /data writable on installed system", write)
        ak_perms = q.run_collect("stat -c '%a %U' /root/.ssh /root/.ssh/authorized_keys 2>&1", 30)
        ck.check("700 root" in ak_perms and "600 root" in ak_perms,
                 "wizard: installed root .ssh and authorized_keys permissions are 0700/0600", ak_perms)
        ak_check = q.run_collect(
            "printf 'lines=%s\\n' $(wc -l < /root/.ssh/authorized_keys); "
            "grep -Fq 'virtagent-wizard-test@example' /root/.ssh/authorized_keys && echo KEY_OK; "
            "grep -Fq 'invalid-key-line' /root/.ssh/authorized_keys && echo INVALID_PRESENT || true", 30)
        ck.check("lines=1" in ak_check and "KEY_OK" in ak_check and "INVALID_PRESENT" not in ak_check,
                 "wizard: fetched public key persisted to root authorized_keys (invalid lines rejected)", ak_check)
        try:
            q.run_collect("sync; poweroff -f", 15)
        except Exception:
            pass
    except Exception as e:
        ck.check(False, f"wizard: exception {str(e).splitlines()[0] if str(e) else repr(e)}")
    finally:
        if q:
            q.close()
        fixture_server.shutdown()
        fixture_server.server_close()
    return ck.finish()


if __name__ == "__main__":
    sys.exit(main())
