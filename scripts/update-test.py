#!/usr/bin/env python3
"""End-to-end tests for VirtAgentOS online system update.

Covers:
  - virtagent-update shell script against sandbox roots + HTTP/HTTPS fixture server
  - REST API /system/update/* against a running virtagentd (dev sandbox root)

Usage:
  python3 scripts/update-test.py --direct --api \
      --fetch-bin artifacts/bin/virtagent-fetch \
      --server http://127.0.0.1:8080 --data-dir /var/lib/virtagentos
"""
import argparse
import functools
import http.server
import json
import os
import shutil
import socket
import ssl
import subprocess
import sys
import tempfile
import threading
import time
import urllib.error
import urllib.parse
import urllib.request

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.dirname(HERE)
sys.path.insert(0, HERE)
import update_fixture_lib as fx  # noqa: E402


class Checker:
    def __init__(self):
        self.passed = 0
        self.failed = 0

    def check(self, cond, name, detail=""):
        if cond:
            self.passed += 1
            print("PASS:", name)
        else:
            self.failed += 1
            print("FAIL:", name, ("- " + str(detail)) if detail else "")
        return bool(cond)

    def finish(self):
        print("UPDATE-TEST-RESULT pass=%d fail=%d" % (self.passed, self.failed))
        return 0 if self.failed == 0 else 1


class QuietHandler(http.server.SimpleHTTPRequestHandler):
    def log_message(self, fmt, *args):
        pass


def make_http_server(directory, bind="127.0.0.1", port=0):
    handler = functools.partial(QuietHandler, directory=directory)
    srv = http.server.ThreadingHTTPServer((bind, port), handler)
    th = threading.Thread(target=srv.serve_forever, daemon=True)
    th.start()
    return srv


def http_json(server, method, path, body=None, token=None, timeout=20):
    data = json.dumps(body).encode() if body is not None else None
    req = urllib.request.Request(server.rstrip("/") + path, data=data, method=method)
    if data is not None:
        req.add_header("Content-Type", "application/json")
    if token:
        req.add_header("Authorization", "Bearer " + token)
    try:
        with urllib.request.urlopen(req, timeout=timeout) as r:
            raw = r.read().decode()
            return r.status, (json.loads(raw) if raw else {})
    except urllib.error.HTTPError as e:
        raw = e.read().decode()
        try:
            return e.code, json.loads(raw)
        except Exception:
            return e.code, raw


def run_script(script, fetch_bin, args, env_extra=None, timeout=120):
    env = os.environ.copy()
    env["VIRTAGENT_FETCH_BIN"] = fetch_bin
    if env_extra:
        env.update(env_extra)
    p = subprocess.run(["sh", script] + args, env=env, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                       text=True, timeout=timeout)
    return p.returncode, p.stdout, p.stderr


def read_state(data_dir):
    try:
        with open(os.path.join(data_dir, "updates", "state.json"), encoding="utf-8") as f:
            return json.load(f)
    except Exception:
        return {"current": None, "history": []}


def list_backups(data_dir):
    bdir = os.path.join(data_dir, "updates", "backups")
    out = []
    if os.path.isdir(bdir):
        for name in sorted(os.listdir(bdir)):
            mp = os.path.join(bdir, name, "meta.json")
            if os.path.isfile(mp):
                try:
                    out.append((name, json.load(open(mp, encoding="utf-8"))))
                except Exception:
                    pass
    return out


def run_direct(args, ck):
    if not os.path.isfile(args.fetch_bin):
        ck.check(False, "direct: virtagent-fetch binary exists", args.fetch_bin)
        return
    script = os.path.join(ROOT, "scripts", "virtagent-update")
    work = tempfile.mkdtemp(prefix="virtagent-update-test-")
    srv = None
    srv_https = None
    try:
        fixture = os.path.join(work, "updates")
        fx.build_fixture(fixture)
        # bad-sha source
        badsha = os.path.join(work, "badsha")
        shutil.copytree(fixture, badsha)
        idx = json.load(open(os.path.join(badsha, "index.json"), encoding="utf-8"))
        for e in idx["versions"]:
            if e["version"] == "0.2.0":
                e["sha256"] = "0" * 64
        json.dump(idx, open(os.path.join(badsha, "index.json"), "w", encoding="utf-8"))
        srv = make_http_server(work)
        base = "http://127.0.0.1:%d" % srv.server_address[1]
        src = base + "/updates/"
        badsha_src = base + "/badsha/"

        # 1. apply success (sandbox root)
        root1, data1 = os.path.join(work, "root1"), os.path.join(work, "data1")
        fx.prepare_sandbox_root(root1, data1)
        rc, out, err = run_script(script, args.fetch_bin, [
            "apply", "--source", src, "--version", "0.2.0", "--data-dir", data1,
            "--root", root1, "--no-reboot"])
        ck.check(rc == 0, "direct apply: exits 0 on success", "rc=%s err=%s" % (rc, err[-400:]))
        ck.check(any("[55%]" in ln for ln in out.splitlines()) and any("[100%]" in ln for ln in out.splitlines()),
                 "direct apply: emits progress lines")
        ck.check((err or "").strip() == "", "direct apply: no stderr errors", err[-300:])
        ck.check(fx.read_root_version(root1) == "0.2.0", "direct apply: version file updated",
                 fx.read_root_version(root1))
        ck.check(fx.read_root_file(root1, "boot/vmlinuz") == b"NEW-KERNEL-0.2.0\n",
                 "direct apply: kernel (/boot/vmlinuz) updated")
        ck.check(fx.read_root_file(root1, "opt/version-marker") == b"marker-0.2.0\n",
                 "direct apply: new file marker installed")
        ck.check(fx.read_root_file(root1, "usr/bin/virtagentd") == b"virtagentd-0.2.0\n",
                 "direct apply: updated binaries installed")
        ck.check(fx.read_root_file(root1, "opt/zz-fail/keep") == b"keep\n",
                 "direct apply: unrelated existing files preserved")
        st = read_state(data1)
        cur = st.get("current") or {}
        ck.check(cur.get("status") == "success" and cur.get("action") == "apply"
                 and cur.get("fromVersion") == "0.1.0" and cur.get("toVersion") == "0.2.0",
                 "direct apply: state records successful apply", json.dumps(cur))
        ck.check(cur.get("rebootRequired") is True and "重启" in (cur.get("message") or ""),
                 "direct apply: success message requires reboot", cur.get("message"))
        bdir = cur.get("backupDir") or ""
        ck.check(os.path.isdir(bdir) and os.path.isfile(os.path.join(bdir, "meta.json"))
                 and os.path.isfile(os.path.join(bdir, "files.tar.gz")),
                 "direct apply: pre-update backup created", bdir)
        ck.check(os.path.isfile(os.path.join(bdir, "added.list"))
                 and os.path.isfile(os.path.join(bdir, "existing.list")),
                 "direct apply: backup tracks existing/added paths")

        # 2. restore from local backup
        rc, out, err = run_script(script, args.fetch_bin, [
            "restore", "--backup-dir", bdir, "--data-dir", data1, "--root", root1, "--no-reboot"])
        ck.check(rc == 0, "direct restore: exits 0 on local backup restore", "rc=%s err=%s" % (rc, err[-400:]))
        ck.check(fx.read_root_version(root1) == "0.1.0", "direct restore: version reverted to 0.1.0",
                 fx.read_root_version(root1))
        ck.check(fx.read_root_file(root1, "boot/vmlinuz") == b"OLD-KERNEL-0.1.0\n",
                 "direct restore: old kernel restored")
        ck.check(fx.read_root_file(root1, "usr/bin/virtagentd") == b"virtagentd-0.1.0\n",
                 "direct restore: old binaries restored")
        ck.check(fx.read_root_file(root1, "opt/version-marker") == b"marker-0.1.0\n",
                 "direct restore: old marker restored")
        st = read_state(data1)
        cur = st.get("current") or {}
        ck.check(cur.get("status") == "success" and cur.get("action") == "rollback"
                 and cur.get("toVersion") == "0.1.0" and cur.get("rebootRequired") is True,
                 "direct restore: state records successful rollback", json.dumps(cur))
        ck.check(len(st.get("history") or []) >= 2, "direct restore: history contains both operations")

        # 3. failure after partial apply triggers automatic rollback
        root2, data2 = os.path.join(work, "root2"), os.path.join(work, "data2")
        fx.prepare_sandbox_root(root2, data2)
        rc, out, err = run_script(script, args.fetch_bin, [
            "apply", "--source", src, "--version", "0.3.0", "--data-dir", data2,
            "--root", root2, "--no-reboot"])
        ck.check(rc != 0, "direct failure: exits non-zero when apply fails", "rc=%s" % rc)
        both = (err or "") + "\n" + (out or "")
        ck.check("失败" in both and "回滚" in both, "direct failure: reports error and automatic rollback",
                 both[-600:])
        ck.check(fx.read_root_version(root2) == "0.1.0", "direct failure: version rolled back to 0.1.0",
                 fx.read_root_version(root2))
        ck.check(fx.read_root_file(root2, "boot/vmlinuz") == b"OLD-KERNEL-0.1.0\n",
                 "direct failure: kernel rolled back")
        ck.check(fx.read_root_file(root2, "usr/bin/virtagentd") == b"virtagentd-0.1.0\n",
                 "direct failure: partially applied binaries rolled back")
        ck.check(fx.read_root_file(root2, "opt/version-marker") == b"marker-0.1.0\n",
                 "direct failure: marker rolled back")
        ck.check(fx.read_root_file(root2, "opt/zz-fail/keep") == b"keep\n",
                 "direct failure: conflicting directory preserved")
        st = read_state(data2)
        cur = st.get("current") or {}
        ck.check(cur.get("status") == "failed" and cur.get("rolledBack") is True
                 and "回滚" in (cur.get("error") or ""),
                 "direct failure: state records failure + rolledBack", json.dumps(cur))

        # 4. checksum mismatch fails before modifying files
        root3, data3 = os.path.join(work, "root3"), os.path.join(work, "data3")
        fx.prepare_sandbox_root(root3, data3)
        rc, out, err = run_script(script, args.fetch_bin, [
            "apply", "--source", badsha_src, "--version", "0.2.0", "--data-dir", data3,
            "--root", root3, "--no-reboot"])
        ck.check(rc != 0, "direct bad-sha: fails on package SHA-256 mismatch", "rc=%s" % rc)
        ck.check("SHA-256" in (err + out) or "校验" in (err + out),
                 "direct bad-sha: reports checksum error", (err + out)[-400:])
        ck.check(fx.read_root_version(root3) == "0.1.0" and
                 fx.read_root_file(root3, "boot/vmlinuz") == b"OLD-KERNEL-0.1.0\n",
                 "direct bad-sha: root files untouched")
        cur = (read_state(data3).get("current") or {})
        ck.check(cur.get("status") == "failed" and cur.get("rolledBack") is False,
                 "direct bad-sha: state failed without rollback", json.dumps(cur))

        # 5. invalid inputs / unknown version
        rc, out, err = run_script(script, args.fetch_bin, [
            "apply", "--source", src, "--version", "9.9.9", "--data-dir", data3,
            "--root", root3, "--no-reboot"])
        ck.check(rc != 0 and ("不存在版本" in err or "不存在版本" in out),
                 "direct invalid: unknown version rejected", (err + out)[-300:])
        rc, out, err = run_script(script, args.fetch_bin, [
            "apply", "--source", "file:///tmp/updates", "--version", "0.2.0", "--data-dir", data3,
            "--root", root3, "--no-reboot"])
        ck.check(rc != 0 and ("http://" in err or "http://" in out or "https://" in err or "https://" in out),
                 "direct invalid: non-http source rejected", (err + out)[-300:])
        rc, out, err = run_script(script, args.fetch_bin, [
            "apply", "--source", "http://127.0.0.1:1/updates/", "--version", "0.2.0", "--data-dir", data3,
            "--root", root3, "--no-reboot"])
        ck.check(rc != 0 and ("索引" in err or "索引" in out or "连接" in err or "连接" in out),
                 "direct invalid: unreachable source reports error", (err + out)[-300:])

        # 6. HTTPS download with custom CA (SSL_CERT_FILE)
        if shutil.which("openssl"):
            cert = os.path.join(work, "tls.crt")
            key = os.path.join(work, "tls.key")
            gen = subprocess.run([
                "openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes",
                "-keyout", key, "-out", cert, "-days", "1",
                "-subj", "/CN=127.0.0.1", "-addext", "subjectAltName=IP:127.0.0.1,DNS:localhost",
            ], stdout=subprocess.PIPE, stderr=subprocess.PIPE)
            if gen.returncode == 0:
                handler = functools.partial(QuietHandler, directory=work)
                srv_https = http.server.ThreadingHTTPServer(("127.0.0.1", 0), handler)
                ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
                ctx.load_cert_chain(cert, key)
                srv_https.socket = ctx.wrap_socket(srv_https.socket, server_side=True)
                threading.Thread(target=srv_https.serve_forever, daemon=True).start()
                https_src = "https://127.0.0.1:%d/updates/" % srv_https.server_address[1]
                roott, datat = os.path.join(work, "root-https"), os.path.join(work, "data-https")
                fx.prepare_sandbox_root(roott, datat)
                rc, out, err = run_script(script, args.fetch_bin, [
                    "apply", "--source", https_src, "--version", "0.2.0", "--data-dir", datat,
                    "--root", roott, "--no-reboot"], env_extra={"SSL_CERT_FILE": cert})
                ck.check(rc == 0 and fx.read_root_version(roott) == "0.2.0",
                         "direct https: HTTPS source update succeeds with trusted CA", (err + out)[-400:])
            else:
                print("SKIP: openssl cert generation failed")
        else:
            print("SKIP: openssl not installed; HTTPS fixture test skipped")
    finally:
        for s in (srv, srv_https):
            if s:
                try:
                    s.shutdown()
                    s.server_close()
                except Exception:
                    pass
        shutil.rmtree(work, ignore_errors=True)


def poll_task(server, token, task_id, timeout=90):
    deadline = time.time() + timeout
    last = None
    while time.time() < deadline:
        code, t = http_json(server, "GET", "/api/v1/tasks/" + urllib.parse.quote(task_id), token=token)
        if code == 200 and isinstance(t, dict):
            last = t
            if t.get("status") in ("succeeded", "failed", "cancelled"):
                return t
        time.sleep(0.3)
    return last or {}


def run_api(args, ck):
    server = args.server.rstrip("/")
    data_dir = args.data_dir
    code, login = http_json(server, "POST", "/api/v1/auth/login",
                            {"username": args.user, "password": args.password})
    if code != 200 or "token" not in login:
        ck.check(False, "api: admin login", "%s %s" % (code, login))
        return
    token = login["token"]

    code, _ = http_json(server, "GET", "/api/v1/system/update")
    ck.check(code == 401, "api: GET /system/update requires authentication", str(code))

    code, st0 = http_json(server, "GET", "/api/v1/system/update", token=token)
    ck.check(code == 200 and isinstance(st0, dict) and st0.get("updateRoot"),
             "api: GET /system/update returns status", "%s %s" % (code, st0))
    if code != 200 or not isinstance(st0, dict):
        return
    update_root = st0.get("updateRoot") or ""
    if update_root in ("", "/") and not args.allow_root:
        ck.check(False, "api: refusing to test destructive update on root '/' (dev must use sandbox VIRTAGENT_UPDATE_ROOT)")
        return
    ck.check(st0.get("runningVersion") and st0.get("installedVersion"),
             "api: status reports running/installed versions", json.dumps(st0))
    ck.check(st0.get("busy") is False, "api: status initially idle")

    # Reset config via API, then reset sandbox root/data on disk.
    code, stc = http_json(server, "PUT", "/api/v1/system/update/config",
                          {"sourceUrl": "", "autoReboot": True}, token=token)
    ck.check(code == 200 and stc.get("sourceUrl") == "" and stc.get("autoReboot") is True,
             "api: PUT config clears source and sets autoReboot", "%s %s" % (code, stc))
    fx.prepare_sandbox_root(update_root, data_dir)

    work = tempfile.mkdtemp(prefix="virtagent-update-api-")
    srv = None
    try:
        fixture = os.path.join(work, "updates")
        fx.build_fixture(fixture)
        srv = make_http_server(fixture)
        src = "http://127.0.0.1:%d/" % srv.server_address[1]

        code, body = http_json(server, "PUT", "/api/v1/system/update/config",
                               {"sourceUrl": "file:///etc", "autoReboot": False}, token=token)
        ck.check(code == 400, "api: rejects non-http source URL (400)", "%s %s" % (code, body))
        code, stc = http_json(server, "PUT", "/api/v1/system/update/config",
                              {"sourceUrl": src, "autoReboot": False}, token=token)
        ck.check(code == 200 and stc.get("sourceUrl") == src and stc.get("autoReboot") is False,
                 "api: saves source URL and autoReboot flag", "%s %s" % (code, stc))

        code, stc = http_json(server, "POST", "/api/v1/system/update/check", {}, token=token)
        vers = [v.get("version") for v in (stc.get("available") or [])]
        ck.check(code == 200 and vers == ["0.3.0", "0.2.0", "0.1.0"] and stc.get("latest") == "0.3.0"
                 and not stc.get("indexError"),
                 "api: check lists available versions sorted by version", "%s %s" % (code, stc.get("available")))
        v010 = next((v for v in stc.get("available") or [] if v.get("version") == "0.1.0"), {})
        ck.check(v010.get("current") is True and v010.get("installed") is True,
                 "api: current version flagged in available list", json.dumps(v010))

        code, _ = http_json(server, "POST", "/api/v1/system/update/apply", {"version": "9.9.9"}, token=token)
        ck.check(code == 404, "api: apply unknown version returns 404", str(code))
        code, _ = http_json(server, "POST", "/api/v1/system/update/apply", {"version": "0.1.0"}, token=token)
        ck.check(code == 409, "api: apply already-installed version returns 409", str(code))
        code, _ = http_json(server, "POST", "/api/v1/system/update/rollback",
                            {"version": "0.1.0"}, token=token)
        ck.check(code == 409, "api: rollback to current version returns 409", str(code))

        # Apply 0.2.0 (upgrade)
        code, acc = http_json(server, "POST", "/api/v1/system/update/apply", {"version": "0.2.0"}, token=token)
        ck.check(code == 202 and acc.get("taskId"), "api: apply 0.2.0 accepted (202 task)", "%s %s" % (code, acc))
        t = poll_task(server, token, acc.get("taskId", ""))
        ck.check(t.get("status") == "succeeded", "api: apply 0.2.0 task succeeds", json.dumps(t)[:600])
        ck.check(len(t.get("steps") or []) >= 3 and t.get("progress") == 100,
                 "api: apply task reports progress steps", "steps=%d progress=%s" % (len(t.get("steps") or []), t.get("progress")))
        code, st = http_json(server, "GET", "/api/v1/system/update", token=token)
        cur = st.get("lastOperation") or {}
        ck.check(st.get("installedVersion") == "0.2.0" and st.get("runningVersion") != "0.2.0"
                 and st.get("rebootRequired") is True,
                 "api: status after apply shows installed 0.2.0 + rebootRequired", json.dumps(st)[:500])
        ck.check(cur.get("status") == "success" and cur.get("action") == "apply"
                 and cur.get("toVersion") == "0.2.0" and cur.get("rebootRequired") is True,
                 "api: last operation recorded as successful apply", json.dumps(cur))
        ck.check(fx.read_root_version(update_root) == "0.2.0"
                 and fx.read_root_file(update_root, "boot/vmlinuz") == b"NEW-KERNEL-0.2.0\n"
                 and fx.read_root_file(update_root, "opt/version-marker") == b"marker-0.2.0\n",
                 "api: sandbox root files updated (version/kernel/marker)")
        ck.check(any(b.get("fromVersion") == "0.1.0" for b in (st.get("backups") or [])),
                 "api: backup for 0.1.0 listed in status")
        v020 = next((v for v in (st.get("available") or []) if v.get("version") == "0.2.0"), {})
        ck.check(v020.get("installed") is True and v020.get("current") is False,
                 "api: 0.2.0 marked installed but not running before reboot", json.dumps(v020))
        ck.check(st.get("busy") is False, "api: busy cleared after apply")
        code, ev = http_json(server, "GET", "/api/v1/events?limit=50", token=token)
        ck.check(any(e.get("type") == "system.update.succeeded" for e in (ev.get("events") or [])),
                 "api: success event recorded")
        code, au = http_json(server, "GET", "/api/v1/audit?limit=50", token=token)
        ck.check(any(a.get("action") == "system.update.apply" for a in (au.get("audit") or [])),
                 "api: apply audit record written")

        code, _ = http_json(server, "POST", "/api/v1/system/update/apply", {"version": "0.2.0"}, token=token)
        ck.check(code == 409, "api: re-applying installed 0.2.0 returns 409", str(code))

        # Failure package 0.3.0: task fails, automatic rollback restores 0.2.0
        code, acc = http_json(server, "POST", "/api/v1/system/update/apply", {"version": "0.3.0"}, token=token)
        ck.check(code == 202 and acc.get("taskId"), "api: apply 0.3.0 accepted for failure-path test",
                 "%s %s" % (code, acc))
        t = poll_task(server, token, acc.get("taskId", ""))
        ck.check(t.get("status") == "failed" and "回滚" in ((t.get("error") or "") + (t.get("message") or "")),
                 "api: failed apply task reports rollback error", json.dumps(t)[:500])
        code, st = http_json(server, "GET", "/api/v1/system/update", token=token)
        cur = st.get("lastOperation") or {}
        ck.check(cur.get("status") == "failed" and cur.get("rolledBack") is True
                 and "回滚" in (cur.get("error") or ""),
                 "api: status records failed operation with rolledBack", json.dumps(cur)[:500])
        ck.check(fx.read_root_version(update_root) == "0.2.0"
                 and fx.read_root_file(update_root, "boot/vmlinuz") == b"NEW-KERNEL-0.2.0\n"
                 and fx.read_root_file(update_root, "opt/version-marker") == b"marker-0.2.0\n"
                 and fx.read_root_file(update_root, "opt/zz-fail/keep") == b"keep\n",
                 "api: failed 0.3.0 apply automatically rolled back to 0.2.0")
        code, ev = http_json(server, "GET", "/api/v1/events?limit=50", token=token)
        ck.check(any(e.get("type") == "system.update.failed" for e in (ev.get("events") or [])),
                 "api: failure event recorded")

        # Rollback to 0.1.0 from local backup
        code, _ = http_json(server, "POST", "/api/v1/system/update/rollback",
                            {"version": "9.9.9", "localBackup": True}, token=token)
        ck.check(code == 404, "api: rollback to unknown local backup returns 404", str(code))
        code, acc = http_json(server, "POST", "/api/v1/system/update/rollback",
                              {"version": "0.1.0", "localBackup": True}, token=token)
        ck.check(code == 202 and acc.get("taskId"), "api: rollback 0.1.0 from local backup accepted",
                 "%s %s" % (code, acc))
        t = poll_task(server, token, acc.get("taskId", ""))
        ck.check(t.get("status") == "succeeded", "api: local-backup rollback task succeeds", json.dumps(t)[:500])
        code, st = http_json(server, "GET", "/api/v1/system/update", token=token)
        cur = st.get("lastOperation") or {}
        ck.check(st.get("installedVersion") == "0.1.0" and cur.get("action") == "rollback"
                 and cur.get("status") == "success" and cur.get("toVersion") == "0.1.0",
                 "api: rollback to 0.1.0 recorded as successful rollback", json.dumps(cur)[:400])
        ck.check(fx.read_root_version(update_root) == "0.1.0"
                 and fx.read_root_file(update_root, "boot/vmlinuz") == b"OLD-KERNEL-0.1.0\n"
                 and fx.read_root_file(update_root, "opt/version-marker") == b"marker-0.1.0\n"
                 and fx.read_root_file(update_root, "opt/zz-fail/keep") == b"keep\n",
                 "api: local-backup rollback restored 0.1.0 files")
        ck.check(len(st.get("history") or []) >= 3, "api: history retains apply/failure/rollback entries")

        # Apply 0.2.0 then rollback via source package (downgrade), not local backup
        code, acc = http_json(server, "POST", "/api/v1/system/update/apply", {"version": "0.2.0"}, token=token)
        t = poll_task(server, token, acc.get("taskId", "")) if code == 202 else {}
        ck.check(code == 202 and t.get("status") == "succeeded", "api: re-apply 0.2.0 succeeds before source rollback",
                 "%s %s" % (code, t.get("status")))
        code, acc = http_json(server, "POST", "/api/v1/system/update/rollback",
                              {"version": "0.1.0", "localBackup": False}, token=token)
        ck.check(code == 202 and acc.get("taskId"), "api: rollback 0.1.0 via source package accepted",
                 "%s %s" % (code, acc))
        t = poll_task(server, token, acc.get("taskId", ""))
        ck.check(t.get("status") == "succeeded", "api: source-package rollback task succeeds", json.dumps(t)[:500])
        code, st = http_json(server, "GET", "/api/v1/system/update", token=token)
        cur = st.get("lastOperation") or {}
        ck.check(st.get("installedVersion") == "0.1.0" and cur.get("action") == "rollback"
                 and cur.get("status") == "success" and fx.read_root_version(update_root) == "0.1.0"
                 and fx.read_root_file(update_root, "boot/vmlinuz") == b"OLD-KERNEL-0.1.0\n",
                 "api: source-package rollback restored 0.1.0", json.dumps(cur)[:400])

        # Source error handling: unreachable source -> 502 + indexError in status
        code, st = http_json(server, "PUT", "/api/v1/system/update/config",
                             {"sourceUrl": "http://127.0.0.1:1/updates/", "autoReboot": True}, token=token)
        ck.check(code == 200, "api: saves unreachable source for error test", str(code))
        code, chk = http_json(server, "POST", "/api/v1/system/update/check", {}, token=token)
        ck.check(code == 502 and chk.get("error", {}).get("code") == "update_source_error",
                 "api: unreachable source check returns 502 update_source_error", "%s %s" % (code, chk))
        code, st = http_json(server, "GET", "/api/v1/system/update", token=token)
        ck.check(bool(st.get("indexError")) and (st.get("available") or []) == [],
                 "api: status exposes indexError when source unreachable", json.dumps(st)[:400])
    finally:
        if srv:
            try:
                srv.shutdown()
                srv.server_close()
            except Exception:
                pass
        shutil.rmtree(work, ignore_errors=True)
        # Clean up dev state: clear source, reset sandbox root/state/backups.
        try:
            http_json(server, "PUT", "/api/v1/system/update/config",
                      {"sourceUrl": "", "autoReboot": True}, token=token)
        except Exception:
            pass
        try:
            fx.prepare_sandbox_root(update_root, data_dir)
        except Exception:
            pass


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--direct", action="store_true")
    ap.add_argument("--api", action="store_true")
    ap.add_argument("--server", default="http://127.0.0.1:8080")
    ap.add_argument("--user", default="admin")
    ap.add_argument("--password", default="virtagent123")
    ap.add_argument("--data-dir", default="/var/lib/virtagentos")
    ap.add_argument("--fetch-bin", default=os.path.join(ROOT, "artifacts", "bin", "virtagent-fetch"))
    ap.add_argument("--allow-root", action="store_true")
    args = ap.parse_args()
    if not args.direct and not args.api:
        args.direct = True
        args.api = True
    ck = Checker()
    if args.direct:
        run_direct(args, ck)
    if args.api:
        run_api(args, ck)
    return ck.finish()


if __name__ == "__main__":
    sys.exit(main())
