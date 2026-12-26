#!/usr/bin/env python3
"""Serve synthetic VirtAgentOS update fixtures for UI/API tests.

Usage:
  python3 scripts/update-fixture-server.py --dir /tmp/virtagent-update-fixture \
      --port 19090 [--bind 127.0.0.1] [--prepare-root /var/lib/virtagentos/update-root \
      --data-dir /var/lib/virtagentos]
"""
import argparse
import functools
import http.server
import os
import sys
import threading
import time

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import update_fixture_lib as fx  # noqa: E402


def make_server(directory, bind="127.0.0.1", port=0):
    handler = functools.partial(http.server.SimpleHTTPRequestHandler, directory=directory)
    class QuietHandler(http.server.SimpleHTTPRequestHandler):
        def log_message(self, fmt, *args):
            pass
    handler = functools.partial(QuietHandler, directory=directory)
    srv = http.server.ThreadingHTTPServer((bind, port), handler)
    return srv


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--dir", required=True)
    ap.add_argument("--bind", default="127.0.0.1")
    ap.add_argument("--port", type=int, default=19090)
    ap.add_argument("--prepare-root", default="")
    ap.add_argument("--data-dir", default="/var/lib/virtagentos")
    ap.add_argument("--reset-root-version", default="0.1.0")
    args = ap.parse_args()

    os.makedirs(args.dir, exist_ok=True)
    if not os.path.isfile(os.path.join(args.dir, "index.json")):
        fx.build_fixture(args.dir)
    if args.prepare_root:
        os.makedirs(args.data_dir, exist_ok=True)
        fx.prepare_sandbox_root(args.prepare_root, args.data_dir, args.reset_root_version)
    srv = make_server(args.dir, args.bind, args.port)
    print("UPDATE_FIXTURE_READY http://%s:%d/" % (args.bind, srv.server_address[1]), flush=True)
    try:
        srv.serve_forever()
    except KeyboardInterrupt:
        pass
    finally:
        srv.server_close()


if __name__ == "__main__":
    sys.exit(main())
