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

ANSI_RE = re.compile(rb"\x1b\[[0-9;?]*[ -/]*[@-~]")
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

    def send(self, data):
        if isinstance(data, str):
            data = data.encode()
        self.p.stdin.write(data)
        self.p.stdin.flush()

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

        q.send("virtagent-install\n")
        disk_list = q.expect(r"Select target disk", 60, "disk selection prompt")
        ck.check("/dev/vda" in disk_list, "wizard: disk list shows target disk /dev/vda", disk_list[-500:])
        q.send("1\n")
        q.expect(r"Boot mode", 20, "boot mode prompt")
        q.send("bios\n")
        q.expect(r"Partition table", 20, "layout prompt")
        q.send("mbr\n")
        q.expect(r"Select partitioning method", 20, "partition mode prompt")
        if args.manual:
            q.send("2\n")
            q.expect(r"Select an option", 20, "manual disk tool menu")
            q.send("5\n")
            q.expect(r"Select an option", 20, "manual disk tool menu after list")
            q.send("6\n")
            q.expect(r"Root partition device", 20, "existing root partition prompt")
            q.send("1\n")
            q.expect(r"Data partition device", 20, "existing data partition prompt")
            q.send("2\n")
            q.expect(r"SWAP partition device", 20, "existing swap partition prompt")
            q.send("\n")
            q.expect(r"Root partition filesystem", 20, "root fs prompt")
            q.send("ext4\n")
            q.expect(r"Data partition filesystem", 20, "data fs prompt")
            q.send("xfs\n")
        else:
            q.send("1\n")
            q.expect(r"Create a separate /data", 20, "data partition prompt")
            q.send("y\n")
            q.expect(r"Data partition size", 20, "data size prompt")
            q.send("rest\n")
            q.expect(r"Data partition filesystem", 20, "data fs prompt")
            q.send("xfs\n")
            q.expect(r"Root partition size", 20, "root size prompt")
            q.send("4\n")
            q.expect(r"Please include a unit", 20, "size unit validation")
            q.send("3G\n")
            q.expect(r"SWAP partition size", 20, "swap prompt")
            q.send("\n")
            q.expect(r"Root partition filesystem", 20, "root fs prompt")
            q.send("ext4\n")
        primary_prompt = q.expect(r"Select the primary NIC", 30, "primary NIC prompt")
        ck.check(nic_static in primary_prompt, "wizard: NIC selection lists interfaces", primary_prompt)
        # Choose the second NIC as primary, configured static.
        q.send("2\n")
        q.expect(r"Configuring primary NIC", 20, "primary NIC config prompt")
        q.expect(r"Mode \[1\]", 20, "primary mode prompt")
        q.send("2\n")
        q.expect(r"Static IP/CIDR", 20, "static IP prompt")
        q.send("10.20.30.40/24\n")
        q.expect(r"Gateway", 20, "gateway prompt")
        q.send("10.20.30.1\n")
        q.expect(r"DNS", 20, "dns prompt")
        q.send("223.5.5.5;1.1.1.1\n")
        q.expect(r"Configuring NIC", 20, "secondary NIC prompt")
        q.expect(r"Mode \[1\]", 20, "secondary mode prompt")
        q.send("1\n")
        conn_out = q.expect(r"Network connectivity check: ping github.com (?:succeeded|failed)", 60, "github connectivity check")
        ck.check("succeeded" in conn_out, "wizard: network connectivity check pings github.com successfully", conn_out)
        if "failed" in conn_out:
            return ck.finish()
        pubkey_menu = q.expect(r"Select public key source", 20, "public key source prompt")
        ck.check(all(x in pubkey_menu for x in ["GitHub", "GitLab", "Gitee", "Codeberg", "Custom public key URL"]),
                 "wizard: public key menu lists GitHub/GitLab/Gitee/Codeberg/custom URL", pubkey_menu)
        q.send("5\n")
        q.expect(r"Public key URL", 20, "custom public key URL prompt")
        q.send(fixture_url + "\n")
        fetch_out = q.expect(r"Root SSH public key lookup:", 45, "public key fetch result")
        ck.check("Added 1 SSH public key(s)" in fetch_out and "ignored 1 invalid line(s)" in fetch_out,
                 "wizard: fetched public key URL and ignored invalid key line", fetch_out)
        q.expect(r"Select public key source", 20, "public key menu after fetch")
        q.send("6\n")
        q.expect(r"Enter root user password", 20, "root password prompt")
        q.send(args.root_password + "\n")
        q.expect(r"Confirm root user password", 20, "root password confirm prompt")
        q.send(args.root_password + "\n")
        summary = q.expect(r"Type yes to continue", 60, "confirmation prompt")
        if args.manual:
            ck.check("existing partitions" in summary and "/dev/vda1 (ext4)" in summary,
                     "wizard: summary shows reused root partition/filesystem", summary)
            ck.check("/dev/vda2 (xfs)" in summary and "Data partition" in summary,
                     "wizard: summary shows reused /data xfs partition", summary)
        else:
            ck.check("3072 MiB, ext4" in summary, "wizard: summary shows custom root size/filesystem", summary)
            ck.check("xfs" in summary and "/data" in summary, "wizard: summary shows separate /data xfs partition", summary)
        ck.check(f"Primary NIC: {nic_static}" in summary, "wizard: summary shows chosen primary NIC", summary)
        ck.check("root password: set" in summary, "wizard: summary confirms root password", summary)
        ck.check("root SSH public keys: 1 key(s)" in summary and "wizard-test.keys" in summary,
                 "wizard: summary shows fetched root SSH public key source/count", summary)
        q.send("yes\n")
        install_out = q.expect(r"Installation complete\.", 900, "install completion")
        ck.check("Installation complete." in install_out, "wizard: interactive installation completed")
        auto_out = q.expect(r"Rebooting into the installed system", 30, "auto reboot message")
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
