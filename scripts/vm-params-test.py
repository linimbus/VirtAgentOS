#!/usr/bin/env python3
"""End-to-end verification of extended VM configuration parameters (P0/P1):
UEFI/OVMF, cloud-init, multi-disk/NIC, boot order, snapshots, edit/resize,
CPU model/topology, memory balloon, VNC/video options, USB/input and autostart.

Requires a running virtagentd with libvirt/QEMU, qemu-img, genisoimage, ovmf
and root access for virsh dumpxml checks (or libvirt socket access).
"""
import argparse
import json
import os
import subprocess
import sys
import time
import urllib.error
import urllib.request


class Checker:
    def __init__(self):
        self.p = 0
        self.f = 0
        self.failed = []

    def check(self, name, cond, detail=""):
        if cond:
            self.p += 1
            print("PASS: " + name)
        else:
            self.f += 1
            self.failed.append(name)
            print("FAIL: " + name)
            if detail:
                print("  detail: " + str(detail)[:2000])
        return cond

    def finish(self):
        print("VM-PARAMS-RESULT pass=%d fail=%d" % (self.p, self.f))
        return 0 if self.f == 0 else 1


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--server", default=os.environ.get("VIRTAGENT_SERVER", "http://127.0.0.1:8080"))
    ap.add_argument("--user", default=os.environ.get("VIRTAGENT_ADMIN_USER", "admin"))
    ap.add_argument("--password", default=os.environ.get("VIRTAGENT_ADMIN_PASSWORD", "virtagent123"))
    ap.add_argument("--virtagent", default=os.environ.get("VIRTAGENT_BIN", "virtagent"))
    args = ap.parse_args()
    ck = Checker()
    base = args.server.rstrip("/") + "/api/v1"
    token = ""

    def req(method, path, body=None, expect=None, timeout=120):
        nonlocal token
        data = None
        headers = {}
        if body is not None:
            data = json.dumps(body).encode()
            headers["Content-Type"] = "application/json"
        if token:
            headers["Authorization"] = "Bearer " + token
        r = urllib.request.Request(base + path, data=data, headers=headers, method=method)
        try:
            with urllib.request.urlopen(r, timeout=timeout) as resp:
                raw = resp.read().decode()
                code = resp.status
                out = json.loads(raw) if raw else None
        except urllib.error.HTTPError as e:
            raw = e.read().decode()
            code = e.code
            try:
                out = json.loads(raw)
            except Exception:
                out = raw
        if expect is not None and code != expect:
            ck.check("API %s %s -> %s" % (method, path, expect), False, "%s %s" % (code, out))
        return code, out

    def api(method, path, body=None, expect=200, timeout=120):
        code, out = req(method, path, body, timeout=timeout)
        if code != expect:
            raise RuntimeError("API %s %s failed: %s %s" % (method, path, code, out))
        return out

    def wait_task(task_id, timeout=120):
        end = time.time() + timeout
        while time.time() < end:
            t = api("GET", "/tasks/" + task_id)
            if t["status"] == "succeeded":
                return t
            if t["status"] in ("failed", "cancelled"):
                raise RuntimeError("task failed: %s" % (t.get("error") or t.get("message")))
            time.sleep(0.25)
        raise RuntimeError("task timeout")

    def virsh(*a):
        p = subprocess.run(["virsh", *a], capture_output=True, text=True)
        return p.returncode, p.stdout, p.stderr

    def delete_vm(name):
        code, _ = req("DELETE", "/vms/" + name)
        return code in (200, 404)

    code, login = req("POST", "/auth/login", {"username": args.user, "password": args.password}, expect=200, timeout=15)
    if not ck.check("login to virtagentd API", code == 200 and login and login.get("token"), login):
        return ck.finish()
    token = login["token"]

    test_vms = ["ext-vm", "ext-vm2", "ext-vm-uefi", "ext-cli", "ext-autostart"]
    for n in test_vms:
        delete_vm(n)
    # remove CLI token cache interference by passing explicit --token/--server.

    # ---------- advanced create ----------
    create_req = {
        "name": "ext-vm",
        "description": "extended feature test",
        "vcpus": 2, "memoryMiB": 512, "maxMemoryMiB": 1024,
        "firmware": "bios",
        "cpuMode": "custom", "cpuModel": "qemu64",
        "cpuSockets": 1, "cpuCores": 2, "cpuThreads": 1,
        "disks": [
            {"sizeGiB": 1, "format": "qcow2", "bus": "virtio", "cache": "writeback", "io": "threads", "discard": "unmap"},
            {"sizeGiB": 1, "format": "qcow2", "bus": "scsi", "cache": "none"},
        ],
        "nics": [
            {"network": "va-br0", "model": "virtio"},
            {"network": "va-br0", "model": "e1000"},
        ],
        "bootOrder": ["hd", "cdrom", "network"],
        "bootMenu": True,
        "autoStart": False,
        "cloudInit": {
            "enabled": True, "hostname": "ext-vm-host", "username": "root",
            "password": "ExtPass#123",
            "sshKeys": ["ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIJLz9CYpI5MiRmlkh9pExaksiDBaLV7XV9+jBIWj5wsL test@ext"],
        },
        "vncListen": "127.0.0.1", "vncStaticPort": 0, "vncPassword": "vncpass1",
        "videoModel": "qxl", "videoMemoryKB": 32768, "videoHeads": 2,
        "usbEnabled": True, "inputTablet": True,
    }
    try:
        code, accepted = req("POST", "/vms", create_req, expect=202)
        if not ck.check("advanced VM create accepted", code == 202, accepted):
            return ck.finish()
        task = wait_task(accepted["taskId"])
        vm = task["result"]
        vid = vm["id"]
        ck.check("advanced VM metadata has disks/nics/cloudinit",
                 len(vm.get("disks", [])) == 2 and len(vm.get("nics", [])) == 2 and vm.get("cloudInit", {}).get("enabled") is True,
                 vm)
        ck.check("write-only secrets not leaked in VM JSON",
                 "vncPassword" not in vm and vm.get("vncPasswordSet") is True and
                 "password" not in (vm.get("cloudInit") or {}) and vm.get("cloudInit", {}).get("passwordSet") is True, vm)

        code, xml, err = virsh("dumpxml", "--inactive", "--security-info", "ext-vm")
        checks = [
            ("CPU mode/model + topology", "<cpu mode='custom'" in xml and "<model fallback='allow'>qemu64</model>" in xml and "sockets='1'" in xml and "cores='2'" in xml and "threads='1'" in xml),
            ("max memory / current memory balloon XML", "<memory unit='KiB'>1048576</memory>" in xml and "<currentMemory unit='KiB'>524288</currentMemory>" in xml and "<memballoon model='virtio'>" in xml),
            ("multi-disk XML with bus/cache/io/discard", xml.count("device='disk'") == 2 and "bus='scsi'" in xml and "cache='writeback'" in xml and "io='threads'" in xml and "discard='unmap'" in xml),
            ("multi-NIC XML with model", xml.count("<interface type='ethernet'>") == 2 and "model type='e1000'" in xml),
            ("boot order + bootmenu XML", "<boot dev='hd'/>" in xml and "<boot dev='cdrom'/>" in xml and "<boot dev='network'/>" in xml and "<bootmenu enable='yes'/>" in xml),
            ("cloud-init CIDATA seed ISO attached", "cloudinit" in xml and "seed.iso" in xml),
            ("VNC password in security XML", "passwd='vncpass1'" in xml),
            ("QXL video memory + heads", "type='qxl'" in xml and "vram='32768'" in xml and "heads='2'" in xml),
            ("USB xhci controller + tablet input", "model='qemu-xhci'" in xml and "type='tablet'" in xml),
        ]
        for name, ok in checks:
            ck.check(name, ok, "" if ok else xml)

        seed = vm.get("cloudInit", {}).get("seedPath", "")
        seed_ok = bool(seed) and os.path.exists(seed)
        seed_data = open(seed, "rb").read() if seed_ok else b""
        ck.check("cloud-init seed ISO exists with CIDATA label and user-data",
                 seed_ok and b"CIDATA" in seed_data and b"#cloud-config" in seed_data and b"ext-vm-host" in seed_data and b"ExtPass#123" in seed_data and b"ssh-ed25519" in seed_data,
                 seed)

        # ---------- stopped edit / add disk / resize / change display ----------
        update = {
            "description": "edited",
            "memoryMiB": 768,
            "maxMemoryMiB": 1536,
            "videoModel": "virtio",
            "videoHeads": 1,
            "disks": [
                {"path": vm["disks"][0]["path"], "sizeGiB": 2, "format": "qcow2", "bus": "virtio", "cache": "writeback", "io": "threads", "discard": "unmap"},
                {"path": vm["disks"][1]["path"], "sizeGiB": 1, "format": "qcow2", "bus": "scsi", "cache": "none"},
                {"sizeGiB": 1, "format": "qcow2", "bus": "sata"},
            ],
            "cloudInit": {
                "enabled": True, "hostname": "ext-vm-host", "username": "root",
                "password": "", "sshKeys": create_req["cloudInit"]["sshKeys"],
            },
        }
        upd = api("PUT", "/vms/" + vid, update)
        ck.check("stopped VM edit updates description/memory/disks",
                 upd["description"] == "edited" and upd["memoryMiB"] == 768 and upd["maxMemoryMiB"] == 1536 and len(upd["disks"]) == 3,
                 upd)
        code, xml, err = virsh("dumpxml", "--inactive", "ext-vm")
        ck.check("edited XML adds third disk and switches video model",
                 code == 0 and xml.count("device='disk'") == 3 and "bus='sata'" in xml and "type='virtio' heads='1'" in xml,
                 xml if code != 0 else "")
        pwupd = api("PUT", "/vms/" + vid, {"vncPassword": "vncpass2"})
        code, xml, _ = virsh("dumpxml", "--inactive", "--security-info", "ext-vm")
        ck.check("VNC backend password update persists secret + XML", pwupd.get("vncPasswordSet") is True and code == 0 and "passwd='vncpass2'" in xml, pwupd)
        pwclr = api("PUT", "/vms/" + vid, {"clearVncPassword": True})
        code, xml, _ = virsh("dumpxml", "--inactive", "--security-info", "ext-vm")
        ck.check("VNC backend password clear removes secret + XML", pwclr.get("vncPasswordSet") is False and code == 0 and "passwd=" not in xml, pwclr)
        api("PUT", "/vms/" + vid, {"vncPassword": "vncpass1"})

        # ---------- live memory balloon + online disk expansion ----------
        api("POST", "/vms/%s/start" % vid)
        deadline = time.time() + 20
        state = ""
        while time.time() < deadline:
            vmcur = api("GET", "/vms/" + vid)
            state = vmcur.get("state", "")
            if state == "running":
                break
            time.sleep(0.5)
        ck.check("edited VM starts", state == "running", state)
        cur = api("GET", "/vms/" + vid)
        full_update = {
            "description": "edited while running",
            "vcpus": cur["vcpus"], "memoryMiB": cur["memoryMiB"], "maxMemoryMiB": cur["maxMemoryMiB"],
            "firmware": cur["firmware"], "cpuMode": cur.get("cpuMode", ""), "cpuModel": cur.get("cpuModel", ""),
            "cpuSockets": cur.get("cpuSockets", 0), "cpuCores": cur.get("cpuCores", 0), "cpuThreads": cur.get("cpuThreads", 0),
            "bootOrder": cur.get("bootOrder", []), "bootMenu": cur.get("bootMenu", False), "autoStart": cur.get("autoStart", False),
            "isoPath": cur.get("isoPath", ""), "pciDevices": cur.get("pciDevices", []),
            "disks": cur["disks"], "nics": cur["nics"],
            "vncListen": cur["vncListen"], "vncStaticPort": cur.get("vncStaticPort", 0),
            "videoModel": cur.get("videoModel", "virtio"), "videoMemoryKB": cur.get("videoMemoryKB", 0), "videoHeads": cur.get("videoHeads", 1),
            "usbEnabled": cur.get("usbEnabled", False), "inputTablet": cur.get("inputTablet", False), "usbDevices": cur.get("usbDevices", []),
            "cloudInit": {
                "enabled": True, "hostname": cur["cloudInit"]["hostname"], "username": cur["cloudInit"]["username"],
                "password": "", "sshKeys": cur["cloudInit"].get("sshKeys", []),
            },
        }
        cur2 = api("PUT", "/vms/" + vid, full_update)
        ck.check("running VM accepts unchanged full edit payload (description only)", cur2.get("description") == "edited while running" and cur2.get("state") == "running", cur2)
        upd2 = api("PUT", "/vms/" + vid, {"memoryMiB": 512})
        ck.check("running VM live memory balloon adjustment", upd2.get("memoryMiB") == 512, upd2.get("memoryMiB"))
        disks_live = json.loads(json.dumps(upd2["disks"]))
        disks_live[0]["sizeGiB"] = 3
        upd3 = api("PUT", "/vms/" + vid, {"disks": disks_live})
        ck.check("running VM online disk expansion", upd3["disks"][0]["sizeGiB"] == 3, upd3["disks"][0])
        code, resp = req("PUT", "/vms/" + vid, {"firmware": "uefi"})
        ck.check("running VM rejects structural change with clear error", code == 400 and "关机" in json.dumps(resp, ensure_ascii=False), "%s %s" % (code, resp))
        api("POST", "/vms/%s/force-stop" % vid)
        time.sleep(1.0)

        # ---------- snapshots (UEFI qcow2 internal snapshots) ----------
        snap = api("POST", "/vms/" + vid + "/snapshots", {"name": "snap1", "description": "first"}, expect=201)
        ck.check("snapshot create", snap.get("name") == "snap1", snap)
        q = subprocess.run(["qemu-img", "snapshot", "-l", upd3["disks"][0]["path"]], capture_output=True, text=True)
        ck.check("snapshot recorded in qcow2 disk metadata", q.returncode == 0 and "snap1" in q.stdout, q.stdout + q.stderr)
        api("POST", "/vms/" + vid + "/snapshots", {"name": "snap2"}, expect=201)
        api("POST", "/vms/" + vid + "/snapshots/snap1/revert", expect=200)
        lst = api("GET", "/vms/" + vid + "/snapshots")
        cur = [s["name"] for s in lst.get("snapshots", []) if s.get("current")]
        ck.check("snapshot revert marks current snapshot", cur == ["snap1"], lst)
        api("DELETE", "/vms/" + vid + "/snapshots/snap2", expect=200)
        lst = api("GET", "/vms/" + vid + "/snapshots")
        ck.check("snapshot delete removes metadata", [s["name"] for s in lst.get("snapshots", [])] == ["snap1"], lst)
        # snapshots must be rejected while running
        api("POST", "/vms/%s/start" % vid)
        time.sleep(1.0)
        code, resp = req("POST", "/vms/" + vid + "/snapshots", {"name": "running-snap"})
        ck.check("running VM rejects snapshot creation", code == 400 and "关机" in json.dumps(resp, ensure_ascii=False), "%s %s" % (code, resp))
        api("POST", "/vms/%s/force-stop" % vid)
        api("DELETE", "/vms/" + vid)
    finally:
        for n in test_vms:
            delete_vm(n)

    # ---------- UEFI/OVMF + NVRAM + offline snapshot (no boot required) ----------
    code, accepted = req("POST", "/vms", {
        "name": "ext-vm-uefi", "vcpus": 1, "memoryMiB": 256, "firmware": "uefi",
        "disks": [{"sizeGiB": 1, "format": "qcow2", "bus": "virtio"}, {"sizeGiB": 1, "format": "qcow2", "bus": "scsi"}],
        "nics": [{"network": "va-br0", "model": "virtio"}],
    }, expect=202)
    if ck.check("UEFI VM create accepted", code == 202, accepted):
        try:
            task = wait_task(accepted["taskId"])
            vmuefi = task["result"]
            vidu = vmuefi["id"]
            code, xmlu, err = virsh("dumpxml", "--inactive", "ext-vm-uefi")
            ck.check("UEFI OVMF pflash loader + NVRAM XML",
                     code == 0 and "OVMF_CODE" in xmlu and "<loader readonly='yes' type='pflash'>" in xmlu and "<nvram" in xmlu, xmlu if code != 0 else "")
            nvram_file = "/var/lib/virtagentos/nvram/%s_VARS.fd" % vidu
            ck.check("per-VM UEFI NVRAM file created", os.path.exists(nvram_file), nvram_file)
            api("POST", "/vms/" + vidu + "/snapshots", {"name": "uefi-snap", "description": "uefi"}, expect=201)
            backup = nvram_file + ".uefi-snap.snap"
            ck.check("UEFI snapshot backs up NVRAM", os.path.exists(backup), backup)
            api("POST", "/vms/" + vidu + "/snapshots/uefi-snap/revert", expect=200)
            api("DELETE", "/vms/" + vidu + "/snapshots/uefi-snap", expect=200)
            ck.check("UEFI snapshot revert/delete removes NVRAM backup", not os.path.exists(backup), backup)
            api("DELETE", "/vms/" + vidu)
        finally:
            delete_vm("ext-vm-uefi")

    # ---------- USB hostdev XML (does not require USB sysfs until start) ----------
    code, accepted = req("POST", "/vms", {
        "name": "ext-vm2", "vcpus": 1, "memoryMiB": 256, "diskSizeGiB": 1,
        "usbEnabled": True, "usbDevices": [{"vendorId": "046d", "productId": "c52b"}],
    }, expect=202)
    if ck.check("USB passthrough VM create accepted", code == 202, accepted):
        try:
            task = wait_task(accepted["taskId"])
            vid2 = task["result"]["id"]
            code, xml2, err = virsh("dumpxml", "--inactive", "ext-vm2")
            ck.check("USB hostdev vendor/product XML", code == 0 and "type='usb'" in xml2 and "id='0x046d'" in xml2 and "id='0xc52b'" in xml2, xml2)
            api("DELETE", "/vms/" + vid2)
        finally:
            delete_vm("ext-vm2")

    # ---------- CLI create/update/snapshot ----------
    cli_base = [args.virtagent, "--server", args.server, "--token", token]
    def cli(*a, timeout=120):
        return subprocess.run(cli_base + list(a), capture_output=True, text=True, timeout=timeout)
    p = cli("--json", "vm", "create", "--name", "ext-cli", "--vcpus", "2", "--memory", "256",
            "--max-memory", "512", "--firmware", "uefi", "--cpu-mode", "custom", "--cpu-model", "qemu64",
            "--cpu-sockets", "1", "--cpu-cores", "2", "--cpu-threads", "1",
            "--disk-spec", "1G,bus=virtio", "--disk-spec", "1G,bus=scsi,cache=none",
            "--nic", "network=va-br0,model=virtio", "--nic", "network=va-br0,model=e1000",
            "--boot-order", "hd,cdrom", "--vnc-listen", "127.0.0.1", "--vnc-password", "cli123",
            "--video-model", "virtio", "--video-memory", "16384", "--video-heads", "1",
            "--usb", "--tablet", "--cloud-init", "--cloud-init-hostname", "cli-host",
            "--cloud-init-user", "root", "--cloud-init-password", "cli-pass",
            "--cloud-init-ssh-key", "ssh-ed25519 AAAA cli@test")
    try:
        if ck.check("CLI vm create with extended flags", p.returncode == 0, p.stderr + p.stdout):
            vmcli = json.loads(p.stdout)
            ck.check("CLI create metadata fields", len(vmcli.get("disks", [])) == 2 and len(vmcli.get("nics", [])) == 2 and vmcli.get("firmware") == "uefi" and vmcli.get("cloudInit", {}).get("enabled") is True, vmcli)
            p2 = cli("--json", "vm", "update", "ext-cli", "--desc", "cli edited", "--resize-disk", "0=2G")
            ck.check("CLI vm update description + disk resize", p2.returncode == 0 and json.loads(p2.stdout).get("disks", [{}])[0].get("sizeGiB") == 2 if p2.returncode == 0 else False, p2.stderr + p2.stdout)
            p3 = cli("vm", "snapshot", "create", "ext-cli", "--name", "cli-snap")
            ck.check("CLI vm snapshot create", p3.returncode == 0, p3.stderr + p3.stdout)
            p4 = cli("--json", "vm", "snapshot", "list", "ext-cli")
            ck.check("CLI vm snapshot list", p4.returncode == 0 and "cli-snap" in p4.stdout, p4.stderr + p4.stdout)
            p5 = cli("vm", "snapshot", "revert", "ext-cli", "--name", "cli-snap")
            ck.check("CLI vm snapshot revert", p5.returncode == 0, p5.stderr + p5.stdout)
            p6 = cli("vm", "snapshot", "delete", "ext-cli", "--name", "cli-snap")
            ck.check("CLI vm snapshot delete", p6.returncode == 0, p6.stderr + p6.stdout)
    finally:
        delete_vm("ext-cli")

    # ---------- autostart across daemon restart (requires systemd + root) ----------
    if os.geteuid() == 0 and subprocess.run(["systemctl", "is-active", "--quiet", "virtagentd"], capture_output=True).returncode == 0:
        try:
            code, accepted = req("POST", "/vms", {"name": "ext-autostart", "vcpus": 1, "memoryMiB": 256, "diskSizeGiB": 1, "autoStart": True}, expect=202)
            if ck.check("autostart VM create accepted", code == 202, accepted):
                task = wait_task(accepted["taskId"])
                vid = task["result"]["id"]
                ck.check("autostart VM initially stopped", api("GET", "/vms/" + vid).get("state") == "stopped")
                subprocess.run(["systemctl", "restart", "virtagentd"], capture_output=True, timeout=30)
                deadline = time.time() + 30
                state = ""
                while time.time() < deadline:
                    try:
                        code, h = req("GET", "/health", timeout=5)
                        if code == 200:
                            cur = api("GET", "/vms/" + vid)
                            state = cur.get("state", "")
                            if state == "running":
                                break
                    except Exception:
                        pass
                    time.sleep(0.5)
                ck.check("autostart VM starts after daemon restart", state == "running", state)
                try:
                    api("POST", "/vms/%s/force-stop" % vid)
                except Exception:
                    pass
                delete_vm("ext-autostart")
        finally:
            delete_vm("ext-autostart")
    else:
        print("SKIP: autostart restart check requires systemd + root")

    return ck.finish()


if __name__ == "__main__":
    sys.exit(main())
