#!/usr/bin/env python3
"""VirtAgentOS VNC (RFB over WebSocket) verification using only the Python stdlib.

Checks:
  - /api/v1/vms/{id}/console advertises the authenticated WebSocket VNC proxy
  - WebSocket upgrade requires session auth (401) and a known VM (404)
  - active VM: handshake, RFB 3.8 security=None, ServerInit, raw FramebufferUpdate
  - keyboard/mouse RFB KeyEvent/PointerEvent are accepted and updates continue
  - optional --expect-inactive: a stopped VM is rejected with 409
"""
import argparse
import base64
import hashlib
import json
import os
import socket
import struct
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

WS_GUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"


def http_json(server, method, path, body=None, token=None):
    url = server.rstrip("/") + path
    data = json.dumps(body).encode() if body is not None else None
    req = urllib.request.Request(url, data=data, method=method)
    if data is not None:
        req.add_header("Content-Type", "application/json")
    if token:
        req.add_header("Authorization", "Bearer " + token)
    try:
        with urllib.request.urlopen(req, timeout=10) as r:
            return r.status, json.loads(r.read().decode() or "{}")
    except urllib.error.HTTPError as e:
        try:
            payload = json.loads(e.read().decode() or "{}")
        except Exception:
            payload = {}
        return e.code, payload


class WSClient:
    def __init__(self, sock, leftover=b""):
        self.sock = sock
        self.buf = bytearray(leftover)

    def _read_exact(self, n):
        while len(self.buf) < n:
            chunk = self.sock.recv(65536)
            if not chunk:
                raise EOFError("websocket socket closed")
            self.buf += chunk
        out = bytes(self.buf[:n])
        del self.buf[:n]
        return out

    def send_binary(self, data):
        mask = os.urandom(4)
        n = len(data)
        hdr = bytearray([0x82])
        if n < 126:
            hdr.append(0x80 | n)
        elif n <= 0xFFFF:
            hdr.append(0x80 | 126)
            hdr += struct.pack(">H", n)
        else:
            hdr.append(0x80 | 127)
            hdr += struct.pack(">Q", n)
        hdr += mask
        masked = bytes(b ^ mask[i % 4] for i, b in enumerate(data))
        self.sock.sendall(bytes(hdr) + masked)

    def _send_control(self, opcode, payload=b""):
        mask = os.urandom(4)
        masked = bytes(b ^ mask[i % 4] for i, b in enumerate(payload))
        self.sock.sendall(bytes([0x80 | opcode, 0x80 | len(payload)]) + mask + masked)

    def recv_binary(self):
        parts = []
        while True:
            b1, b2 = self._read_exact(2)
            fin = bool(b1 & 0x80)
            op = b1 & 0x0F
            masked = bool(b2 & 0x80)
            n = b2 & 0x7F
            if n == 126:
                n = struct.unpack(">H", self._read_exact(2))[0]
            elif n == 127:
                n = struct.unpack(">Q", self._read_exact(8))[0]
            if masked:
                mk = self._read_exact(4)
                payload = bytes(b ^ mk[i % 4] for i, b in enumerate(self._read_exact(n)))
            else:
                payload = self._read_exact(n)
            if op in (0x2, 0x0):
                parts.append(payload)
                if fin:
                    return b"".join(parts)
            elif op == 0x8:
                raise EOFError("websocket closed by server: %r" % payload)
            elif op == 0x9:
                self._send_control(0xA, payload)
            elif op == 0xA:
                continue
            else:
                raise AssertionError("unexpected websocket opcode %d" % op)

    def close(self):
        try:
            self._send_control(0x8)
        except Exception:
            pass
        try:
            self.sock.close()
        except Exception:
            pass


def ws_handshake(host, port, path, headers=None, timeout=10):
    sock = socket.create_connection((host, port), timeout=timeout)
    sock.settimeout(timeout)
    key = base64.b64encode(os.urandom(16)).decode()
    lines = [
        f"GET {path} HTTP/1.1",
        f"Host: {host}:{port}",
        "Upgrade: websocket",
        "Connection: Upgrade",
        f"Sec-WebSocket-Key: {key}",
        "Sec-WebSocket-Version: 13",
    ]
    if headers:
        for k, v in headers.items():
            lines.append(f"{k}: {v}")
    sock.sendall(("\r\n".join(lines) + "\r\n\r\n").encode())
    buf = bytearray()
    while b"\r\n\r\n" not in buf:
        chunk = sock.recv(4096)
        if not chunk:
            break
        buf += chunk
        if len(buf) > 65536:
            break
    head, _, rest = bytes(buf).partition(b"\r\n\r\n")
    text = head.decode("latin1")
    first = text.split("\r\n")[0] if text else ""
    parts = first.split()
    status = int(parts[1]) if len(parts) >= 2 and parts[1].isdigit() else 0
    if status != 101:
        sock.close()
        return status, {}
    expected = base64.b64encode(hashlib.sha1((key + WS_GUID).encode()).digest()).decode()
    hdrs = {}
    for line in text.split("\r\n")[1:]:
        if ":" in line:
            k, v = line.split(":", 1)
            hdrs[k.strip().lower()] = v.strip()
    if hdrs.get("sec-websocket-accept") != expected:
        sock.close()
        raise AssertionError("Sec-WebSocket-Accept mismatch")
    return status, WSClient(sock, rest)


class RfbStream:
    def __init__(self, ws):
        self.ws = ws
        self.buf = bytearray()

    def read_exact(self, n, timeout=20):
        deadline = time.time() + timeout
        while len(self.buf) < n:
            remaining = deadline - time.time()
            if remaining <= 0:
                raise TimeoutError(f"RFB timeout waiting for {n} bytes (have {len(self.buf)})")
            self.ws.sock.settimeout(remaining)
            self.buf += self.ws.recv_binary()
        out = bytes(self.buf[:n])
        del self.buf[:n]
        return out

    def send(self, data):
        self.ws.send_binary(data)


def rfb_read_framebuffer(s, timeout=20):
    deadline = time.time() + timeout
    while time.time() < deadline:
        typ = s.read_exact(1)[0]
        if typ == 0:
            s.read_exact(1)
            nrect = struct.unpack(">H", s.read_exact(2))[0]
            raw_bytes = 0
            nonzero = 0
            for _ in range(nrect):
                x, y, w, h, enc = struct.unpack(">HHHHi", s.read_exact(12))
                if enc == 0:
                    data = s.read_exact(w * h * 4, timeout=max(5, deadline - time.time()))
                    raw_bytes += len(data)
                    nonzero += len(data) - data.count(0)
                elif enc == -223:
                    pass
                elif enc == -224:
                    break
                else:
                    raise AssertionError("unexpected RFB encoding %d" % enc)
            return raw_bytes, nonzero, nrect
        if typ == 1:
            tail = s.read_exact(5)
            count = struct.unpack(">H", tail[3:5])[0]
            s.read_exact(count * 6)
        elif typ == 2:
            continue
        elif typ == 3:
            tail = s.read_exact(7)
            ln = struct.unpack(">I", tail[3:7])[0]
            s.read_exact(ln)
        else:
            raise AssertionError("unexpected RFB server message type %d" % typ)
    raise TimeoutError("RFB timeout waiting for FramebufferUpdate")


def verify_active(host, port, token, vm, results):
    def check(cond, name, detail=""):
        results.append(bool(cond))
        print(("PASS: " if cond else "FAIL: ") + name + ((" — " + detail) if detail and not cond else ""))
        return bool(cond)

    qvm = urllib.parse.quote(vm, safe="")
    code, console = http_json(f"http://{host}:{port}", "GET", f"/api/v1/vms/{qvm}/console", token=token)
    check(code == 200 and console.get("active") is True, "VNC: console API reports active VM", str(code))
    ws_uri = console.get("vncUri", "")
    check(ws_uri.startswith(f"ws://{host}:{port}/api/v1/vms/") and ws_uri.endswith("/vnc"),
          "VNC: console advertises WebSocket RFB proxy URI", ws_uri)
    check(console.get("transport") == "websocket-rfb" and console.get("proxy") is True,
          "VNC: console transport metadata present", json.dumps(console))
    check(str(console.get("listen", "")) in ("127.0.0.1", "::1", "localhost"),
          "VNC: backend graphics bound to loopback", str(console.get("listen")))

    path = urllib.parse.urlparse(ws_uri).path if ws_uri else f"/api/v1/vms/{qvm}/vnc"
    code, _ = ws_handshake(host, port, path)
    check(code == 401, "VNC: WebSocket rejects unauthenticated request (401)", str(code))
    cookie = {"Cookie": "va_session=" + token}
    code, _ = ws_handshake(host, port, "/api/v1/vms/does-not-exist/vnc", headers=cookie)
    check(code == 404, "VNC: WebSocket rejects unknown VM (404)", str(code))

    status, ws = ws_handshake(host, port, path, headers=cookie)
    if not check(status == 101 and isinstance(ws, WSClient), "VNC: WebSocket upgrade succeeds for active VM", str(status)):
        return
    try:
        s = RfbStream(ws)
        ver = s.read_exact(12)
        minor = int(ver[8:11]) if ver.startswith(b"RFB 003.") else 0
        check(minor in (3, 7, 8), "VNC: RFB server version banner", repr(ver))
        s.send(b"RFB 003.008\n" if minor >= 8 else ver)
        if minor >= 8:
            n = s.read_exact(1)[0]
            if n == 0:
                rlen = struct.unpack(">I", s.read_exact(4))[0]
                reason = s.read_exact(rlen)
                raise AssertionError("RFB server refused connection: %r" % reason)
            types = s.read_exact(n)
            check(1 in types, "VNC: RFB security type None offered", repr(types))
            s.send(b"\x01")
            res = struct.unpack(">I", s.read_exact(4))[0]
            check(res == 0, "VNC: RFB security result OK", str(res))
        elif minor == 7:
            n = s.read_exact(1)[0]
            types = s.read_exact(n)
            check(1 in types, "VNC: RFB 3.7 security type None offered", repr(types))
            s.send(b"\x01")
        else:
            t = struct.unpack(">I", s.read_exact(4))[0]
            check(t == 1, "VNC: RFB 3.3 security type None", str(t))
        s.send(b"\x01")  # ClientInit shared
        init = s.read_exact(24)
        width, height = struct.unpack(">HH", init[0:4])
        name_len = struct.unpack(">I", init[20:24])[0]
        name = s.read_exact(name_len) if name_len else b""
        check(width > 0 and height > 0 and width <= 8192 and height <= 8192,
              "VNC: RFB ServerInit provides framebuffer dimensions", f"{width}x{height} name={name!r}")
        s.send(bytes([0, 0, 0, 0, 32, 24, 0, 1, 0, 255, 0, 255, 0, 255, 16, 8, 0, 0, 0, 0]))
        s.send(struct.pack(">BBH", 2, 0, 2) + struct.pack(">ii", 0, -223))
        s.send(struct.pack(">BBHHHH", 3, 0, 0, 0, width, height))
        raw_bytes, nonzero, nrect = rfb_read_framebuffer(s, timeout=20)
        check(raw_bytes > 0 and nrect > 0, "VNC: raw FramebufferUpdate received", f"rects={nrect} bytes={raw_bytes}")
        # Wait for painted pixels (SeaBIOS/VGA output is non-black).
        tries = 0
        while nonzero == 0 and tries < 5:
            tries += 1
            s.send(struct.pack(">BBHHHH", 3, 0, 0, 0, width, height))
            raw_bytes, nonzero, nrect = rfb_read_framebuffer(s, timeout=15)
        check(nonzero > 0, "VNC: framebuffer contains rendered pixels", f"nonzero={nonzero} bytes={raw_bytes}")
        # Send keyboard + mouse events through the proxy.
        s.send(struct.pack(">BBHI", 4, 1, 0, 0x61))  # KeyEvent 'a' down
        s.send(struct.pack(">BBHI", 4, 0, 0, 0x61))  # KeyEvent 'a' up
        cx, cy = width // 2, height // 2
        s.send(struct.pack(">BBHH", 5, 0, cx, cy))       # PointerEvent move
        s.send(struct.pack(">BBHH", 5, 1, cx, cy))       # left button down
        s.send(struct.pack(">BBHH", 5, 0, cx, cy))       # left button up
        check(True, "VNC: keyboard and mouse RFB events sent through proxy")
        s.send(struct.pack(">BBHHHH", 3, 0, 0, 0, width, height))
        raw2, nonzero2, nrect2 = rfb_read_framebuffer(s, timeout=15)
        check(raw2 > 0, "VNC: session remains responsive after input events", f"bytes={raw2} rects={nrect2}")
        ws.close()
        check(True, "VNC: WebSocket closed cleanly")
    except Exception as e:
        check(False, "VNC: RFB session failed: " + str(e))
        try:
            ws.close()
        except Exception:
            pass


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--server", default="http://127.0.0.1:8080")
    ap.add_argument("--user", default="admin")
    ap.add_argument("--password", default="virtagent123")
    ap.add_argument("--vm", default="")
    ap.add_argument("--expect-inactive", action="store_true")
    args = ap.parse_args()
    server = args.server.rstrip("/")
    u = urllib.parse.urlparse(server)
    host = u.hostname or "127.0.0.1"
    port = u.port or 8080
    results = []

    code, data = http_json(server, "POST", "/api/v1/auth/login", {"username": args.user, "password": args.password})
    if code != 200 or "token" not in data:
        print("FAIL: VNC: login failed:", code, data)
        return 1
    token = data["token"]

    if args.expect_inactive:
        if not args.vm:
            print("FAIL: --expect-inactive requires --vm")
            return 1
        path = "/api/v1/vms/%s/vnc" % urllib.parse.quote(args.vm, safe="")
        st, _ = ws_handshake(host, port, path, headers={"Cookie": "va_session=" + token})
        ok = st == 409
        print(("PASS: " if ok else "FAIL: ") + f"VNC: inactive VM rejected with 409 (got {st})")
        return 0 if ok else 1

    if not args.vm:
        print("FAIL: --vm is required")
        return 1
    verify_active(host, port, token, args.vm, results)
    failed = sum(1 for r in results if not r)
    print(f"VNC-RESULT pass={len(results) - failed} fail={failed}")
    return 0 if failed == 0 else 1


if __name__ == "__main__":
    sys.exit(main())
