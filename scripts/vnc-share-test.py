#!/usr/bin/env python3
"""VirtAgentOS external VNC share verification using only the Python stdlib.

Covers:
  - default-disabled per-VM configuration and authenticated API access
  - validation (port range, API port conflict, invalid auth, missing password)
  - non-TLS None and VNC password authentication (DES challenge/response)
  - TLS/VeNCrypt None (X509None/TLSNone) and password (X509Vnc/TLSVnc)
  - auto-generated self-signed certificate SHA-256 fingerprint match
  - RFB framebuffer rendering, keyboard/mouse events and session liveness
  - port changes, occupied-port rollback for both configuration and listener
  - per-VM independent configuration and port uniqueness (optional --vm2)
  - stopped-VM listener behavior (status + immediate close)
  - disable/re-enable and persistent state file for restart restoration checks
  - --verify-restored mode for checking config/listener/TLS session after a
    virtagentd restart
"""
import argparse
import hashlib
import json
import os
import re
import socket
import ssl
import struct
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

FINGERPRINT_RE = re.compile(r"^SHA256:([0-9A-F]{2}:){31}[0-9A-F]{2}$")


class Checker:
    def __init__(self):
        self.passed = 0
        self.failed = 0

    def check(self, cond, name, detail=""):
        ok = bool(cond)
        if ok:
            self.passed += 1
            print("PASS: " + name)
        else:
            self.failed += 1
            print("FAIL: " + name + ((" — " + str(detail)) if detail != "" else ""))
        return ok

    def finish(self):
        print("VNC-SHARE-RESULT pass=%d fail=%d" % (self.passed, self.failed))
        return 0 if self.failed == 0 else 1


def http_json(server, method, path, body=None, token=None):
    url = server.rstrip("/") + path
    data = json.dumps(body).encode() if body is not None else None
    req = urllib.request.Request(url, data=data, method=method)
    if data is not None:
        req.add_header("Content-Type", "application/json")
    if token:
        req.add_header("Authorization", "Bearer " + token)
    try:
        with urllib.request.urlopen(req, timeout=15) as r:
            raw = r.read().decode() or "{}"
            try:
                return r.status, json.loads(raw)
            except Exception:
                return r.status, {"raw": raw}
    except urllib.error.HTTPError as e:
        try:
            raw = e.read().decode() or "{}"
            return e.code, json.loads(raw)
        except Exception:
            return e.code, {"raw": raw}
    except Exception as e:
        return 0, {"error": {"code": "connection_error", "message": str(e)}}


def api_call(server, token, method, path, body=None):
    return http_json(server, method, path, body=body, token=token)


# ---------------------------------------------------------------------------
# Minimal DES for RFC 6143 VNC Authentication (single 64-bit block ECB).
# ---------------------------------------------------------------------------
_IP = [58, 50, 42, 34, 26, 18, 10, 2, 60, 52, 44, 36, 28, 20, 12, 4,
       62, 54, 46, 38, 30, 22, 14, 6, 64, 56, 48, 40, 32, 24, 16, 8,
       57, 49, 41, 33, 25, 17, 9, 1, 59, 51, 43, 35, 27, 19, 11, 3,
       61, 53, 45, 37, 29, 21, 13, 5, 63, 55, 47, 39, 31, 23, 15, 7]
_FP = [40, 8, 48, 16, 56, 24, 64, 32, 39, 7, 47, 15, 55, 23, 63, 31,
       38, 6, 46, 14, 54, 22, 62, 30, 37, 5, 45, 13, 53, 21, 61, 29,
       36, 4, 44, 12, 52, 20, 60, 28, 35, 3, 43, 11, 51, 19, 59, 27,
       34, 2, 42, 10, 50, 18, 58, 26, 33, 1, 41, 9, 49, 17, 57, 25]
_E = [32, 1, 2, 3, 4, 5, 4, 5, 6, 7, 8, 9, 8, 9, 10, 11, 12, 13,
      12, 13, 14, 15, 16, 17, 16, 17, 18, 19, 20, 21, 20, 21, 22, 23,
      24, 25, 24, 25, 26, 27, 28, 29, 28, 29, 30, 31, 32, 1]
_P = [16, 7, 20, 21, 29, 12, 28, 17, 1, 15, 23, 26, 5, 18, 31, 10,
      2, 8, 24, 14, 32, 27, 3, 9, 19, 13, 30, 6, 22, 11, 4, 25]
_PC1 = [57, 49, 41, 33, 25, 17, 9, 1, 58, 50, 42, 34, 26, 18, 10, 2,
        59, 51, 43, 35, 27, 19, 11, 3, 60, 52, 44, 36, 63, 55, 47, 39,
        31, 23, 15, 7, 62, 54, 46, 38, 30, 22, 14, 6, 61, 53, 45, 37,
        29, 21, 13, 5, 28, 20, 12, 4]
_PC2 = [14, 17, 11, 24, 1, 5, 3, 28, 15, 6, 21, 10, 23, 19, 12, 4,
        26, 8, 16, 7, 27, 20, 13, 2, 41, 52, 31, 37, 47, 55, 30, 40,
        51, 45, 33, 48, 44, 49, 39, 56, 34, 53, 46, 42, 50, 36, 29, 32]
_SHIFTS = [1, 1, 2, 2, 2, 2, 2, 2, 1, 2, 2, 2, 2, 2, 2, 1]
_SBOX = [
    [[14, 4, 13, 1, 2, 15, 11, 8, 3, 10, 6, 12, 5, 9, 0, 7],
     [0, 15, 7, 4, 14, 2, 13, 1, 10, 6, 12, 11, 9, 5, 3, 8],
     [4, 1, 14, 8, 13, 6, 2, 11, 15, 12, 9, 7, 3, 10, 5, 0],
     [15, 12, 8, 2, 4, 9, 1, 7, 5, 11, 3, 14, 10, 0, 6, 13]],
    [[15, 1, 8, 14, 6, 11, 3, 4, 9, 7, 2, 13, 12, 0, 5, 10],
     [3, 13, 4, 7, 15, 2, 8, 14, 12, 0, 1, 10, 6, 9, 11, 5],
     [0, 14, 7, 11, 10, 4, 13, 1, 5, 8, 12, 6, 9, 3, 2, 15],
     [13, 8, 10, 1, 3, 15, 4, 2, 11, 6, 7, 12, 0, 5, 14, 9]],
    [[10, 0, 9, 14, 6, 3, 15, 5, 1, 13, 12, 7, 11, 4, 2, 8],
     [13, 7, 0, 9, 3, 4, 6, 10, 2, 8, 5, 14, 12, 11, 15, 1],
     [13, 6, 4, 9, 8, 15, 3, 0, 11, 1, 2, 12, 5, 10, 14, 7],
     [1, 10, 13, 0, 6, 9, 8, 7, 4, 15, 14, 3, 11, 5, 2, 12]],
    [[7, 13, 14, 3, 0, 6, 9, 10, 1, 2, 8, 5, 11, 12, 4, 15],
     [13, 8, 11, 5, 6, 15, 0, 3, 4, 7, 2, 12, 1, 10, 14, 9],
     [10, 6, 9, 0, 12, 11, 7, 13, 15, 1, 3, 14, 5, 2, 8, 4],
     [3, 15, 0, 6, 10, 1, 13, 8, 9, 4, 5, 11, 12, 7, 2, 14]],
    [[2, 12, 4, 1, 7, 10, 11, 6, 8, 5, 3, 15, 13, 0, 14, 9],
     [14, 11, 2, 12, 4, 7, 13, 1, 5, 0, 15, 10, 3, 9, 8, 6],
     [4, 2, 1, 11, 10, 13, 7, 8, 15, 9, 12, 5, 6, 3, 0, 14],
     [11, 8, 12, 7, 1, 14, 2, 13, 6, 15, 0, 9, 10, 4, 5, 3]],
    [[12, 1, 10, 15, 9, 2, 6, 8, 0, 13, 3, 4, 14, 7, 5, 11],
     [10, 15, 4, 2, 7, 12, 9, 5, 6, 1, 13, 14, 0, 11, 3, 8],
     [9, 14, 15, 5, 2, 8, 12, 3, 7, 0, 4, 10, 1, 13, 11, 6],
     [4, 3, 2, 12, 9, 5, 15, 10, 11, 14, 1, 7, 6, 0, 8, 13]],
    [[4, 11, 2, 14, 15, 0, 8, 13, 3, 12, 9, 7, 5, 10, 6, 1],
     [13, 0, 11, 7, 4, 9, 1, 10, 14, 3, 5, 12, 2, 15, 8, 6],
     [1, 4, 11, 13, 12, 3, 7, 14, 10, 15, 6, 8, 0, 5, 9, 2],
     [6, 11, 13, 8, 1, 4, 10, 7, 9, 5, 0, 15, 14, 2, 3, 12]],
    [[13, 2, 8, 4, 6, 15, 11, 1, 10, 9, 3, 14, 5, 0, 12, 7],
     [1, 15, 13, 8, 10, 3, 7, 4, 12, 5, 6, 11, 0, 14, 9, 2],
     [7, 11, 4, 1, 9, 12, 14, 2, 0, 6, 10, 13, 15, 3, 5, 8],
     [2, 1, 14, 7, 4, 10, 8, 13, 15, 12, 9, 0, 3, 5, 6, 11]],
]


def _bytes_to_bits(data):
    return [(byte >> (7 - i)) & 1 for byte in data for i in range(8)]


def _bits_to_bytes(bits):
    out = bytearray()
    for i in range(0, len(bits), 8):
        val = 0
        for b in bits[i:i + 8]:
            val = (val << 1) | b
        out.append(val)
    return bytes(out)


def _permute(bits, table):
    return [bits[i - 1] for i in table]


def _des_encrypt_block(key, block):
    k56 = _permute(_bytes_to_bits(key), _PC1)
    c, d = k56[:28], k56[28:]
    subkeys = []
    for shift in _SHIFTS:
        c = c[shift:] + c[:shift]
        d = d[shift:] + d[:shift]
        subkeys.append(_permute(c + d, _PC2))
    bits = _permute(_bytes_to_bits(block), _IP)
    left, right = bits[:32], bits[32:]
    for sk in subkeys:
        x = [a ^ b for a, b in zip(_permute(right, _E), sk)]
        sout = []
        for i in range(8):
            chunk = x[i * 6:(i + 1) * 6]
            row = (chunk[0] << 1) | chunk[5]
            col = (chunk[1] << 3) | (chunk[2] << 2) | (chunk[3] << 1) | chunk[4]
            val = _SBOX[i][row][col]
            sout.extend([(val >> (3 - j)) & 1 for j in range(4)])
        f = _permute(sout, _P)
        left, right = right, [a ^ b for a, b in zip(left, f)]
    return _bits_to_bytes(_permute(right + left, _FP))


def vnc_auth_response(password, challenge):
    pb = password.encode("utf-8")
    key = bytearray(8)
    for i in range(8):
        c = pb[i] if i < len(pb) else 0
        key[i] = int(("{:08b}".format(c))[::-1], 2)
    return _des_encrypt_block(bytes(key), challenge[:8]) + _des_encrypt_block(bytes(key), challenge[8:16])


def recv_exact(sock, n, timeout=20):
    sock.settimeout(timeout)
    buf = bytearray()
    while len(buf) < n:
        chunk = sock.recv(n - len(buf))
        if not chunk:
            raise EOFError("socket closed while waiting for %d bytes (got %d)" % (n, len(buf)))
        buf += chunk
    return bytes(buf)


def recv_u32(sock, timeout=20):
    return struct.unpack(">I", recv_exact(sock, 4, timeout))[0]


def rfb_read_framebuffer(sock, timeout=25):
    deadline = time.time() + timeout
    while time.time() < deadline:
        remaining = max(1.0, deadline - time.time())
        typ = recv_exact(sock, 1, remaining)[0]
        if typ == 0:
            recv_exact(sock, 1, remaining)
            nrect = struct.unpack(">H", recv_exact(sock, 2, remaining))[0]
            raw_bytes = 0
            nonzero = 0
            for _ in range(nrect):
                x, y, w, h, enc = struct.unpack(">HHHHi", recv_exact(sock, 12, remaining))
                if enc == 0:
                    data = recv_exact(sock, w * h * 4, max(5.0, deadline - time.time()))
                    raw_bytes += len(data)
                    nonzero += len(data) - data.count(0)
                elif enc == -223:  # DesktopSize pseudo-encoding
                    continue
                else:
                    raise AssertionError("unexpected RFB encoding %d" % enc)
            return raw_bytes, nonzero, nrect
        if typ == 1:
            tail = recv_exact(sock, 5, remaining)
            count = struct.unpack(">H", tail[3:5])[0]
            recv_exact(sock, count * 6, remaining)
        elif typ == 2:
            continue
        elif typ == 3:
            tail = recv_exact(sock, 7, remaining)
            ln = struct.unpack(">I", tail[3:7])[0]
            recv_exact(sock, ln, remaining)
        else:
            raise AssertionError("unexpected RFB server message type %d" % typ)
    raise TimeoutError("RFB timeout waiting for FramebufferUpdate")


def rfb_session(host, port, auth="none", tls=False, password="", expect_auth_fail=False, timeout=20, subtype=None):
    """Run a full RFB session (or stop after an expected auth failure)."""
    raw = socket.create_connection((host, port), timeout=timeout)
    sock = raw
    fp = ""
    try:
        banner = recv_exact(sock, 12, timeout)
        if banner != b"RFB 003.008\n":
            raise AssertionError("unexpected RFB banner %r" % banner)
        sock.sendall(b"RFB 003.008\n")
        n = recv_exact(sock, 1, timeout)[0]
        if n == 0:
            rl = recv_u32(sock, timeout)
            reason = recv_exact(sock, rl, timeout).decode("utf-8", "replace")
            raise AssertionError("server refused connection: " + reason)
        types = list(recv_exact(sock, n, timeout))
        if tls:
            if types != [19]:
                raise AssertionError("expected only VeNCrypt(19), got %r" % types)
            sock.sendall(b"\x13")
            ver = recv_exact(sock, 2, timeout)
            if ver != b"\x00\x02":
                raise AssertionError("unexpected VeNCrypt version %r" % ver)
            sock.sendall(b"\x00\x02")
            ack = recv_exact(sock, 1, timeout)
            if ack != b"\x00":
                raise AssertionError("VeNCrypt version not accepted: %r" % ack)
            count = recv_exact(sock, 1, timeout)[0]
            subtypes = list(struct.unpack(">%dI" % count, recv_exact(sock, count * 4, timeout)))
            expected = [261, 258] if auth == "password" else [260, 257]
            if not all(s in subtypes for s in expected):
                raise AssertionError("missing VeNCrypt subtypes %r in %r" % (expected, subtypes))
            chosen = subtype if subtype is not None else (258 if auth == "password" else 257)
            if chosen not in subtypes:
                raise AssertionError("requested VeNCrypt subtype %d not offered in %r" % (chosen, subtypes))
            sock.sendall(struct.pack(">I", chosen))
            ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_CLIENT)
            ctx.check_hostname = False
            ctx.verify_mode = ssl.CERT_NONE
            try:
                ctx.minimum_version = ssl.TLSVersion.TLSv1_2
            except Exception:
                pass
            sock = ctx.wrap_socket(sock, server_hostname="localhost")
            sock.settimeout(timeout)
            der = sock.getpeercert(binary_form=True)
            fp = "SHA256:" + ":".join("%02X" % b for b in hashlib.sha256(der).digest())
        else:
            expected_types = [2] if auth == "password" else [1]
            if types != expected_types:
                raise AssertionError("expected security types %r, got %r" % (expected_types, types))
            sock.sendall(bytes(expected_types))
        if auth == "password":
            challenge = recv_exact(sock, 16, timeout)
            sock.sendall(vnc_auth_response(password, challenge))
        result = recv_u32(sock, timeout)
        if result != 0:
            reason = ""
            try:
                rl = recv_u32(sock, 5)
                if rl <= 4096:
                    reason = recv_exact(sock, rl, 5).decode("utf-8", "replace")
            except Exception:
                pass
            if expect_auth_fail:
                return {"auth_status": result, "reason": reason, "cert_fingerprint": fp}
            raise AssertionError("security result failed (%d): %s" % (result, reason))
        if expect_auth_fail:
            raise AssertionError("authentication unexpectedly succeeded")
        sock.sendall(b"\x01")  # ClientInit shared
        init = recv_exact(sock, 24, timeout)
        width, height = struct.unpack(">HH", init[0:4])
        name_len = struct.unpack(">I", init[20:24])[0]
        name = recv_exact(sock, name_len, timeout) if name_len else b""
        if width <= 0 or height <= 0 or width > 8192 or height > 8192:
            raise AssertionError("invalid framebuffer size %dx%d" % (width, height))
        # 32bpp little-endian RGBX, raw + DesktopSize encodings.
        sock.sendall(bytes([0, 0, 0, 0, 32, 24, 0, 1, 0, 255, 0, 255, 0, 255, 16, 8, 0, 0, 0, 0]))
        sock.sendall(struct.pack(">BBH", 2, 0, 2) + struct.pack(">ii", 0, -223))
        sock.sendall(struct.pack(">BBHHHH", 3, 0, 0, 0, width, height))
        raw_bytes, nonzero, nrect = rfb_read_framebuffer(sock, timeout)
        tries = 0
        while nonzero == 0 and tries < 12:
            tries += 1
            time.sleep(0.5)
            sock.sendall(struct.pack(">BBHHHH", 3, 0, 0, 0, width, height))
            raw_bytes, nonzero, nrect = rfb_read_framebuffer(sock, timeout)
        # Keyboard + pointer events, then verify the session still serves updates.
        sock.sendall(struct.pack(">BBHI", 4, 1, 0, 0x61))
        sock.sendall(struct.pack(">BBHI", 4, 0, 0, 0x61))
        cx, cy = width // 2, height // 2
        sock.sendall(struct.pack(">BBHH", 5, 0, cx, cy))
        sock.sendall(struct.pack(">BBHH", 5, 1, cx, cy))
        sock.sendall(struct.pack(">BBHH", 5, 0, cx, cy))
        sock.sendall(struct.pack(">BBHHHH", 3, 0, 0, 0, width, height))
        raw2, nonzero2, nrect2 = rfb_read_framebuffer(sock, timeout)
        return {
            "width": width,
            "height": height,
            "name": name.decode("utf-8", "replace"),
            "raw_bytes": raw_bytes,
            "nonzero": nonzero,
            "nrect": nrect,
            "raw_bytes_after_input": raw2,
            "nonzero_after_input": nonzero2,
            "cert_fingerprint": fp,
        }
    finally:
        try:
            sock.close()
        except Exception:
            pass


def free_tcp_port():
    s = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    s.bind(("0.0.0.0", 0))
    port = s.getsockname()[1]
    s.close()
    if port < 1024 or port == 8080:
        return free_tcp_port()
    return port


def port_closed(host, port):
    try:
        c = socket.create_connection((host, port), timeout=1.5)
        c.close()
        return False
    except OSError:
        return True


def check_immediate_close(host, port, timeout=4):
    try:
        c = socket.create_connection((host, port), timeout=timeout)
        c.settimeout(timeout)
        try:
            data = c.recv(1)
        except ConnectionResetError:
            c.close()
            return True
        c.close()
        return data == b""
    except Exception:
        return False


def put(api, token, vm, body):
    return api_call(api, token, "PUT", "/api/v1/vms/%s/vnc-share" % urllib.parse.quote(vm, safe=""), body)


def get(api, token, vm):
    return api_call(api, token, "GET", "/api/v1/vms/%s/vnc-share" % urllib.parse.quote(vm, safe=""))


def run_full(args, ck):
    server = args.server.rstrip("/")
    u = urllib.parse.urlparse(server)
    tcp_host = u.hostname or "127.0.0.1"
    code, login = http_json(server, "POST", "/api/v1/auth/login", {"username": args.user, "password": args.password})
    if code != 200 or "token" not in login:
        ck.check(False, "VNC share: admin login", "%s %s" % (code, login))
        return
    token = login["token"]
    vm = args.vm
    vm_q = urllib.parse.quote(vm, safe="")
    vnc_pw = args.vnc_password

    code, _ = http_json(server, "GET", "/api/v1/vms/%s/vnc-share" % vm_q)
    ck.check(code == 401, "VNC share: API requires authentication (401)", str(code))

    code, info = get(server, token, vm)
    if not ck.check(code == 200, "VNC share: GET config succeeds", "%s %s" % (code, info)):
        return
    if not args.skip_default_check:
        ck.check(info.get("enabled") is False and info.get("listening") is False and info.get("status") == "disabled",
                 "VNC share: default disabled and not listening", json.dumps(info))
        ck.check(info.get("port") == 0 and info.get("auth") == "none" and info.get("tls") is False and info.get("passwordSet") is False,
                 "VNC share: default config (port 0 / none / no TLS / no password)", json.dumps(info))
        sp = info.get("suggestedPort")
        ck.check(isinstance(sp, int) and sp >= 5900, "VNC share: UI suggested port >= 5900", str(sp))
        ck.check("password" not in json.dumps(info).replace("passwordSet", ""), "VNC share: API does not expose password")

    # Validation failures before any listener is created.
    code, _ = put(server, token, vm, {"enabled": True, "port": 80, "auth": "none", "tls": False})
    ck.check(code == 400, "VNC share: rejects privileged port 80", str(code))
    code, _ = put(server, token, vm, {"enabled": True, "port": 70000, "auth": "none", "tls": False})
    ck.check(code == 400, "VNC share: rejects port > 65535", str(code))
    code, _ = put(server, token, vm, {"enabled": True, "port": 0, "auth": "none", "tls": False})
    ck.check(code == 400, "VNC share: rejects enabled with port 0", str(code))
    code, _ = put(server, token, vm, {"enabled": True, "port": free_tcp_port(), "auth": "bogus", "tls": False})
    ck.check(code == 400, "VNC share: rejects unknown auth mode", str(code))
    p_tmp = free_tcp_port()
    code, _ = put(server, token, vm, {"enabled": True, "port": p_tmp, "auth": "password", "tls": False})
    ck.check(code == 400, "VNC share: password auth requires a password", str(code))
    code, _ = put(server, token, vm, {"enabled": True, "port": p_tmp, "auth": "password", "tls": False, "password": "123456789"})
    ck.check(code == 400, "VNC share: rejects VNC password longer than 8 bytes", str(code))
    code, _ = put(server, token, vm, {"enabled": True, "port": p_tmp, "auth": "none", "tls": False, "password": "oops"})
    ck.check(code == 400, "VNC share: rejects password when auth mode is none", str(code))
    code, _ = put(server, token, vm, {"enabled": True, "port": 8080, "auth": "none", "tls": False})
    ck.check(code == 409, "VNC share: rejects management API port conflict (409)", str(code))

    p_none = free_tcp_port()
    code, info = put(server, token, vm, {"enabled": True, "port": p_none, "auth": "none", "tls": False})
    if not ck.check(code == 200, "VNC share: enable non-TLS None listener", "%s %s" % (code, info)):
        return
    ck.check(info.get("enabled") is True and info.get("port") == p_none and info.get("auth") == "none"
             and info.get("tls") is False and info.get("passwordSet") is False,
             "VNC share: non-TLS None config applied", json.dumps(info))
    ck.check(info.get("listening") is True and info.get("status") == "listening",
             "VNC share: non-TLS None listener active", json.dumps(info))
    ck.check(info.get("connectAddress") == "%s:%d" % (tcp_host, p_none)
             and info.get("vncUri") == "vnc://%s:%d" % (tcp_host, p_none),
             "VNC share: connect address and vnc URI advertised", json.dumps(info))
    res = rfb_session(tcp_host, p_none, auth="none", tls=False)
    ck.check(res["width"] > 0 and res["height"] > 0 and res["raw_bytes"] > 0 and res["nrect"] > 0,
             "VNC share: non-TLS None RFB framebuffer update received",
             "%dx%d bytes=%d rects=%d" % (res["width"], res["height"], res["raw_bytes"], res["nrect"]))
    ck.check(res["nonzero"] > 0, "VNC share: non-TLS None framebuffer has rendered pixels", "nonzero=%d" % res["nonzero"])
    ck.check(res["raw_bytes_after_input"] > 0, "VNC share: keyboard/mouse events relayed and session alive")
    code, console = api_call(server, token, "GET", "/api/v1/vms/%s/console" % vm_q)
    ck.check(code == 200 and str(console.get("listen", "")) in ("127.0.0.1", "::1", "localhost"),
             "VNC share: QEMU VNC backend remains loopback-only", json.dumps(console))

    # Non-TLS VNC password auth.
    code, info = put(server, token, vm, {"enabled": True, "port": p_none, "auth": "password", "tls": False, "password": "s3cr3t"})
    if not ck.check(code == 200 and info.get("auth") == "password" and info.get("passwordSet") is True,
                    "VNC share: non-TLS password auth configured", "%s %s" % (code, info)):
        return
    code, vmj = api_call(server, token, "GET", "/api/v1/vms/%s" % vm_q)
    dumped = json.dumps(info) + json.dumps(vmj)
    ck.check(code == 200 and "s3cr3t" not in dumped, "VNC share: password is never returned by VM/config APIs")
    secrets_dir = os.path.join(args.data_dir, "secrets")
    vm_id = info.get("vmId") or ""
    secret_file = os.path.join(secrets_dir, "vnc-" + vm_id)
    if os.path.isdir(secrets_dir):
        mode_ok = os.path.isfile(secret_file) and (os.stat(secret_file).st_mode & 0o777) == 0o600
        ck.check(mode_ok, "VNC share: password stored in 0600 secret file", secret_file)
        ck.check(os.path.isfile(secret_file) and open(secret_file, "rb").read() == b"s3cr3t",
                 "VNC share: secret file holds configured password")
        vm_file = os.path.join(args.data_dir, "vms", vm_id + ".json")
        ck.check(not os.path.isfile(vm_file) or "s3cr3t" not in open(vm_file, encoding="utf-8").read(),
                 "VNC share: VM metadata file does not contain the password")
    fail = rfb_session(tcp_host, p_none, auth="password", tls=False, password="wrongpw", expect_auth_fail=True)
    ck.check(fail["auth_status"] == 1 and "认证" in fail.get("reason", ""),
             "VNC share: non-TLS wrong VNC password rejected", json.dumps(fail))
    res = rfb_session(tcp_host, p_none, auth="password", tls=False, password="s3cr3t")
    ck.check(res["raw_bytes"] > 0 and res["nonzero"] > 0, "VNC share: non-TLS VNC password auth grants framebuffer access")
    code, aud = api_call(server, token, "GET", "/api/v1/audit?limit=30")
    audits = aud.get("audit", []) if code == 200 else []
    has_fail = any(a.get("action") == "vm.vnc_share.auth_failed" for a in audits)
    has_connect = any(a.get("action") == "vm.vnc_share.connect" for a in audits)
    ck.check(has_fail and has_connect, "VNC share: connect and auth failure are audited", str(code))

    # TLS/VeNCrypt None.
    p_tls = free_tcp_port()
    while p_tls == p_none:
        p_tls = free_tcp_port()
    code, tinfo = put(server, token, vm, {"enabled": True, "port": p_tls, "auth": "none", "tls": True, "clearPassword": True})
    if not ck.check(code == 200 and tinfo.get("tls") is True and tinfo.get("auth") == "none"
                    and tinfo.get("passwordSet") is False,
                    "VNC share: TLS None configured (old password cleared)", "%s %s" % (code, tinfo)):
        return
    fp = tinfo.get("tlsFingerprint", "")
    ck.check(bool(FINGERPRINT_RE.match(fp)), "VNC share: TLS SHA-256 fingerprint exposed", fp)
    ck.check(tinfo.get("listening") is True and tinfo.get("status") == "listening",
             "VNC share: TLS listener active", json.dumps(tinfo))
    tres = rfb_session(tcp_host, p_tls, auth="none", tls=True)
    ck.check(tres["cert_fingerprint"] == fp,
             "VNC share: TLS certificate matches advertised SHA-256 fingerprint",
             "%s != %s" % (tres["cert_fingerprint"], fp))
    ck.check(tres["raw_bytes"] > 0 and tres["nonzero"] > 0,
             "VNC share: TLS None VeNCrypt session grants framebuffer access")
    tkey = os.path.join(args.data_dir, "vnc-tls", "server.key")
    if os.path.isfile(tkey):
        ck.check((os.stat(tkey).st_mode & 0o777) == 0o600, "VNC share: auto-generated TLS key file has 0600 permissions", tkey)
    tres260 = rfb_session(tcp_host, p_tls, auth="none", tls=True, subtype=260)
    ck.check(tres260["cert_fingerprint"] == fp and tres260["nonzero"] > 0,
             "VNC share: VeNCrypt X509None (260) session grants framebuffer access")

    # TLS/VeNCrypt VNC password auth.
    code, tinfo = put(server, token, vm, {"enabled": True, "port": p_tls, "auth": "password", "tls": True, "password": vnc_pw})
    if not ck.check(code == 200 and tinfo.get("auth") == "password" and tinfo.get("tls") is True
                    and tinfo.get("passwordSet") is True and tinfo.get("tlsFingerprint") == fp,
                    "VNC share: TLS password configured reusing certificate", "%s %s" % (code, tinfo)):
        return
    tfail = rfb_session(tcp_host, p_tls, auth="password", tls=True, password="badpass", expect_auth_fail=True)
    ck.check(tfail["auth_status"] == 1 and tfail["cert_fingerprint"] == fp,
             "VNC share: TLS wrong VNC password rejected after TLS handshake", json.dumps(tfail))
    tres = rfb_session(tcp_host, p_tls, auth="password", tls=True, password=vnc_pw)
    ck.check(tres["cert_fingerprint"] == fp and tres["raw_bytes"] > 0 and tres["nonzero"] > 0,
             "VNC share: TLS VNC password auth grants framebuffer access")
    tres261 = rfb_session(tcp_host, p_tls, auth="password", tls=True, password=vnc_pw, subtype=261)
    ck.check(tres261["cert_fingerprint"] == fp and tres261["nonzero"] > 0,
             "VNC share: VeNCrypt X509Vnc (261) password auth grants framebuffer access")
    # Omitting password keeps the existing secret.
    code, retained = put(server, token, vm, {"enabled": True, "port": p_tls, "auth": "password", "tls": True})
    ck.check(code == 200 and retained.get("passwordSet") is True and retained.get("tlsFingerprint") == fp,
             "VNC share: updating TLS/config without password keeps existing secret", "%s %s" % (code, retained))
    tres = rfb_session(tcp_host, p_tls, auth="password", tls=True, password=vnc_pw)
    ck.check(tres["nonzero"] > 0, "VNC share: retained password still authenticates")

    # Change port: old listener closes, new listener works.
    p_new = free_tcp_port()
    while p_new in (p_none, p_tls):
        p_new = free_tcp_port()
    code, ninfo = put(server, token, vm, {"enabled": True, "port": p_new, "auth": "password", "tls": True})
    ck.check(code == 200 and ninfo.get("port") == p_new and ninfo.get("listening") is True,
             "VNC share: listener moved to new port", "%s %s" % (code, ninfo))
    ck.check(port_closed(tcp_host, p_tls), "VNC share: old port closed after port change")
    tres = rfb_session(tcp_host, p_new, auth="password", tls=True, password=vnc_pw)
    ck.check(tres["cert_fingerprint"] == fp and tres["nonzero"] > 0,
             "VNC share: new port serves TLS+password session")

    # Binding failure must roll back configuration and keep the old listener.
    busy = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    busy.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    busy.bind(("0.0.0.0", 0))
    busy.listen(1)
    p_busy = busy.getsockname()[1]
    try:
        code, err = put(server, token, vm, {"enabled": True, "port": p_busy, "auth": "none", "tls": False})
        ck.check(code == 409 and (err.get("error") or {}).get("code") == "port_unavailable",
                 "VNC share: occupied port returns 409 and rollback", "%s %s" % (code, err))
        code, curr = get(server, token, vm)
        ck.check(code == 200 and curr.get("port") == p_new and curr.get("auth") == "password"
                 and curr.get("tls") is True and curr.get("passwordSet") is True
                 and curr.get("status") == "listening" and curr.get("tlsFingerprint") == fp,
                 "VNC share: failed update rolled back to previous config", json.dumps(curr))
        tres = rfb_session(tcp_host, p_new, auth="password", tls=True, password=vnc_pw)
        ck.check(tres["nonzero"] > 0, "VNC share: previous listener still works after rollback")
    finally:
        busy.close()

    # Optional second VM: port uniqueness, independent config/stopped behavior.
    p2 = 0
    if args.vm2:
        vm2 = args.vm2
        code, info2_default = get(server, token, vm2)
        ck.check(code == 200 and info2_default.get("enabled") is False,
                 "VNC share: second VM defaults disabled", json.dumps(info2_default))
        code, _ = put(server, token, vm2, {"enabled": True, "port": p_new, "auth": "none", "tls": False})
        ck.check(code == 409, "VNC share: duplicate port across VMs rejected (409)", str(code))
        code, _ = put(server, token, vm2, {"enabled": True, "port": 8080, "auth": "none", "tls": False})
        ck.check(code == 409, "VNC share: second VM API port conflict rejected (409)", str(code))
        p2 = free_tcp_port()
        while p2 in (p_none, p_tls, p_new):
            p2 = free_tcp_port()
        code, info2 = put(server, token, vm2, {"enabled": True, "port": p2, "auth": "none", "tls": False})
        ck.check(code == 200 and info2.get("port") == p2 and info2.get("auth") == "none"
                 and info2.get("tls") is False and info2.get("listening") is True,
                 "VNC share: second VM has independent listener/config", "%s %s" % (code, info2))
        if info2.get("vmRunning"):
            res2 = rfb_session(tcp_host, p2, auth="none", tls=False)
            ck.check(res2["nonzero"] > 0, "VNC share: second VM serves its own VNC session")
        else:
            ck.check(info2.get("status") == "vm-stopped" and info2.get("connectAddress") is not None,
                     "VNC share: stopped VM reports vm-stopped with configured address", json.dumps(info2))
            ck.check(check_immediate_close(tcp_host, p2),
                     "VNC share: stopped VM listener closes connections immediately")
        code, curr = get(server, token, vm)
        ck.check(code == 200 and curr.get("port") == p_new and curr.get("tlsFingerprint") == fp,
                 "VNC share: first VM config unaffected by second VM")

    # Disable then re-enable (keep password) and record state for restart test.
    code, dinfo = put(server, token, vm, {"enabled": False, "port": p_new, "auth": "password", "tls": True})
    ck.check(code == 200 and dinfo.get("enabled") is False and dinfo.get("listening") is False
             and dinfo.get("status") == "disabled" and not dinfo.get("connectAddress"),
             "VNC share: disable stops listener and clears advertised address", json.dumps(dinfo))
    ck.check(port_closed(tcp_host, p_new), "VNC share: disabled port is closed")
    code, einfo = put(server, token, vm, {"enabled": True, "port": p_new, "auth": "password", "tls": True})
    ck.check(code == 200 and einfo.get("listening") is True and einfo.get("status") == "listening"
             and einfo.get("passwordSet") is True and einfo.get("tlsFingerprint") == fp,
             "VNC share: re-enable restores listener with retained password/TLS", "%s %s" % (code, einfo))
    tres = rfb_session(tcp_host, p_new, auth="password", tls=True, password=vnc_pw)
    ck.check(tres["tls_fingerprint"] if False else tres["cert_fingerprint"] == fp and tres["nonzero"] > 0,
             "VNC share: re-enabled TLS+password session works")

    if args.state_file:
        state = {
            "vm": vm,
            "vmId": einfo.get("vmId") or info.get("vmId"),
            "port": p_new,
            "auth": "password",
            "tls": True,
            "password": vnc_pw,
            "tlsFingerprint": fp,
            "vm2": args.vm2 or "",
            "vm2Port": p2,
        }
        with open(args.state_file, "w", encoding="utf-8") as f:
            json.dump(state, f)
        try:
            os.chmod(args.state_file, 0o600)
        except Exception:
            pass
    if args.delete_vm:
        run_delete_check(args, ck, server, tcp_host, token)


def run_delete_check(args, ck, server, tcp_host, token):
    vm = args.delete_vm
    vm_q = urllib.parse.quote(vm, safe="")
    dport = free_tcp_port()
    code, info = put(server, token, vm, {"enabled": True, "port": dport, "auth": "password", "tls": True, "password": args.vnc_password})
    if not ck.check(code == 200 and info.get("listening") is True, "VNC share delete: enable listener on disposable VM", "%s %s" % (code, info)):
        return
    if info.get("vmRunning"):
        res = rfb_session(tcp_host, dport, auth="password", tls=True, password=args.vnc_password)
        ck.check(res["nonzero"] > 0, "VNC share delete: disposable VM TLS+password session works before delete")
    vid = info.get("vmId") or ""
    secrets_dir = os.path.join(args.data_dir, "secrets")
    secret_file = os.path.join(secrets_dir, "vnc-" + vid)
    if os.path.isdir(secrets_dir):
        ck.check(os.path.isfile(secret_file), "VNC share delete: password secret exists before delete", secret_file)
    code, resp = api_call(server, token, "DELETE", "/api/v1/vms/" + vm_q)
    ck.check(code in (200, 204), "VNC share delete: delete VM via API succeeds", "%s %s" % (code, resp))
    time.sleep(0.2)
    ck.check(port_closed(tcp_host, dport), "VNC share delete: external port closed after VM delete", str(dport))
    if os.path.isdir(secrets_dir):
        ck.check(not os.path.exists(secret_file), "VNC share delete: secret file removed with VM", secret_file)
    meta = os.path.join(args.data_dir, "vms", vid + ".json")
    ck.check(not os.path.exists(meta), "VNC share delete: VM metadata file removed", meta)
    code, _ = get(server, token, vm)
    ck.check(code == 404, "VNC share delete: GET config for deleted VM returns 404", str(code))


def run_verify_restored(args, ck):
    server = args.server.rstrip("/")
    u = urllib.parse.urlparse(server)
    tcp_host = u.hostname or "127.0.0.1"
    try:
        with open(args.verify_restored, "r", encoding="utf-8") as f:
            st = json.load(f)
    except Exception as e:
        ck.check(False, "VNC share restore: read state file", str(e))
        return
    code, login = http_json(server, "POST", "/api/v1/auth/login", {"username": args.user, "password": args.password})
    if code != 200 or "token" not in login:
        ck.check(False, "VNC share restore: admin login", "%s %s" % (code, login))
        return
    token = login["token"]
    vm = st["vm"]
    code, info = get(server, token, vm)
    if not ck.check(code == 200, "VNC share restore: GET config after restart", "%s %s" % (code, info)):
        return
    fp = st.get("tlsFingerprint", "")
    ck.check(info.get("enabled") is True and info.get("port") == st.get("port")
             and info.get("auth") == st.get("auth") and info.get("tls") is True
             and info.get("passwordSet") is True,
             "VNC share restore: persisted configuration restored after daemon restart", json.dumps(info))
    ck.check(info.get("listening") is True and info.get("status") in ("listening", "vm-stopped"),
             "VNC share restore: listener re-bound after daemon restart", json.dumps(info))
    ck.check(info.get("tlsFingerprint") == fp,
             "VNC share restore: auto-generated TLS certificate reused (same fingerprint)",
             "%s != %s" % (info.get("tlsFingerprint"), fp))
    code, vmj = api_call(server, token, "GET", "/api/v1/vms/%s" % urllib.parse.quote(vm, safe=""))
    ck.check(code == 200 and (vmj.get("vncShare") or {}).get("enabled") is True,
             "VNC share restore: VM metadata retains vncShare after restart")
    if info.get("vmRunning") is True:
        res = rfb_session(tcp_host, st["port"], auth="password", tls=True, password=st["password"])
        ck.check(res["cert_fingerprint"] == fp and res["nonzero"] > 0,
                 "VNC share restore: TLS+password RFB session succeeds after daemon restart")
    else:
        ck.check(info.get("status") == "vm-stopped", "VNC share restore: stopped VM reports vm-stopped after restart")
        ck.check(check_immediate_close(tcp_host, st["port"]),
                 "VNC share restore: stopped VM listener rejects connection immediately after restart")
    vm2 = st.get("vm2") or ""
    p2 = st.get("vm2Port") or 0
    if vm2 and p2:
        code2, info2 = get(server, token, vm2)
        ck.check(code2 == 200 and info2.get("enabled") is True and info2.get("port") == p2
                 and info2.get("listening") is True and info2.get("status") in ("listening", "vm-stopped"),
                 "VNC share restore: second VM listener restored after daemon restart", json.dumps(info2))
        if info2.get("vmRunning") is True:
            res2 = rfb_session(tcp_host, p2, auth="none", tls=False)
            ck.check(res2["nonzero"] > 0, "VNC share restore: second VM RFB session works after restart")
        else:
            ck.check(check_immediate_close(tcp_host, p2),
                     "VNC share restore: second VM listener rejects connection while stopped after restart")


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--server", default="http://127.0.0.1:8080")
    ap.add_argument("--user", default="admin")
    ap.add_argument("--password", default="virtagent123")
    ap.add_argument("--vm", default="")
    ap.add_argument("--vm2", default="")
    ap.add_argument("--delete-vm", default="", help="disposable VM whose listener/secret cleanup is verified after enabling")
    ap.add_argument("--vnc-password", default="vncpass1")
    ap.add_argument("--state-file", default="")
    ap.add_argument("--data-dir", default="/var/lib/virtagentos")
    ap.add_argument("--skip-default-check", action="store_true")
    ap.add_argument("--verify-restored", metavar="STATE_FILE", default="")
    args = ap.parse_args()
    if _des_encrypt_block(bytes.fromhex("133457799BBCDFF1"), bytes.fromhex("0123456789ABCDEF")).hex() != "85e813540f0ab405":
        print("FAIL: DES self-test")
        return 2
    ck = Checker()
    if args.verify_restored:
        run_verify_restored(args, ck)
        return ck.finish()
    if not args.vm:
        print("FAIL: --vm is required (or use --verify-restored STATE_FILE)")
        return 1
    run_full(args, ck)
    return ck.finish()


if __name__ == "__main__":
    sys.exit(main())
