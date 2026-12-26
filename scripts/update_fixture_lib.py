#!/usr/bin/env python3
"""Shared synthetic update fixture builder for VirtAgentOS update tests."""
import hashlib
import io
import json
import os
import shutil
import tarfile
import time
import zipfile

KEY_FILES = (
    "boot/vmlinuz",
    "etc/virtagentos/version",
    "etc/virtagentos/virtagentos.conf",
    "usr/bin/virtagentd",
    "usr/bin/virtagent",
    "usr/bin/virtagent-fetch",
    "usr/libexec/virtagentos/virtagent-update",
)


def sha256_bytes(data):
    return hashlib.sha256(data).hexdigest()


def sha256_file(path):
    h = hashlib.sha256()
    with open(path, "rb") as f:
        while True:
            b = f.read(1024 * 1024)
            if not b:
                break
            h.update(b)
    return h.hexdigest()


def build_package(dest_dir, version, files, notes=""):
    """files: dict rel -> bytes (mode defaults 0755 for usr/* else 0644)."""
    os.makedirs(dest_dir, exist_ok=True)
    tar_buf = io.BytesIO()
    with tarfile.open(fileobj=tar_buf, mode="w:gz", compresslevel=6, format=tarfile.GNU_FORMAT) as tf:
        for rel in sorted(files):
            data = files[rel]
            mode = 0o755 if rel.startswith(("usr/bin/", "usr/libexec/")) else 0o644
            ti = tarfile.TarInfo(rel)
            ti.size = len(data)
            ti.mode = mode
            ti.mtime = 1767225600
            ti.uid = ti.gid = 0
            ti.uname = ti.gname = "root"
            tf.addfile(ti, io.BytesIO(data))
    manifest = {
        "formatVersion": 1,
        "product": "VirtAgentOS",
        "version": version,
        "buildTime": "2026-01-01T00:00:00Z",
        "rootfs": "rootfs.tar.gz",
        "kernel": "boot/vmlinuz",
        "fileCount": len(files),
        "notes": notes,
        "files": [{"path": k, "sha256": sha256_bytes(files[k])} for k in KEY_FILES],
    }
    name = "virtagentos-%s-x86_64-update.zip" % version
    path = os.path.join(dest_dir, name)
    with zipfile.ZipFile(path, "w", zipfile.ZIP_DEFLATED) as zf:
        zf.writestr("manifest.json", json.dumps(manifest, ensure_ascii=False, indent=2))
        zf.writestr("rootfs.tar.gz", tar_buf.getvalue())
    return {
        "version": version,
        "file": name,
        "sha256": sha256_file(path),
        "size": os.path.getsize(path),
        "releasedAt": "2026-01-01T00:00:00Z",
        "notes": notes,
    }


def _package_files(version, kernel, marker, include_conflict=False):
    files = {
        "boot/vmlinuz": (kernel + "\n").encode(),
        "etc/virtagentos/version": (version + "\n").encode(),
        "etc/virtagentos/virtagentos.conf": ("VIRTAGENT_PORT=8080 # fixture " + version + "\n").encode(),
        "usr/bin/virtagentd": ("virtagentd-" + version + "\n").encode(),
        "usr/bin/virtagent": ("virtagent-" + version + "\n").encode(),
        "usr/bin/virtagent-fetch": ("virtagent-fetch-" + version + "\n").encode(),
        "usr/libexec/virtagentos/virtagent-update": ("virtagent-update-" + version + "\n").encode(),
        "opt/version-marker": (marker + "\n").encode(),
    }
    if include_conflict:
        files["opt/zz-fail"] = b"this is a file where the sandbox has a directory\n"
    return files


def build_fixture(dest_dir):
    """Create synthetic packages 0.1.0, 0.2.0 (good) and 0.3.0 (apply failure)."""
    os.makedirs(dest_dir, exist_ok=True)
    entries = [
        build_package(dest_dir, "0.1.0", _package_files("0.1.0", "OLD-KERNEL-0.1.0", "marker-0.1.0"), "fixture 0.1.0"),
        build_package(dest_dir, "0.2.0", _package_files("0.2.0", "NEW-KERNEL-0.2.0", "marker-0.2.0"), "fixture 0.2.0"),
        build_package(dest_dir, "0.3.0", _package_files("0.3.0", "NEW-KERNEL-0.3.0", "marker-0.3.0", True), "fixture 0.3.0 (fails apply to test rollback)"),
    ]
    entries.sort(key=lambda e: [int(x) for x in e["version"].split(".")], reverse=True)
    index = {
        "formatVersion": 1,
        "product": "VirtAgentOS",
        "latest": entries[0]["version"],
        "versions": entries,
    }
    with open(os.path.join(dest_dir, "index.json"), "w", encoding="utf-8") as f:
        json.dump(index, f, ensure_ascii=False, indent=2)
        f.write("\n")
    return index


def prepare_sandbox_root(root, data_dir=None, version="0.1.0"):
    """Reset a sandbox root tree to a deterministic old version."""
    if os.path.abspath(root) == "/":
        raise RuntimeError("refusing to reset / as an update sandbox root")
    shutil.rmtree(root, ignore_errors=True)
    files = {
        "etc/virtagentos/version": (version + "\n").encode(),
        "etc/virtagentos/virtagentos.conf": b"VIRTAGENT_PORT=8080 # fixture old\n",
        "boot/vmlinuz": b"OLD-KERNEL-0.1.0\n",
        "usr/bin/virtagentd": b"virtagentd-0.1.0\n",
        "usr/bin/virtagent": b"virtagent-0.1.0\n",
        "usr/bin/virtagent-fetch": b"virtagent-fetch-0.1.0\n",
        "usr/libexec/virtagentos/virtagent-update": b"virtagent-update-0.1.0\n",
        "opt/version-marker": b"marker-0.1.0\n",
    }
    for rel, data in files.items():
        full = os.path.join(root, rel)
        os.makedirs(os.path.dirname(full), exist_ok=True)
        with open(full, "wb") as f:
            f.write(data)
        os.chmod(full, 0o755 if rel.startswith(("usr/bin/", "usr/libexec/")) else 0o644)
    # Non-empty directory used to force the 0.3.0 package apply failure path.
    os.makedirs(os.path.join(root, "opt", "zz-fail"), exist_ok=True)
    with open(os.path.join(root, "opt", "zz-fail", "keep"), "w", encoding="utf-8") as f:
        f.write("keep\n")
    if data_dir:
        updates = os.path.join(data_dir, "updates")
        for sub in ("backups", "staging", "tmp"):
            shutil.rmtree(os.path.join(updates, sub), ignore_errors=True)
            os.makedirs(os.path.join(updates, sub), exist_ok=True)
        for name in ("state.json", "config.json", "update.log"):
            try:
                os.remove(os.path.join(updates, name))
            except FileNotFoundError:
                pass


def read_root_version(root):
    try:
        with open(os.path.join(root, "etc", "virtagentos", "version"), "r", encoding="utf-8") as f:
            return f.read().strip()
    except FileNotFoundError:
        return ""


def read_root_file(root, rel):
    try:
        with open(os.path.join(root, rel), "rb") as f:
            return f.read()
    except FileNotFoundError:
        return None
