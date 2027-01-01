#!/usr/bin/env python3
"""End-to-end verification of offline VM cloning.

A running source VM is stopped automatically, all qcow2/raw disks are cloned
into standalone images, the clone is created stopped, and the source VM is
started again. Also covers cloning a stopped source VM, duplicate-name safety
and the CLI `vm clone` command.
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

    def check(self, name, cond, detail=""):
        if cond:
            self.p += 1
            print("PASS: " + name)
        else:
            self.f += 1
            print("FAIL: " + name)
            if detail:
                print("  detail: " + str(detail)[:2000])
        return cond

    def finish(self):
        print("VM-CLONE-RESULT pass=%d fail=%d" % (self.p, self.f))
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

    def req(method, path, body=None, timeout=180):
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
                return resp.status, (json.loads(raw) if raw else None)
        except urllib.error.HTTPError as e:
            raw = e.read().decode()
            try:
                return e.code, json.loads(raw)
            except Exception:
                return e.code, raw

    def api(method, path, body=None, expect=200, timeout=180):
        code, out = req(method, path, body, timeout=timeout)
        if code != expect:
            raise RuntimeError("API %s %s failed: %s %s" % (method, path, code, out))
        return out

    def wait_task(task_id, timeout=180):
        end = time.time() + timeout
        while time.time() < end:
            t = api("GET", "/tasks/" + task_id)
            if t["status"] == "succeeded":
                return t
            if t["status"] in ("failed", "cancelled"):
                return t
            time.sleep(0.2)
        raise RuntimeError("task timeout: " + task_id)

    def virsh(*a):
        p = subprocess.run(["virsh", *a], capture_output=True, text=True)
        return p.returncode, p.stdout, p.stderr

    def delete_vm(name):
        code, _ = req("DELETE", "/vms/" + name)
        return code in (200, 404)

    def poll_state(vm_id, wanted, timeout=20):
        end = time.time() + timeout
        st = ""
        while time.time() < end:
            cur = api("GET", "/vms/" + vm_id)
            st = cur.get("state", "")
            if st == wanted:
                return True, cur
            time.sleep(0.25)
        return False, {"state": st}

    code, login = req("POST", "/auth/login", {"username": args.user, "password": args.password})
    if not ck.check("login to virtagentd API", code == 200 and login and login.get("token"), login):
        return ck.finish()
    token = login["token"]

    test_vms = ["clone-src", "clone-dst", "clone-stop-src", "clone-stop-dst",
                "clone-cli-src", "clone-cli-dst"]
    for n in test_vms:
        delete_vm(n)
    cli_base = [args.virtagent, "--server", args.server, "--token", token]
    try:
        # ---------- running source: auto stop -> clone -> restart ----------
        source_req = {
            "name": "clone-src", "description": "source for clone",
            "vcpus": 2, "memoryMiB": 512, "maxMemoryMiB": 1024,
            "firmware": "uefi",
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
            "bootOrder": ["hd", "cdrom"], "bootMenu": True,
            "cloudInit": {
                "enabled": True, "hostname": "clone-src-host", "username": "root",
                "password": "ClonePass#1",
                "sshKeys": ["ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIJLz9CYpI5MiRmlkh9pExaksiDBaLV7XV9+jBIWj5wsL clone@test"],
            },
            "vncListen": "127.0.0.1", "vncPassword": "clonevn1",
            "videoModel": "virtio", "videoMemoryKB": 16384, "videoHeads": 1,
            "usbEnabled": True, "inputTablet": True,
        }
        code, accepted = req("POST", "/vms", source_req)
        if not ck.check("source VM create accepted", code == 202, accepted):
            return ck.finish()
        task = wait_task(accepted["taskId"])
        if not ck.check("source VM create task succeeded", task["status"] == "succeeded", task.get("error")):
            return ck.finish()
        src = task["result"]
        src_id = src["id"]
        api("POST", "/vms/%s/start" % src_id)
        ok, cur = poll_state(src_id, "running", 20)
        ck.check("source VM is running before clone", ok, cur.get("state"))

        code, accepted = req("POST", "/vms/%s/clone" % src_id, {"name": "clone-dst", "description": "cloned from source"})
        if not ck.check("clone API accepts task (202)", code == 202 and accepted.get("taskId"), accepted):
            return ck.finish()
        task = wait_task(accepted["taskId"])
        ck.check("clone task succeeds", task["status"] == "succeeded", task.get("error") or task)
        if task["status"] != "succeeded":
            return ck.finish()
        clone = task["result"]
        clone_id = clone["id"]

        ok_src, cur_src = poll_state(src_id, "running", 15)
        ck.check("source VM is restarted automatically after clone", ok_src, cur_src.get("state"))
        ck.check("clone is created stopped with new id/name/description",
                 clone.get("state") == "stopped" and clone_id != src_id and
                 clone.get("name") == "clone-dst" and clone.get("description") == "cloned from source", clone)

        # Disk copies: new paths, standalone, same format/bus/attrs and virtual content.
        src_disks = cur_src.get("disks") or src.get("disks") or []
        clone_disks = clone.get("disks") or []
        ck.check("clone has same number of disks", len(clone_disks) == len(src_disks) == 2, clone_disks)
        disk_ok = True
        for sd, cd in zip(src_disks, clone_disks):
            if (cd.get("path") == sd.get("path") or not os.path.exists(cd.get("path", "")) or
                    cd.get("format") != sd.get("format") or cd.get("bus") != sd.get("bus") or
                    cd.get("sizeGiB") != sd.get("sizeGiB") or cd.get("cache") != sd.get("cache") or
                    cd.get("io") != sd.get("io") or cd.get("discard") != sd.get("discard") or
                    cd.get("imageId")):
                disk_ok = False
        ck.check("clone disks use new standalone files with copied disk options", disk_ok, clone_disks)

        # NIC copies: new unique MACs/taps, same network/model.
        src_nics = cur_src.get("nics") or src.get("nics") or []
        clone_nics = clone.get("nics") or []
        src_macs = {n["mac"].lower() for n in src_nics}
        clone_macs = {n["mac"].lower() for n in clone_nics}
        src_taps = {n["tapName"] for n in src_nics}
        clone_taps = {n["tapName"] for n in clone_nics}
        nic_ok = (len(clone_nics) == len(src_nics) == 2 and len(clone_macs) == 2 and
                  not (src_macs & clone_macs) and not (src_taps & clone_taps) and
                  all(cn["network"] == sn["network"] and cn["model"] == sn["model"] for sn, cn in zip(src_nics, clone_nics)))
        ck.check("clone NICs keep models/networks with new unique MAC and tap", nic_ok, clone_nics)

        ck.check("clone copies CPU/memory/firmware/boot/display/USB config",
                 clone.get("vcpus") == 2 and clone.get("memoryMiB") == 512 and clone.get("maxMemoryMiB") == 1024 and
                 clone.get("firmware") == "uefi" and clone.get("cpuMode") == "custom" and clone.get("cpuModel") == "qemu64" and
                 clone.get("cpuSockets") == 1 and clone.get("cpuCores") == 2 and clone.get("cpuThreads") == 1 and
                 clone.get("bootOrder") == ["hd", "cdrom"] and clone.get("bootMenu") is True and
                 clone.get("videoModel") == "virtio" and clone.get("videoMemoryKB") == 16384 and
                 clone.get("usbEnabled") is True and clone.get("inputTablet") is True and
                 clone.get("vncPasswordSet") is True and clone.get("vncStaticPort", 0) == 0, clone)
        ck.check("clone VNC password secret copied (security XML)",
                 (lambda: (lambda rc_x: rc_x[0] == 0 and "passwd='clonevn1'" in rc_x[1])(virsh("dumpxml", "--inactive", "--security-info", "clone-dst")))(), "")

        # Cloud-init seed regenerated for clone with copied password/keys.
        src_seed = (src.get("cloudInit") or {}).get("seedPath", "")
        clone_ci = clone.get("cloudInit") or {}
        clone_seed = clone_ci.get("seedPath", "")
        seed_ok = bool(clone_seed) and clone_seed != src_seed and os.path.exists(clone_seed) and clone_ci.get("enabled") is True
        seed_data = open(clone_seed, "rb").read() if seed_ok else b""
        ck.check("clone cloud-init seed ISO regenerated with password/keys",
                 seed_ok and b"clone-src-host" in seed_data and b"ClonePass#1" in seed_data and b"ssh-ed25519" in seed_data and clone_ci.get("passwordSet") is True,
                 clone_seed)

        # UEFI NVRAM copied to new per-VM file.
        src_nvram = "/var/lib/virtagentos/nvram/%s_VARS.fd" % src_id
        clone_nvram = "/var/lib/virtagentos/nvram/%s_VARS.fd" % clone_id
        ck.check("clone UEFI NVRAM file copied",
                 os.path.exists(clone_nvram) and os.path.exists(src_nvram) and os.path.getsize(clone_nvram) > 0,
                 "%s -> %s" % (src_nvram, clone_nvram))

        ck.check("clone VM can start independently", (lambda: (api("POST", "/vms/%s/start" % clone_id), poll_state(clone_id, "running", 20))[1][0])(), "")
        api("POST", "/vms/%s/force-stop" % clone_id)
        time.sleep(0.7)

        # Duplicate name must fail before stopping the running source.
        code, dup = req("POST", "/vms/%s/clone" % src_id, {"name": "clone-dst"})
        if code == 202:
            duptask = wait_task(dup["taskId"])
            dup_failed = duptask["status"] == "failed" and "已存在" in (duptask.get("error") or "")
        else:
            dup_failed = code in (400, 409)
        ok_src2, cur_src2 = poll_state(src_id, "running", 10)
        ck.check("duplicate clone name fails and keeps source running", dup_failed and ok_src2,
                 "%s %s %s" % (code, dup, cur_src2.get("state")))

        # Verify cloned disk virtual content matches source after both are stopped.
        api("POST", "/vms/%s/force-stop" % src_id)
        time.sleep(0.8)
        compare_ok = True
        for sd, cd in zip(src_disks, clone_disks):
            p = subprocess.run(["qemu-img", "compare", "-q", sd["path"], cd["path"]], capture_output=True, text=True)
            if p.returncode != 0:
                compare_ok = False
                print("qemu-img compare detail:", p.stdout, p.stderr)
        ck.check("cloned disks are byte-content equivalent to source disks", compare_ok)
        ck.check("source disks remain untouched after clone",
                 all(os.path.exists(sd["path"]) for sd in src_disks) and all(sd["path"] != cd["path"] for sd, cd in zip(src_disks, clone_disks)))
        delete_vm("clone-dst")
        delete_vm("clone-src")

        # ---------- stopped source: remains stopped after clone ----------
        code, accepted = req("POST", "/vms", {
            "name": "clone-stop-src", "vcpus": 1, "memoryMiB": 256,
            "disks": [{"sizeGiB": 1, "format": "qcow2", "bus": "virtio"}],
            "nics": [{"network": "va-br0", "model": "virtio"}],
        })
        task = wait_task(accepted["taskId"])
        src2 = task["result"]
        code, accepted = req("POST", "/vms/%s/clone" % src2["id"], {"name": "clone-stop-dst"})
        task2 = wait_task(accepted["taskId"])
        ok2 = task2["status"] == "succeeded"
        clone2 = task2.get("result") or {}
        ck.check("stopped source clone succeeds", ok2 and clone2.get("state") == "stopped", task2)
        src2_after = api("GET", "/vms/" + src2["id"])
        ck.check("stopped source remains stopped after clone", src2_after.get("state") == "stopped", src2_after.get("state"))
        ck.check("stopped source clone has new disk path",
                 bool(clone2.get("disks")) and clone2["disks"][0]["path"] != src2["disks"][0]["path"] and
                 os.path.exists(clone2["disks"][0]["path"]), clone2.get("disks"))
        delete_vm("clone-stop-dst")
        delete_vm("clone-stop-src")

        # ---------- CLI clone on a stopped source ----------
        code, accepted = req("POST", "/vms", {
            "name": "clone-cli-src", "vcpus": 1, "memoryMiB": 256,
            "disks": [{"sizeGiB": 1, "format": "qcow2", "bus": "virtio"}],
            "nics": [{"network": "va-br0", "model": "virtio"}],
        })
        task = wait_task(accepted["taskId"])
        p = subprocess.run(cli_base + ["--json", "vm", "clone", "clone-cli-src", "--name", "clone-cli-dst", "--desc", "cli clone"],
                           capture_output=True, text=True, timeout=180)
        cli_ok = p.returncode == 0
        if cli_ok:
            try:
                cj = json.loads(p.stdout)
                cli_ok = cj.get("name") == "clone-cli-dst" and cj.get("description") == "cli clone" and bool(cj.get("disks"))
            except Exception:
                cli_ok = False
        ck.check("CLI vm clone works", cli_ok, p.stderr + p.stdout)
        delete_vm("clone-cli-dst")
        delete_vm("clone-cli-src")
    finally:
        for n in test_vms:
            delete_vm(n)

    return ck.finish()


if __name__ == "__main__":
    sys.exit(main())
